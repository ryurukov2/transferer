package core

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// MaxUploadSize is the largest file a server accepts in one upload.
const MaxUploadSize int64 = 256 << 30

// receiveFile handles "UPLOAD:<size>:<path>". It reports whether the connection is still
// in sync; after a failure in the middle of the file body it isn't, and must be closed.
func (s *Server) receiveFile(conn net.Conn, r *bufio.Reader, idle *idleReader, arg, client string) bool {
	if !s.AllowUploads() {
		sendError(conn, "uploads are turned off on this server")
		return true
	}
	sizeStr, rel, _ := strings.Cut(arg, ":")
	size, err := strconv.ParseInt(sizeStr, 10, 64)
	if err != nil || size < 0 || !allDigits(sizeStr) {
		sendError(conn, "invalid upload size")
		return true
	}
	if size > MaxUploadSize {
		sendError(conn, fmt.Sprintf("file too large (limit %d GiB)", MaxUploadSize>>30))
		return true
	}
	name := path.Base(rel)
	if rel == "" || !validUploadName(name, runtime.GOOS) {
		sendError(conn, "invalid file name")
		return true
	}
	dir, err := ResolveInside(s.dirs.SharedDir(), path.Dir(rel))
	if err != nil || !isDir(dir) {
		sendError(conn, "invalid target folder")
		return true
	}

	// Write to a hidden temp file and only rename it into place once it is complete,
	// so a dropped connection never leaves a half-written file behind.
	tmp, err := os.CreateTemp(dir, ".upload-*.part")
	if err != nil {
		sendError(conn, "cannot write to the shared folder")
		return true
	}
	defer os.Remove(tmp.Name()) // no-op once renamed
	io.WriteString(conn, "READY\n")

	idle.timeout = s.uploadIdle
	defer func() { idle.timeout = s.commandIdle }()
	fw := &failWriter{w: tmp}
	_, err = io.CopyN(fw, r, size)
	if cerr := tmp.Close(); err == nil && cerr != nil {
		fw.err, err = cerr, cerr
	}
	if err != nil {
		if fw.err != nil {
			// Disk full or similar: tell the client, then drop the connection since
			// the rest of the body is still on its way.
			sendError(conn, "cannot save file: "+fw.err.Error())
		}
		return false
	}

	dest, err := placeFile(tmp.Name(), dir, name)
	if err != nil {
		sendError(conn, "cannot save file")
		return true
	}
	saved := path.Join(path.Dir(rel), filepath.Base(dest))
	s.report(Activity{Kind: "upload", Client: client, Path: saved, Size: size})
	fmt.Fprintf(conn, "OK:%s\n", saved)
	return true
}

// linkFile is os.Link, replaceable in tests to simulate filesystems without hard links.
var linkFile = os.Link

// placeFile moves the finished temp file into dir under name, or "name (1)" etc., without ever
// replacing a file, even one created at the same moment by someone else: a hard link fails if
// the target exists. Where hard links aren't supported (some Windows/FAT filesystems) it
// claims the name with an exclusively created placeholder and renames over that instead.
func placeFile(tmp, dir, name string) (string, error) {
	for i := 0; ; i++ {
		dest := candidatePath(dir, name, i)
		err := linkFile(tmp, dest)
		if err == nil {
			os.Remove(tmp)
			return dest, nil
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		f.Close()
		if err := os.Rename(tmp, dest); err != nil {
			os.Remove(dest)
			return "", err
		}
		return dest, nil
	}
}

// validUploadName reports whether name is acceptable as a new file in the shared folder on goos:
// a single visible path element, and on Windows free of characters and endings it can't store.
func validUploadName(name, goos string) bool {
	if name == "" || strings.HasPrefix(name, ".") || strings.Contains(name, "/") {
		return false
	}
	local := filepath.FromSlash(name)
	if filepath.Base(local) != local || !filepath.IsLocal(local) {
		return false
	}
	if goos == "windows" {
		if strings.ContainsAny(name, `\:*?"<>|`) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
			return false
		}
		for _, r := range name {
			if r < 32 {
				return false
			}
		}
	}
	return true
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// failWriter remembers the first write error, to tell disk errors apart from network ones.
type failWriter struct {
	w   io.Writer
	err error
}

func (f *failWriter) Write(b []byte) (int, error) {
	n, err := f.w.Write(b)
	if err != nil && f.err == nil {
		f.err = err
	}
	return n, err
}

// Upload sends the local file at localPath into remoteDir (slash-separated, relative to the
// shared folder; "" for the shared folder itself) and returns the path the server saved it
// under, which may have a " (1)" suffix. progress (which may be nil) is told periodically.
func (c *Client) Upload(localPath, remoteDir string, progress ProgressHandler) (string, error) {
	saved, err := c.UploadFiles([]string{localPath}, remoteDir, progress)
	if err != nil {
		return "", err
	}
	return saved[0], nil
}

// UploadFiles sends several local files into remoteDir, one after another, and returns the
// paths the server saved them under. progress (which may be nil) is told the bytes sent
// across all files. Every path is checked before anything is sent; the first failure (or a
// cancel) stops the batch and returns the paths saved so far together with the error.
func (c *Client) UploadFiles(localPaths []string, remoteDir string, progress ProgressHandler) ([]string, error) {
	if remoteDir != "" && !filepath.IsLocal(filepath.FromSlash(remoteDir)) {
		return nil, fmt.Errorf("invalid folder %q", remoteDir)
	}
	if len(localPaths) == 0 {
		return nil, errors.New("no files to upload")
	}
	var total int64
	sizes := make([]int64, len(localPaths))
	for i, p := range localPaths {
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			return nil, fmt.Errorf("folders can't be uploaded (%s)", filepath.Base(p))
		}
		sizes[i] = info.Size()
		total += info.Size()
	}
	if progress == nil {
		progress = ProgressFunc(func(int64, int64) {})
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.beginTransfer()()

	var saved []string
	var base int64
	for i, p := range localPaths {
		name, err := c.uploadLocked(p, remoteDir, ProgressFunc(func(done, _ int64) {
			progress.OnProgress(base+done, total)
		}))
		if err != nil {
			return saved, err
		}
		saved = append(saved, name)
		base += sizes[i]
	}
	progress.OnProgress(total, total)
	return saved, nil
}

func (c *Client) uploadLocked(localPath, remoteDir string, progress ProgressHandler) (string, error) {
	file, err := os.Open(localPath)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", errors.New("folders can't be uploaded")
	}
	rel := path.Join(remoteDir, filepath.Base(localPath))

	if _, err := c.request(fmt.Sprintf("UPLOAD:%d:%s", info.Size(), rel), "READY"); err != nil {
		if err.Error() == "unknown request" { // servers before uploads existed
			return "", ErrUploadUnsupported
		}
		return "", err
	}

	pw := &progressWriter{w: c.conn, total: info.Size(), report: progress}
	if _, err := io.CopyN(pw, file, info.Size()); err != nil {
		cancelled := c.wasCancelled()
		reason := c.lastError()
		c.closeLocked()
		switch {
		case cancelled:
			return "", ErrCancelled
		case reason != nil:
			return "", reason
		}
		return "", fmt.Errorf("upload interrupted: %w", err)
	}
	progress.OnProgress(info.Size(), info.Size())

	c.conn.SetDeadline(time.Now().Add(requestTimeout))
	defer func() {
		if c.conn != nil {
			c.conn.SetDeadline(time.Time{})
		}
	}()
	return c.readReply("OK:")
}

// lastError reads an ERROR line the server may have sent before closing the connection
// in the middle of an upload (such as a full disk). Callers must hold mu.
func (c *Client) lastError() error {
	if c.conn == nil {
		return nil
	}
	c.conn.SetReadDeadline(time.Now().Add(time.Second))
	line, err := c.reader.ReadString('\n')
	if msg, ok := strings.CutPrefix(strings.TrimRight(line, messageDelim), "ERROR:"); err == nil && ok {
		return errors.New(msg)
	}
	return nil
}
