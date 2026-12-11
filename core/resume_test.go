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
	"time"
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

// interrupt imitates a download of the shared file rel whose connection breaks halfway.
func interrupt(t *testing.T, shared, rel, save string) {
	t.Helper()
	data, _ := os.ReadFile(filepath.Join(shared, rel))
	info, _ := os.Stat(filepath.Join(shared, rel))
	c := fakeServer(t, fmt.Sprintf("SIZE:%d:%d\n%s", len(data), info.ModTime().UnixNano(), data[:len(data)/2]))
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

	interrupt(t, shared, "big.bin", save)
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
	rec.mu.Lock()
	var sent int64
	for _, a := range rec.acts {
		if a.Kind == "download" {
			sent = a.Size
		}
	}
	rec.mu.Unlock()
	if sent != int64(len(data))-info.Size() {
		t.Errorf("reported %d bytes, want the %d actually sent", sent, int64(len(data))-info.Size())
	}
	if _, err := c.RemoteDir(); err != nil {
		t.Error(err)
	}
}

func TestResumeFileChanged(t *testing.T) {
	shared, save := t.TempDir(), t.TempDir()
	file := filepath.Join(shared, "big.bin")
	os.WriteFile(file, content(1<<20), 0o644)
	srv := NewServer(staticDir(shared))
	interrupt(t, shared, "big.bin", save)

	// Same size, different content and mtime: must not be resumed into a mix.
	changed := bytes.Repeat([]byte{'z'}, 1<<20)
	os.WriteFile(file, changed, 0o644)
	later := time.Now().Add(time.Hour)
	os.Chtimes(file, later, later)
	dest, err := connectTo(t, srv).Download("big.bin", save, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, changed) {
		t.Error("got a mix of old and new content")
	}
	if got := entries(t, save); len(got) != 1 {
		t.Errorf("leftovers: %v", got)
	}
}

func TestResumeOtherPeer(t *testing.T) {
	shared, save := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(shared, "a.bin"), content(1000), 0o644)
	interrupt(t, shared, "a.bin", save)
	other := bytes.Repeat([]byte{'o'}, 1000) // same name and size on another computer
	c, seen := oldServer(t, other)
	c.addr = "10.0.0.9:8888"
	dest, err := c.Download("a.bin", save, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, other) {
		t.Error("resumed a download from a different computer")
	}
	if len(*seen) != 2 || !strings.HasPrefix((*seen)[0], "FETCH:") {
		t.Errorf("requests = %q", *seen)
	}
}

func TestResumeLongName(t *testing.T) {
	shared, save := t.TempDir(), t.TempDir()
	name := strings.Repeat("n", 246) + ".bin" // 250 bytes
	data := content(3000)
	if err := os.WriteFile(filepath.Join(shared, name), data, 0o644); err != nil {
		t.Skipf("filesystem refuses long names: %v", err)
	}
	interrupt(t, shared, name, save)
	dest, err := newTestPair(t, shared).Download(name, save, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, data) || filepath.Base(dest) != name {
		t.Errorf("dest = %s", dest)
	}
}

func TestResumeRefusesSymlinkPart(t *testing.T) {
	shared, save := t.TempDir(), t.TempDir()
	os.WriteFile(filepath.Join(shared, "a.bin"), content(1000), 0o644)
	interrupt(t, shared, "a.bin", save)
	part, _ := partPaths(save, "a.bin")
	target := filepath.Join(t.TempDir(), "victim")
	os.WriteFile(target, []byte("keep"), 0o644)
	os.Remove(part)
	if err := os.Symlink(target, part); err != nil {
		t.Skip(err)
	}
	if _, err := newTestPair(t, shared).Download("a.bin", save, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Errorf("wrote through a symlink: %q", got)
	}
}

func TestCleanStalePartials(t *testing.T) {
	dir := t.TempDir()
	old := time.Now().Add(-StalePartialAge - time.Hour)
	for _, n := range []string{".transferer-aa.part", ".transferer-aa.part.json", ".transferer-bb.part", "keep.part"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o644)
		if n != ".transferer-bb.part" {
			os.Chtimes(filepath.Join(dir, n), old, old)
		}
	}
	CleanStalePartials(dir)
	if got := entries(t, dir); len(got) != 2 || got[0] != ".transferer-bb.part" || got[1] != "keep.part" {
		t.Errorf("left %v", got)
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
	os.WriteFile(meta, []byte(`{"path":"dir/a.bin","size":1000,"mtime":5}`), 0o644)

	c, seen := oldServer(t, data)
	dest, err := c.Download("dir/a.bin", save, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(dest); !bytes.Equal(got, data) {
		t.Error("fallback download differs")
	}
	c.Close()
	if len(*seen) != 2 || (*seen)[0] != "RESUME:400:1000:5:dir/a.bin" || (*seen)[1] != "REQUEST:dir/a.bin" {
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
	os.WriteFile(meta, []byte(`{"path":"other/a.bin","size":100,"mtime":5}`), 0o644) // not this file

	c, seen := oldServer(t, data)
	if _, err := c.Download("a.bin", save, nil); err != nil {
		t.Fatal(err)
	}
	c.Close()
	if len(*seen) != 2 || (*seen)[0] != "FETCH:a.bin" || (*seen)[1] != "REQUEST:a.bin" {
		t.Errorf("requests = %q", *seen)
	}
}

func TestServerResumeValidation(t *testing.T) {
	shared := t.TempDir()
	os.WriteFile(filepath.Join(shared, "a.txt"), []byte("hello world"), 0o644)
	info, _ := os.Stat(filepath.Join(shared, "a.txt"))
	m := info.ModTime().UnixNano()
	c := newTestPair(t, shared)
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, cmd := range []string{
		"RESUME:x:11:1:a.txt", fmt.Sprintf("RESUME:12:11:%d:a.txt", m), "RESUME:-1:11:1:a.txt", "RESUME:1:11:1",
		fmt.Sprintf("RESUME:1:11:%d:../a.txt", m), fmt.Sprintf("RESUME:1:10:%d:a.txt", m), "RESUME:1:11:12345:a.txt",
	} {
		if _, err := c.request(cmd, "SIZE:"); err == nil {
			t.Errorf("%s accepted", cmd)
		}
	}
	size, err := c.request(fmt.Sprintf("RESUME:6:11:%d:a.txt", m), "SIZE:")
	if err != nil || size != fmt.Sprintf("11:%d", m) {
		t.Fatalf("size = %q, %v", size, err)
	}
	rest := make([]byte, 5)
	if _, err := io.ReadFull(c.reader, rest); err != nil || string(rest) != "world" {
		t.Errorf("rest = %q, %v", rest, err)
	}
	// REQUEST keeps the bare size v0.1.0 clients expect; FETCH adds the mtime.
	if size, err := c.request("REQUEST:a.txt", "SIZE:"); err != nil || size != "11" {
		t.Errorf("REQUEST size = %q, %v", size, err)
	}
	io.ReadFull(c.reader, make([]byte, 11))
	if size, err := c.request("FETCH:a.txt", "SIZE:"); err != nil || size != fmt.Sprintf("11:%d", m) {
		t.Errorf("FETCH size = %q, %v", size, err)
	}
	io.ReadFull(c.reader, make([]byte, 11))
	// Paths with colons are fine: only the first three fields are numbers.
	os.WriteFile(filepath.Join(shared, "x:1:2"), []byte("abc"), 0o644)
	info, _ = os.Stat(filepath.Join(shared, "x:1:2"))
	if size, err := c.request(fmt.Sprintf("RESUME:1:3:%d:x:1:2", info.ModTime().UnixNano()), "SIZE:"); err != nil || !strings.HasPrefix(size, "3:") {
		t.Errorf("colon path: %q, %v", size, err)
	}
}
