package core

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// recorder collects server activity.
type recorder struct {
	mu   sync.Mutex
	acts []Activity
}

func (r *recorder) OnActivity(a *Activity) {
	r.mu.Lock()
	r.acts = append(r.acts, *a)
	r.mu.Unlock()
}

func (r *recorder) has(kind, path string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, a := range r.acts {
		if a.Kind == kind && a.Path == path {
			return true
		}
	}
	return false
}

func uploadServer(dir string, allow bool) *Server {
	srv := NewServer(staticDir(dir))
	srv.SetAllowUploads(allow)
	return srv
}

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// visible lists dir's entries, including hidden temp files.
func entries(t *testing.T, dir string) []string {
	t.Helper()
	es, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range es {
		names = append(names, e.Name())
	}
	return names
}

func TestUpload(t *testing.T) {
	shared := t.TempDir()
	os.Mkdir(filepath.Join(shared, "sub"), 0o755)
	os.WriteFile(filepath.Join(shared, "sub", "a.txt"), []byte("old"), 0o644)
	srv := uploadServer(shared, true)
	rec := &recorder{}
	srv.SetActivityHandler(rec)
	c := connectTo(t, srv)

	local := writeTemp(t, "a.txt", "new content")
	var last int64
	saved, err := c.Upload(local, "sub", ProgressFunc(func(done, total int64) { last = done }))
	if err != nil {
		t.Fatal(err)
	}
	if saved != "sub/a (1).txt" || last != 11 {
		t.Errorf("saved = %q, progress = %d", saved, last)
	}
	if got, _ := os.ReadFile(filepath.Join(shared, "sub", "a.txt")); string(got) != "old" {
		t.Errorf("existing file overwritten: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(shared, "sub", "a (1).txt")); string(got) != "new content" {
		t.Errorf("uploaded content = %q", got)
	}
	if !rec.has("upload", "sub/a (1).txt") {
		t.Error("no upload activity reported")
	}

	// Empty files and the shared folder root work too, and the connection stays usable.
	empty := writeTemp(t, "empty.txt", "")
	if saved, err := c.Upload(empty, "", nil); err != nil || saved != "empty.txt" {
		t.Errorf("empty upload = %q, %v", saved, err)
	}
	if _, err := c.RemoteDir(); err != nil {
		t.Error(err)
	}
}

func TestUploadRejected(t *testing.T) {
	shared := t.TempDir()
	local := writeTemp(t, "a.txt", "x")

	c := connectTo(t, uploadServer(shared, false))
	if _, err := c.Upload(local, "", nil); err == nil || !strings.Contains(err.Error(), "turned off") {
		t.Errorf("uploads while off: %v", err)
	}
	if _, err := c.Upload(local, "../", nil); err == nil {
		t.Error("client accepted a folder outside the share")
	}

	conn, r := rawConnTo(t, uploadServer(shared, true))
	for _, req := range []string{
		"UPLOAD:1:../a.txt", "UPLOAD:1:/tmp/a.txt", "UPLOAD:1:.bashrc", "UPLOAD:1:", "UPLOAD:1:missing/a.txt",
		"UPLOAD:x:a.txt", "UPLOAD:-1:a.txt", "UPLOAD:1:..", "UPLOAD:999999999999999:a.txt",
	} {
		if got := roundTrip(t, conn, r, req+"\r\n"); !strings.HasPrefix(got, "ERROR:") {
			t.Fatalf("%s -> %q", req, got)
		}
	}
	if es := entries(t, shared); len(es) != 0 {
		t.Errorf("rejected uploads left files: %v", es)
	}
}

func TestUploadDisconnectMidFile(t *testing.T) {
	shared := t.TempDir()
	conn, r := rawConnTo(t, uploadServer(shared, true))
	if got := roundTrip(t, conn, r, "UPLOAD:100:a.txt\r\n"); got != "READY" {
		t.Fatalf("got %q", got)
	}
	io.WriteString(conn, "0123456789")
	conn.Close()
	waitFor(t, func() bool { return len(entries(t, shared)) == 0 })
}

func TestCancelUpload(t *testing.T) {
	shared := t.TempDir()
	local := writeTemp(t, "big.bin", strings.Repeat("x", 4<<20))
	c := connectTo(t, uploadServer(shared, true))
	_, err := c.Upload(local, "", ProgressFunc(func(done, total int64) {
		if done < total {
			c.CancelTransfer()
		}
	}))
	if !errors.Is(err, ErrCancelled) {
		t.Fatalf("err = %v, want ErrCancelled", err)
	}
	waitFor(t, func() bool { return len(entries(t, shared)) == 0 })
}

func TestUploadToOldServer(t *testing.T) {
	c := fakeServer(t, "ERROR:unknown request\n")
	if _, err := c.Upload(writeTemp(t, "a.txt", "x"), "", nil); !errors.Is(err, ErrUploadUnsupported) {
		t.Errorf("err = %v, want ErrUploadUnsupported", err)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Error("condition not met in time")
}

func TestPlaceFileNeverOverwrites(t *testing.T) {
	for _, links := range []bool{true, false} {
		dir := t.TempDir()
		mkfile(t, filepath.Join(dir, "a.txt"), "first")
		mkfile(t, filepath.Join(dir, "a (1).txt"), "second")
		tmp := filepath.Join(dir, ".upload.part")
		mkfile(t, tmp, "new")
		if !links {
			linkFile = func(string, string) error { return errors.New("links not supported") }
		}
		dest, err := placeFile(tmp, dir, "a.txt")
		linkFile = os.Link
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(dest) != "a (2).txt" {
			t.Errorf("links=%v: placed at %s", links, dest)
		}
		for name, want := range map[string]string{"a.txt": "first", "a (1).txt": "second", "a (2).txt": "new"} {
			if got, _ := os.ReadFile(filepath.Join(dir, name)); string(got) != want {
				t.Errorf("links=%v: %s = %q, want %q", links, name, got, want)
			}
		}
		if _, err := os.Stat(tmp); err == nil {
			t.Errorf("links=%v: temp file left behind", links)
		}
	}
}

func TestValidUploadName(t *testing.T) {
	for _, tc := range []struct {
		name           string
		linux, windows bool
	}{
		{"report.pdf", true, true},
		{"my file (1).txt", true, true},
		{".hidden", false, false},
		{"..", false, false},
		{"a/b", false, false},
		{"", false, false},
		{`a\b`, true, false},
		{"a:b", true, false},
		{"trailing.", true, false},
		{"trailing ", true, false},
		{"what?.txt", true, false},
		{"tab\tname", true, false},
	} {
		if got := validUploadName(tc.name, "linux"); got != tc.linux && runtime.GOOS != "windows" {
			t.Errorf("linux: validUploadName(%q) = %v", tc.name, got)
		}
		if got := validUploadName(tc.name, "windows"); got != tc.windows {
			t.Errorf("windows: validUploadName(%q) = %v", tc.name, got)
		}
	}
}

func TestUploadSizeMustBeDigits(t *testing.T) {
	conn, r := rawConnTo(t, uploadServer(t.TempDir(), true))
	for _, req := range []string{"UPLOAD:+1:a.txt", "UPLOAD: 1:a.txt", "UPLOAD:0x1:a.txt", "UPLOAD::a.txt"} {
		if got := roundTrip(t, conn, r, req+"\r\n"); got != "ERROR:invalid upload size" {
			t.Errorf("%s -> %q", req, got)
		}
	}
}

func TestUploadFiles(t *testing.T) {
	shared := t.TempDir()
	c := connectTo(t, uploadServer(shared, true))
	a := writeTemp(t, "a.txt", "aaa")
	b := writeTemp(t, "b.txt", "bbbbb")
	var last, lastTotal int64
	saved, err := c.UploadFiles([]string{a, b}, "", ProgressFunc(func(done, total int64) {
		if done < last {
			t.Errorf("progress went back: %d after %d", done, last)
		}
		last, lastTotal = done, total
	}))
	if err != nil || len(saved) != 2 || saved[0] != "a.txt" || saved[1] != "b.txt" {
		t.Fatalf("saved = %v, %v", saved, err)
	}
	if last != 8 || lastTotal != 8 {
		t.Errorf("progress = %d/%d, want 8/8", last, lastTotal)
	}
	if got, _ := os.ReadFile(filepath.Join(shared, "b.txt")); string(got) != "bbbbb" {
		t.Errorf("b.txt = %q", got)
	}

	// A missing file or a folder fails before anything is sent.
	if _, err := c.UploadFiles([]string{a, filepath.Join(t.TempDir(), "nope")}, "", nil); err == nil {
		t.Error("missing file accepted")
	}
	if _, err := c.UploadFiles([]string{a, t.TempDir()}, "", nil); err == nil {
		t.Error("folder accepted")
	}
	if _, err := c.UploadFiles(nil, "", nil); err == nil {
		t.Error("empty list accepted")
	}
	if n := len(entries(t, shared)); n != 2 {
		t.Errorf("shared has %d entries, want 2", n)
	}
}
