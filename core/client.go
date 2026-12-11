package core

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const requestTimeout = 10 * time.Second

var (
	ErrNotConnected      = errors.New("not connected to a server")
	ErrCancelled         = errors.New("transfer cancelled")
	ErrUploadUnsupported = errors.New("this server doesn't accept uploads: update Transferer on the server")
)

// NewClient returns a client that is not connected yet.
func NewClient() *Client { return &Client{} }

// Client holds a single TCP connection to a Server.
// All requests are serialised by mu, and a single buffered reader is kept for the
// lifetime of the connection so no response bytes are lost between requests.
type Client struct {
	mu     sync.Mutex
	conn   net.Conn
	reader *bufio.Reader
	addr   string // last address passed to Connect

	// cancelMu guards the fields used to abort a transfer from another goroutine.
	cancelMu  sync.Mutex
	active    net.Conn
	cancelled bool
}

func (c *Client) Connect(addr string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeLocked()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return fmt.Errorf("could not connect to %s: %w", addr, err)
	}
	c.conn, c.reader, c.addr = conn, bufio.NewReader(conn), addr
	return nil
}

// Addr returns the address of the server last connected to ("" if none).
func (c *Client) Addr() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.addr
}

func (c *Client) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closeLocked()
}

func (c *Client) closeLocked() {
	if c.conn != nil {
		c.conn.Close()
		c.conn, c.reader = nil, nil
	}
}

// request sends cmd and returns the reply line with wantPrefix removed. Callers must hold mu.
func (c *Client) request(cmd, wantPrefix string) (string, error) {
	if c.conn == nil {
		return "", ErrNotConnected
	}
	c.conn.SetDeadline(time.Now().Add(requestTimeout))
	defer c.conn.SetDeadline(time.Time{})

	if _, err := io.WriteString(c.conn, cmd+messageDelim); err != nil {
		c.closeLocked()
		return "", fmt.Errorf("connection lost: %w", err)
	}
	return c.readReply(wantPrefix)
}

// readReply reads one reply line and returns it with wantPrefix removed. Callers must hold mu.
func (c *Client) readReply(wantPrefix string) (string, error) {
	line, err := c.reader.ReadString('\n')
	if err != nil {
		c.closeLocked()
		return "", fmt.Errorf("connection lost: %w", err)
	}
	line = strings.TrimRight(line, messageDelim)

	if msg, ok := strings.CutPrefix(line, "ERROR:"); ok {
		if msg == errPairingRequiredMsg {
			return "", ErrPairingRequired
		}
		return "", errors.New(msg)
	}
	payload, ok := strings.CutPrefix(line, wantPrefix)
	if !ok {
		return "", fmt.Errorf("unexpected response from server: %q", line)
	}
	return payload, nil
}

func (c *Client) RemoteDir() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.request("GETDIR", "DIR:")
}

// listFiles lists the folder at rel (slash-separated, relative to the shared folder).
func (c *Client) ListFiles(rel string) ([]FileData, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.listLocked(rel)
}

// listLocked is ListFiles for callers that hold mu.
func (c *Client) listLocked(rel string) ([]FileData, error) {
	payload, err := c.request("GETFILES:"+rel, "FILES:")
	if err != nil {
		return nil, err
	}
	var files []FileData
	if err := json.Unmarshal([]byte(payload), &files); err != nil {
		return nil, fmt.Errorf("invalid file list from server: %w", err)
	}
	return files, nil
}

// beginTransfer makes the current connection cancellable and returns a function that ends it.
// Callers must hold mu.
func (c *Client) beginTransfer() (end func()) {
	c.cancelMu.Lock()
	c.cancelled = false
	c.active = c.conn
	c.cancelMu.Unlock()
	return func() {
		c.cancelMu.Lock()
		c.active = nil
		c.cancelMu.Unlock()
	}
}

// downloadLocked fetches the remote file rel into the new file dest. Callers must hold mu.
// A partial file is removed on failure.
func (c *Client) downloadLocked(rel, dest string, progress ProgressHandler) error {
	created := false
	err := c.receiveLocked("REQUEST:"+rel, 0, func(int64, int64) (*os.File, error) {
		f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		created = err == nil
		return f, err
	}, progress)
	if err != nil && created {
		os.Remove(dest)
	}
	return err
}

// receiveLocked sends cmd, expects SIZE:<total> (or SIZE:<total>:<mtime>) and then
// total-offset bytes, which it writes to the file open returns (given total and mtime, 0 if absent). Callers must hold mu. When the server answers with an
// error the connection stays usable (c.conn != nil); any failure after SIZE closes it.
func (c *Client) receiveLocked(cmd string, offset int64, open func(total, mtime int64) (*os.File, error), progress ProgressHandler) error {
	reply, err := c.request(cmd, "SIZE:")
	if err != nil {
		return err
	}
	sizeStr, mtimeStr, hasMtime := strings.Cut(reply, ":")
	size, err := strconv.ParseInt(sizeStr, 10, 64)
	var mtime int64
	if err == nil && hasMtime {
		mtime, err = strconv.ParseInt(mtimeStr, 10, 64)
	}
	if err != nil || size < 0 || size < offset {
		c.closeLocked() // the stream that follows can't be framed
		return fmt.Errorf("invalid file size from server: %q", sizeStr)
	}

	file, err := open(size, mtime)
	if err != nil {
		// The server is already streaming; drop the connection so it doesn't desync.
		c.closeLocked()
		return err
	}
	defer file.Close()

	if progress == nil {
		progress = ProgressFunc(func(int64, int64) {})
	}
	progress.OnProgress(offset, size)
	pw := &progressWriter{w: file, done: offset, total: size, report: progress}
	if _, err := io.CopyN(pw, c.reader, size-offset); err != nil {
		c.closeLocked()
		if c.wasCancelled() {
			return ErrCancelled
		}
		return fmt.Errorf("transfer interrupted: %w", err)
	}
	if err := file.Close(); err != nil {
		return err
	}
	progress.OnProgress(size, size)
	return nil
}

// CancelTransfer aborts the download or upload in progress by closing its connection.
// It deliberately doesn't take mu, which the transfer is holding.
func (c *Client) CancelTransfer() {
	c.cancelMu.Lock()
	defer c.cancelMu.Unlock()
	if c.active != nil {
		c.cancelled = true
		c.active.Close()
	}
}

func (c *Client) wasCancelled() bool {
	c.cancelMu.Lock()
	defer c.cancelMu.Unlock()
	return c.cancelled
}

// ProgressHandler receives transfer progress in bytes.
type ProgressHandler interface {
	OnProgress(done, total int64)
}

// ProgressFunc adapts a plain function to ProgressHandler.
type ProgressFunc func(done, total int64)

func (f ProgressFunc) OnProgress(done, total int64) { f(done, total) }

// progressWriter forwards writes and reports progress at most every 100ms.
type progressWriter struct {
	w           io.Writer
	done, total int64
	last        time.Time
	report      ProgressHandler
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.done += int64(n)
	if now := time.Now(); now.Sub(p.last) > 100*time.Millisecond {
		p.last = now
		p.report.OnProgress(p.done, p.total)
	}
	return n, err
}
