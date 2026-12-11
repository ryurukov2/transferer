package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// Resumable downloads.
//
// A single-file download is written to a hidden partial file in the save folder,
// ".<name>.<id>.part" (id: first 8 bytes of the SHA-256 of the remote path, in hex), next to
// a sidecar ".<name>.<id>.part.json" holding {"path": <remote path>, "size": <remote size>}.
// On cancel or a lost connection both are kept. The next download of the same remote path
// asks for the rest with
//
//	RESUME:<offset>:<size>:<path>
//
// where offset is the partial file's length and size the remote size recorded in the
// sidecar. The server answers SIZE:<size> followed by the bytes from offset to the end, or
// ERROR:file changed when the file's size is no longer <size>. Old servers answer
// ERROR:unknown request. On any error answer the client starts over with REQUEST. When the
// download completes the partial file is moved to its final name and the sidecar removed.

// partMeta is the sidecar of a partial download.
type partMeta struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// partPaths returns the partial file and sidecar used for downloading rel into saveDir.
func partPaths(saveDir, rel string) (part, meta string) {
	sum := sha256.Sum256([]byte(rel))
	part = filepath.Join(saveDir, fmt.Sprintf(".%s.%s.part", path.Base(rel), hex.EncodeToString(sum[:8])))
	return part, part + ".json"
}

// resumeOffset returns how much of rel is already in part, and the remote size recorded for
// it, or ok=false if there's nothing usable to resume.
func resumeOffset(part, meta, rel string) (offset, size int64, ok bool) {
	data, err := os.ReadFile(meta)
	if err != nil {
		return 0, 0, false
	}
	var m partMeta
	if json.Unmarshal(data, &m) != nil || m.Path != rel || m.Size <= 0 {
		return 0, 0, false
	}
	info, err := os.Stat(part)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > m.Size {
		return 0, 0, false
	}
	return info.Size(), m.Size, true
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
	err := ErrNotConnected
	if offset, size, ok := resumeOffset(part, meta, rel); ok {
		err = c.receiveLocked(fmt.Sprintf("RESUME:%d:%d:%s", offset, size, rel), offset, func(int64) (*os.File, error) {
			return os.OpenFile(part, os.O_WRONLY|os.O_APPEND, 0o644)
		}, progress)
		if err != nil && c.conn != nil {
			err = ErrNotConnected // the server said no (old server, file changed): start over
		}
	}
	if err == ErrNotConnected && c.conn != nil {
		err = c.receiveLocked("REQUEST:"+rel, 0, func(size int64) (*os.File, error) {
			os.Remove(meta)
			f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
			if err != nil {
				return nil, err
			}
			data, _ := json.Marshal(partMeta{Path: rel, Size: size})
			if err := os.WriteFile(meta, data, 0o644); err != nil {
				f.Close()
				os.Remove(part)
				return nil, err
			}
			return f, nil
		}, progress)
	}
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

// sendResume answers RESUME:<offset>:<size>:<path> (see above).
func (s *Server) sendResume(conn net.Conn, arg string) (int64, bool) {
	offStr, rest, _ := strings.Cut(arg, ":")
	sizeStr, rel, ok := strings.Cut(rest, ":")
	offset, err1 := strconv.ParseInt(offStr, 10, 64)
	size, err2 := strconv.ParseInt(sizeStr, 10, 64)
	if !ok || err1 != nil || err2 != nil || !allDigits(offStr) || !allDigits(sizeStr) || offset > size {
		sendError(conn, "invalid resume request")
		return 0, false
	}
	return s.sendFileFrom(conn, rel, offset, size)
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
	_, rest, _ := strings.Cut(arg, ":")
	_, rel, _ := strings.Cut(rest, ":")
	return rel
}
