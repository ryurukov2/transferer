package core

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// visibleFiles lists the names in dir that don't start with a dot.
func visibleFiles(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, n := range entries(t, dir) {
		if !strings.HasPrefix(n, ".") {
			out = append(out, n)
		}
	}
	return out
}

func content(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i * 7)
	}
	return b
}

// interrupt imitates a download of rel (data) whose connection breaks after half of it.
func interrupt(t *testing.T, rel string, data []byte, save string) {
	t.Helper()
	c := fakeServer(t, fmt.Sprintf("SIZE:%d\n%s", len(data), data[:len(data)/2]))
	if _, err := c.Download(rel, save, nil); err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("err = %v, want an interrupted transfer", err)
	}
}

func TestResumeDownload(t *testing.T) {
	shared, save := t.TempDir(), t.TempDir()
	data := content(4 << 20)
	os.WriteFile(filepath.Join(shared, "big.bin"), data, 0o644)
	srv := NewServer(staticDir(shared))
	rec := &recorder{}
	srv.SetActivityHandler(rec)

	interrupt(t, "big.bin", data, save)
	part, meta := partPaths(save, "big.bin")
	info, err := os.Stat(part)
	if err != nil || info.Size() != int64(len(data)/2) {
		t.Fatalf("partial file: %v, %v", info, err)
	}
	if _, err := os.Stat(meta); err != nil {
		t.Fatalf("sidecar missing: %v", err)
	}

	var first int64 = -1
	c := connectTo(t, srv)
	dest, err := c.Download("big.bin", save, ProgressFunc(func(done, _ int64) {
		if first < 0 {
			first = done
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	if first != info.Size() {
		t.Errorf("progress started at %d, want the partial size %d", first, info.Size())
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, data) {
		t.Error("resumed file differs from the original")
	}
	if got := entries(t, save); len(got) != 1 || got[0] != "big.bin" {
		t.Errorf("save folder = %v, want only big.bin", got)
	}
	if !rec.has("download", "big.bin") {
		t.Error("resume not reported as a download")
	}
	// The connection is still usable.
	if _, err := c.RemoteDir(); err != nil {
		t.Error(err)
	}
}

func TestResumeFileChanged(t *testing.T) {
	shared, save := t.TempDir(), t.TempDir()
	srv := NewServer(staticDir(shared))
	interrupt(t, "big.bin", content(4<<20), save)

	changed := []byte("now it's short")
	os.WriteFile(filepath.Join(shared, "big.bin"), changed, 0o644)
	dest, err := connectTo(t, srv).Download("big.bin", save, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, changed) {
		t.Errorf("got %q, want the new content", got)
	}
	if got := entries(t, save); len(got) != 1 {
		t.Errorf("leftovers: %v", got)
	}
}

// oldServer imitates a v0.1.0 server: RESUME is unknown, REQUEST sends data in full.
func oldServer(t *testing.T, data []byte) (*Client, *[]string) {
	t.Helper()
	serverConn, clientConn := net.Pipe()
	var seen []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer serverConn.Close()
		r := bufio.NewReader(serverConn)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.TrimSpace(line)
			seen = append(seen, cmd)
			switch {
			case strings.HasPrefix(cmd, "REQUEST:"):
				fmt.Fprintf(serverConn, "SIZE:%d\n", len(data))
				serverConn.Write(data)
			default:
				io.WriteString(serverConn, "ERROR:unknown request\n")
			}
		}
	}()
	c := &Client{conn: clientConn, reader: bufio.NewReader(clientConn)}
	t.Cleanup(func() { c.Close(); <-done })
	return c, &seen
}

func TestResumeOldServerFallsBack(t *testing.T) {
	save := t.TempDir()
	data := content(1000)
	part, meta := partPaths(save, "dir/a.bin")
	os.WriteFile(part, data[:400], 0o644)
	os.WriteFile(meta, []byte(`{"path":"dir/a.bin","size":1000}`), 0o644)

	c, seen := oldServer(t, data)
	dest, err := c.Download("dir/a.bin", save, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, data) {
		t.Error("fallback download differs")
	}
	c.Close()
	if len(*seen) != 2 || (*seen)[0] != "RESUME:400:1000:dir/a.bin" || (*seen)[1] != "REQUEST:dir/a.bin" {
		t.Errorf("requests = %q", *seen)
	}
	if got := entries(t, save); len(got) != 1 || got[0] != "a.bin" {
		t.Errorf("save folder = %v", got)
	}
}

func TestResumeIgnoresUnrelatedPart(t *testing.T) {
	save := t.TempDir()
	data := content(100)
	part, meta := partPaths(save, "a.bin")
	os.WriteFile(part, data[:40], 0o644)
	os.WriteFile(meta, []byte(`{"path":"other/a.bin","size":100}`), 0o644) // not this file

	c, seen := oldServer(t, data)
	if _, err := c.Download("a.bin", save, nil); err != nil {
		t.Fatal(err)
	}
	c.Close()
	if len(*seen) != 1 || (*seen)[0] != "REQUEST:a.bin" {
		t.Errorf("requests = %q", *seen)
	}
}

func TestServerResumeValidation(t *testing.T) {
	shared := t.TempDir()
	os.WriteFile(filepath.Join(shared, "a.txt"), []byte("hello world"), 0o644)
	c := newTestPair(t, shared)
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, cmd := range []string{
		"RESUME:x:11:a.txt", "RESUME:12:11:a.txt", "RESUME:-1:11:a.txt", "RESUME:1:11",
		"RESUME:1:11:../a.txt", "RESUME:1:10:a.txt",
	} {
		if _, err := c.request(cmd, "SIZE:"); err == nil {
			t.Errorf("%s accepted", cmd)
		}
	}
	size, err := c.request("RESUME:6:11:a.txt", "SIZE:")
	if err != nil || size != "11" {
		t.Fatalf("size = %q, %v", size, err)
	}
	rest := make([]byte, 5)
	if _, err := io.ReadFull(c.reader, rest); err != nil || string(rest) != "world" {
		t.Errorf("rest = %q, %v", rest, err)
	}
	// Paths with colons are fine: only the first two fields are numbers.
	os.WriteFile(filepath.Join(shared, "x:1:2"), []byte("abc"), 0o644)
	if size, err := c.request("RESUME:1:3:x:1:2", "SIZE:"); err != nil || size != "3" {
		t.Errorf("colon path: %q, %v", size, err)
	}
}
