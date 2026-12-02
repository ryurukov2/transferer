package core

import (
	"bufio"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// newTestPair connects a Client to a Server serving dir over an in-memory pipe.
func newTestPair(t *testing.T, dir string) *Client {
	t.Helper()
	return connectTo(t, NewServer(staticDir(dir)))
}

// connectTo connects a Client to srv over an in-memory pipe.
func connectTo(t *testing.T, srv *Server) *Client {
	t.Helper()
	serverConn, clientConn := net.Pipe()
	go srv.handleConn(serverConn)
	c := &Client{conn: clientConn, reader: bufio.NewReader(clientConn)}
	t.Cleanup(c.Close)
	return c
}

func TestProtocolRoundTrip(t *testing.T) {
	shared, save := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(shared, "a.txt"), []byte("hello"), 0o644)
	os.Mkdir(filepath.Join(shared, "sub"), 0o755)
	os.WriteFile(filepath.Join(save, "a.txt"), []byte("existing"), 0o644)

	c := newTestPair(t, shared)

	dir, err := c.RemoteDir()
	if err != nil || dir != shared {
		t.Fatalf("remoteDir = %q, %v", dir, err)
	}

	files, err := c.ListFiles("")
	if err != nil {
		t.Fatal(err)
	}
	want := []FileData{{Name: "sub", IsFolder: true}, {Name: "a.txt", Size: 5}}
	if len(files) != 2 || files[0] != want[0] || files[1] != want[1] {
		t.Fatalf("listFiles = %+v", files)
	}

	path, err := c.Download("a.txt", save, nil)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(path) != "a (1).txt" {
		t.Errorf("expected collision-safe name, got %s", path)
	}
	if got, _ := os.ReadFile(path); string(got) != "hello" {
		t.Errorf("downloaded content = %q", got)
	}

	// Errors must not desync the connection: later requests still work.
	if _, err := c.Download("sub", save, nil); err == nil {
		t.Error("downloading a folder should fail")
	}
	if _, err := c.Download("../etc/passwd", save, nil); err == nil {
		t.Error("path traversal should be rejected")
	}
	if _, err := c.RemoteDir(); err != nil {
		t.Errorf("connection unusable after errors: %v", err)
	}
}

func TestSubfolders(t *testing.T) {
	shared, save := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(shared, "sub", "deeper"), 0o755)
	os.WriteFile(filepath.Join(shared, "sub", "deeper", "n.txt"), []byte("nested"), 0o644)

	c := newTestPair(t, shared)

	files, err := c.ListFiles("sub")
	if err != nil || len(files) != 1 || files[0].Name != "deeper" {
		t.Fatalf("listFiles(sub) = %+v, %v", files, err)
	}
	if _, err := c.ListFiles("../"); err == nil {
		t.Error("listing outside the shared folder should fail")
	}

	path, err := c.Download("sub/deeper/n.txt", save, nil)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(save, "n.txt") {
		t.Errorf("nested file saved to %s, want it directly in the save folder", path)
	}
}

func TestCancelTransfer(t *testing.T) {
	shared, save := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(shared, "big.bin"), make([]byte, 4<<20), 0o644)

	c := newTestPair(t, shared)
	_, err := c.Download("big.bin", save, ProgressFunc(func(done, total int64) {
		if done < total {
			c.CancelTransfer()
		}
	}))
	if !errors.Is(err, ErrCancelled) {
		t.Fatalf("err = %v, want ErrCancelled", err)
	}
	if entries, _ := os.ReadDir(save); len(entries) != 0 {
		t.Errorf("partial file left behind: %v", entries)
	}
}

func TestServerRejectsTraversal(t *testing.T) {
	c := newTestPair(t, t.TempDir())
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, err := c.request("REQUEST:../secret", "SIZE:"); err == nil {
		t.Error("server accepted a path outside the shared folder")
	}
}

// staticDir is a DirProvider that always shares the same folder.
type staticDir string

func (d staticDir) SharedDir() string { return string(d) }
