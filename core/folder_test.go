package core

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mkfile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadFolder(t *testing.T) {
	parent := t.TempDir()
	shared, save := filepath.Join(parent, "shared"), t.TempDir()
	mkfile(t, filepath.Join(shared, "docs", "a.txt"), "aaa")
	mkfile(t, filepath.Join(shared, "docs", "deep", "er", "b.txt"), "bb")
	mkfile(t, filepath.Join(parent, "secret.txt"), "secret")
	if err := os.Mkdir(filepath.Join(shared, "docs", "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(save, "docs"), 0o755); err != nil { // name already taken
		t.Fatal(err)
	}
	symlinks := os.Symlink(filepath.Join(parent, "secret.txt"), filepath.Join(shared, "docs", "out.txt")) == nil &&
		os.Symlink(filepath.Join(shared, "docs", "deep"), filepath.Join(shared, "docs", "loop")) == nil

	c := newTestPair(t, shared)
	var last, lastTotal int64
	res, err := c.DownloadFolder("docs/", save, ProgressFunc(func(done, total int64) {
		if done < last {
			t.Errorf("progress went backwards: %d after %d", done, last)
		}
		last, lastTotal = done, total
	}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != filepath.Join(save, "docs (1)") || res.Files != 2 {
		t.Errorf("result = %+v", res)
	}
	if symlinks && res.Skipped != 2 {
		t.Errorf("symlinks: skipped = %d, want 2", res.Skipped)
	}
	// Symlinks are listed with their own (platform-dependent) size, so only check consistency.
	if last != lastTotal || last < 5 {
		t.Errorf("final progress %d/%d", last, lastTotal)
	}
	if got, _ := os.ReadFile(filepath.Join(res.Path, "deep", "er", "b.txt")); string(got) != "bb" {
		t.Errorf("nested file = %q", got)
	}
	if !isDir(filepath.Join(res.Path, "empty")) {
		t.Error("empty folder not recreated")
	}
	if _, err := os.Stat(filepath.Join(res.Path, "out.txt")); err == nil {
		t.Error("symlink pointing outside the share was downloaded")
	}
	if _, err := c.RemoteDir(); err != nil {
		t.Errorf("connection unusable afterwards: %v", err)
	}
	if _, err := c.DownloadFolder("../", save, nil); err == nil {
		t.Error("folder outside the share accepted")
	}
}

func TestCancelFolderDownload(t *testing.T) {
	shared, save := t.TempDir(), t.TempDir()
	mkfile(t, filepath.Join(shared, "f", "a.txt"), "small")
	mkfile(t, filepath.Join(shared, "f", "b.bin"), strings.Repeat("x", 4<<20))

	c := newTestPair(t, shared)
	_, err := c.DownloadFolder("f", save, ProgressFunc(func(done, total int64) {
		if done > 5 && done < total {
			c.CancelTransfer()
		}
	}))
	if !errors.Is(err, ErrCancelled) {
		t.Fatalf("err = %v, want ErrCancelled", err)
	}
	if got, _ := os.ReadFile(filepath.Join(save, "f", "a.txt")); string(got) != "small" {
		t.Errorf("completed file not kept: %q", got)
	}
	if _, err := os.Stat(filepath.Join(save, "f", "b.bin")); err == nil {
		t.Error("partial file left behind")
	}
}

// A malicious server must not be able to make the client write outside the target folder.
func TestDownloadFolderRejectsBadNames(t *testing.T) {
	save := t.TempDir()
	serverConn, clientConn := net.Pipe()
	go func() {
		defer serverConn.Close()
		r := bufio.NewReader(serverConn)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			switch strings.TrimSpace(line) {
			case "GETFILES:x":
				fmt.Fprint(serverConn, `FILES:[{"name":"../evil.txt","size":1},{"name":"..","isFolder":true},`+
					`{"name":"a/b","size":1},{"name":"ok.txt","size":2}]`+"\n")
			case "REQUEST:x/ok.txt":
				fmt.Fprint(serverConn, "SIZE:2\nok")
			default:
				fmt.Fprint(serverConn, "ERROR:unexpected\n")
			}
		}
	}()
	c := &Client{conn: clientConn, reader: bufio.NewReader(clientConn)}
	t.Cleanup(c.Close)

	res, err := c.DownloadFolder("x", filepath.Join(save, "in"), nil)
	if err == nil {
		t.Fatal("expected an error: the save folder doesn't exist")
	}
	os.Mkdir(filepath.Join(save, "in"), 0o755)
	res, err = c.DownloadFolder("x", filepath.Join(save, "in"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 1 || res.Skipped != 3 {
		t.Errorf("result = %+v", res)
	}
	if es := entries(t, save); len(es) != 1 {
		t.Errorf("files written outside the target: %v", es)
	}
}

func TestDownloadFolderLimits(t *testing.T) {
	shared, save := t.TempDir(), t.TempDir()
	mkfile(t, filepath.Join(shared, "top", "a", "b", "c", "f.txt"), "x")
	mkfile(t, filepath.Join(shared, "wide", "1.txt"), "1")
	mkfile(t, filepath.Join(shared, "wide", "2.txt"), "2")
	mkfile(t, filepath.Join(shared, "wide", "3.txt"), "3")
	c := newTestPair(t, shared)

	defer func(d, e int) { maxFolderDepth, maxFolderEntries = d, e }(maxFolderDepth, maxFolderEntries)
	maxFolderDepth, maxFolderEntries = 2, 100
	if _, err := c.DownloadFolder("top", save, nil); err == nil || !strings.Contains(err.Error(), "levels deep") {
		t.Errorf("depth limit: err = %v", err)
	}
	maxFolderDepth, maxFolderEntries = 64, 2
	if _, err := c.DownloadFolder("wide", save, nil); err == nil || !strings.Contains(err.Error(), "entries") {
		t.Errorf("entry limit: err = %v", err)
	}
	if es := entries(t, save); len(es) != 0 {
		t.Errorf("hitting a limit still wrote %v", es)
	}
	maxFolderDepth, maxFolderEntries = 3, 100
	if res, err := c.DownloadFolder("top", save, nil); err != nil || res.Files != 1 {
		t.Errorf("within limits: %+v, %v", res, err)
	}
}
