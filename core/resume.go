package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Resumable downloads.
//
// A single-file download is written to a hidden partial file in the save folder,
// ".transferer-<id>.part" (id: first 16 bytes of the SHA-256 of the remote path, in hex, so
// long file names can't make it too long), next to a sidecar ".transferer-<id>.part.json"
// holding {"peer", "path", "size", "mtime"}: the server address, remote path, size and
// modification time (Unix nanoseconds) of the file being downloaded.
//
// New clients start a download with
//
//	FETCH:<path>   ->  SIZE:<size>:<mtime> + the file's bytes
//
// (falling back to REQUEST:<path> on ERROR:unknown request: v0.1.0 clients parse SIZE as a
// bare number, so REQUEST's reply never carries the mtime). On cancel or a lost connection
// the partial file and sidecar are kept. The next download of the same remote path from the
// same address, with a known mtime, asks for the rest with
//
//	RESUME:<offset>:<size>:<mtime>:<path>  ->  SIZE:<size>:<mtime> + bytes from offset to the end
//
// The server answers ERROR:file changed unless the file is still exactly <size> bytes with
// modification time <mtime>; the client then downloads it in full. Old servers answer
// ERROR:unknown request (they also never sent an mtime, so a sidecar from them isn't resumed).
// When the download completes the partial file is moved to its final name and the sidecar
// removed; partial downloads untouched for StalePartialAge are deleted by CleanStalePartials.

// StalePartialAge is how long an abandoned partial download is kept.
const StalePartialAge = 7 * 24 * time.Hour

const partPrefix = ".transferer-"

// partMeta is the sidecar of a partial download.
type partMeta struct {
	Peer  string `json:"peer"`
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
}

// partPaths returns the partial file and sidecar used for downloading rel into saveDir.
func partPaths(saveDir, rel string) (part, meta string) {
	sum := sha256.Sum256([]byte(rel))
	part = filepath.Join(saveDir, partPrefix+hex.EncodeToString(sum[:16])+".part")
	return part, part + ".json"
}

// resumeFrom returns how much of the download in part can be reused, given its sidecar meta,
// or ok=false if there's nothing safe to resume.
func resumeFrom(part, meta, peer, rel string) (offset int64, m partMeta, ok bool) {
	data, err := os.ReadFile(meta)
	if err != nil {
		return 0, m, false
	}
	if json.Unmarshal(data, &m) != nil || m.Path != rel || m.Peer != peer || m.Size <= 0 || m.Mtime == 0 {
		return 0, m, false
	}
	info, err := os.Lstat(part) // a symlink or anything else odd is never appended to
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > m.Size {
		return 0, m, false
	}
	return info.Size(), m, true
}

// CleanStalePartials deletes partial downloads (and their sidecars) in dir that haven't been
// touched for StalePartialAge.
func CleanStalePartials(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-StalePartialAge)
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, partPrefix) || !(strings.HasSuffix(name, ".part") || strings.HasSuffix(name, ".part.json")) {
			continue
		}
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
			os.Remove(filepath.Join(dir, name))
		}
	}
}

// Download fetches the remote file at rel into saveDir and returns the local path.
// progress (which may be nil) is told periodically with the number of bytes received so far.
// An earlier interrupted download of the same remote file is continued where it stopped
// (see RESUME above); a cancelled or broken download leaves its partial file for next time.
func (c *Client) Download(rel, saveDir string, progress ProgressHandler) (string, error) {
	if rel == "" || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", fmt.Errorf("invalid file path %q", rel)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.beginTransfer()()

	part, meta := partPaths(saveDir, rel)
	full := func(cmd string) error {
		return c.receiveLocked(cmd+rel, 0, func(size, mtime int64) (*os.File, error) {
			os.Remove(meta)
			os.Remove(part) // never write through whatever is there (e.g. a symlink)
			f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err != nil {
				return nil, err
			}
			data, _ := json.Marshal(partMeta{Peer: c.addr, Path: rel, Size: size, Mtime: mtime})
			if err := os.WriteFile(meta, data, 0o644); err != nil {
				f.Close()
				os.Remove(part)
				return nil, err
			}
			return f, nil
		}, progress)
	}

	var err error
	oldServer := false
	if offset, m, ok := resumeFrom(part, meta, c.addr, rel); ok {
		err = c.receiveLocked(fmt.Sprintf("RESUME:%d:%d:%d:%s", offset, m.Size, m.Mtime, rel), offset,
			func(size, mtime int64) (*os.File, error) {
				if size != m.Size || mtime != m.Mtime {
					return nil, errors.New("file changed on the server; download it again")
				}
				return os.OpenFile(part, os.O_WRONLY|os.O_APPEND, 0o644)
			}, progress)
		if err == nil || c.conn == nil {
			return c.finishDownload(err, part, meta, saveDir, rel)
		}
		oldServer = err.Error() == "unknown request" // otherwise the file changed: start over
	}
	if c.conn == nil {
		return "", ErrNotConnected
	}
	if !oldServer {
		err = full("FETCH:")
		if err != nil && c.conn != nil && err.Error() == "unknown request" {
			oldServer = true
		}
	}
	if oldServer {
		err = full("REQUEST:")
	}
	return c.finishDownload(err, part, meta, saveDir, rel)
}

// finishDownload moves a completed partial file to its final name.
func (c *Client) finishDownload(err error, part, meta, saveDir, rel string) (string, error) {
	if err != nil {
		return "", err
	}
	dest, err := placeFile(part, saveDir, path.Base(rel))
	if err != nil {
		return "", err
	}
	os.Remove(meta)
	return dest, nil
}

// sendResume answers RESUME:<offset>:<size>:<mtime>:<path> (see above) and returns the
// number of bytes sent.
func (s *Server) sendResume(conn net.Conn, arg string) (int64, bool) {
	f := strings.SplitN(arg, ":", 4)
	if len(f) != 4 || !allDigits(f[0]) || !allDigits(f[1]) || !(allDigits(f[2]) || strings.HasPrefix(f[2], "-") && allDigits(f[2][1:])) {
		sendError(conn, "invalid resume request")
		return 0, false
	}
	offset, err1 := strconv.ParseInt(f[0], 10, 64)
	size, err2 := strconv.ParseInt(f[1], 10, 64)
	mtime, err3 := strconv.ParseInt(f[2], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || offset > size {
		sendError(conn, "invalid resume request")
		return 0, false
	}
	return s.sendFileFrom(conn, f[3], offset, size, mtime, true)
}

// copyFrom streams file from offset to conn.
func copyFrom(conn net.Conn, file *os.File, offset int64) error {
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	_, err := io.Copy(conn, file)
	return err
}

// resumePath returns the path part of a RESUME argument.
func resumePath(arg string) string {
	if f := strings.SplitN(arg, ":", 4); len(f) == 4 {
		return f[3]
	}
	return ""
}
