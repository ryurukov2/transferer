package mobile

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) OnEvent(name, data string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, name+" "+data)
}

func newTestApp(t *testing.T) (*App, string) {
	t.Helper()
	root := t.TempDir()
	shared := filepath.Join(root, "files")
	return New(filepath.Join(root, "config.json"), shared, filepath.Join(root, "cache"), &recorder{}), shared
}

func call(t *testing.T, a *App, method string, args any) string {
	t.Helper()
	data, _ := json.Marshal(args)
	out, err := a.Call(method, string(data))
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	return out
}

func TestDefaultsAndSettings(t *testing.T) {
	a, shared := newTestApp(t)
	if got := call(t, a, "GetSharedDir", nil); got != `"`+shared+`"` {
		t.Fatalf("shared dir = %s", got)
	}
	if got := call(t, a, "GetSaveDir", nil); got != `"`+shared+`"` {
		t.Fatalf("save dir = %s", got)
	}
	if _, err := os.Stat(shared); err != nil {
		t.Fatalf("default dir not created: %v", err)
	}
	call(t, a, "SetAllowUploads", map[string]any{"on": true})
	call(t, a, "SetRequirePairing", map[string]any{"on": true})
	if got := call(t, a, "GetAllowUploads", nil); got != "true" {
		t.Fatalf("allow uploads = %s", got)
	}
	// Settings survive a restart.
	b := New(a.cfg.Path(), shared, t.TempDir(), nil)
	if got := call(t, b, "GetRequirePairing", nil); got != "true" {
		t.Fatalf("require pairing after reload = %s", got)
	}
}

func TestListSharedFiles(t *testing.T) {
	a, shared := newTestApp(t)
	if got := call(t, a, "ListSharedFiles", map[string]any{"path": ""}); got != "[]" {
		t.Fatalf("empty folder = %s", got)
	}
	os.WriteFile(filepath.Join(shared, "a.txt"), []byte("hi"), 0o644)
	got := call(t, a, "ListSharedFiles", map[string]any{"path": ""})
	if !strings.Contains(got, `"name":"a.txt"`) || !strings.Contains(got, `"size":2`) {
		t.Fatalf("list = %s", got)
	}
	if _, err := a.Call("ListSharedFiles", `{"path":"../.."}`); err == nil {
		t.Fatal("expected traversal to fail")
	}
}

func TestErrors(t *testing.T) {
	a, _ := newTestApp(t)
	if _, err := a.Call("Nope", ""); err == nil {
		t.Fatal("expected unknown method error")
	}
	if _, err := a.Call("Connect", "{bad"); err == nil {
		t.Fatal("expected invalid JSON error")
	}
	if _, err := a.Call("GetRemoteDir", ""); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("remote dir without connection: %v", err)
	}
}

func TestStageUpload(t *testing.T) {
	a, _ := newTestApp(t)
	chunk := func(id, s string, first bool) map[string]any {
		return map[string]any{"id": id, "name": "x.bin", "data": base64.StdEncoding.EncodeToString([]byte(s)), "first": first}
	}
	call(t, a, "StageUpload", chunk("u1", "old", true))
	call(t, a, "StageUpload", chunk("u1", "hel", true)) // first restarts the file
	call(t, a, "StageUpload", chunk("u1", "lo", false))
	call(t, a, "StageUpload", chunk("u2", "other", true)) // same name, separate upload
	data, err := os.ReadFile(filepath.Join(a.stageDir, "u1", "x.bin"))
	if err != nil || string(data) != "hello" {
		t.Fatalf("staged = %q, %v", data, err)
	}
	for _, name := range []string{"", "../x", "a/b", ".."} {
		if _, err := a.Call("StageUpload", `{"id":"u3","name":"`+name+`","data":"","first":true}`); err == nil {
			t.Fatalf("name %q accepted", name)
		}
	}
	for _, id := range []string{"", "..", "a/b", "../u1"} {
		if _, err := a.Call("StageUpload", `{"id":"`+id+`","name":"x.bin","data":"","first":true}`); err == nil {
			t.Fatalf("id %q accepted", id)
		}
		if _, err := a.Call("DiscardStaged", `{"id":"`+id+`"}`); err == nil {
			t.Fatalf("discard id %q accepted", id)
		}
	}
	// Not connected: the upload fails but the staged copy is still removed.
	if _, err := a.Call("UploadStaged", `{"id":"u1","name":"x.bin"}`); err == nil {
		t.Fatal("expected upload without connection to fail")
	}
	if _, err := os.Stat(filepath.Join(a.stageDir, "u1")); !os.IsNotExist(err) {
		t.Fatalf("staged upload kept: %v", err)
	}
	call(t, a, "DiscardStaged", map[string]any{"id": "u2"})
	if _, err := os.Stat(filepath.Join(a.stageDir, "u2")); !os.IsNotExist(err) {
		t.Fatalf("discarded upload kept: %v", err)
	}
}

func TestStartupClearsStaging(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "cache")
	left := filepath.Join(cache, "upload", "old", "x.bin")
	os.MkdirAll(filepath.Dir(left), 0o755)
	os.WriteFile(left, []byte("partial"), 0o644)
	New("", root, cache, nil)
	if _, err := os.Stat(filepath.Join(cache, "upload")); !os.IsNotExist(err) {
		t.Fatalf("leftover staging kept: %v", err)
	}
}

func TestActivityEvents(t *testing.T) {
	r := &recorder{}
	root := t.TempDir()
	a := New("", root, root, r)
	a.progress("download-progress", "f.txt").OnProgress(1, 2)
	activityForwarder{a}.OnActivity(nil)
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.events) != 2 || r.events[0] != `download-progress {"done":1,"path":"f.txt","total":2}` {
		t.Fatalf("events = %q", r.events)
	}
}

func TestFolders(t *testing.T) {
	a, shared := newTestApp(t)
	os.MkdirAll(filepath.Join(shared, "b", "inner"), 0o755)
	os.MkdirAll(filepath.Join(shared, "a"), 0o755)
	os.WriteFile(filepath.Join(shared, "f.txt"), nil, 0o644)

	var got folderListing
	json.Unmarshal([]byte(call(t, a, "ListFolders", map[string]any{"path": shared + "/"})), &got)
	if got.Path != shared || got.Parent != filepath.Dir(shared) || strings.Join(got.Folders, ",") != "a,b" {
		t.Fatalf("listing = %+v", got)
	}
	json.Unmarshal([]byte(call(t, a, "ListFolders", map[string]any{"path": "/"})), &got)
	if got.Parent != "" {
		t.Fatalf("root parent = %q", got.Parent)
	}
	if got := call(t, a, "GetAppDir", nil); got != `"`+shared+`"` {
		t.Fatalf("app dir = %s", got)
	}

	dir := filepath.Join(shared, "b")
	call(t, a, "SetSharedDir", map[string]any{"path": dir})
	call(t, a, "SetSaveDir", map[string]any{"path": dir})
	if a.cfg.SharedDir() != dir || a.cfg.SaveDir() != dir {
		t.Fatalf("dirs = %s, %s", a.cfg.SharedDir(), a.cfg.SaveDir())
	}
	for _, bad := range []string{"", "relative", filepath.Join(shared, "missing"), filepath.Join(shared, "f.txt")} {
		if _, err := a.Call("SetSaveDir", `{"path":"`+bad+`"}`); err == nil {
			t.Fatalf("SetSaveDir(%q) accepted", bad)
		}
		if _, err := a.Call("ListFolders", `{"path":"`+bad+`"}`); err == nil {
			t.Fatalf("ListFolders(%q) accepted", bad)
		}
	}
}

func TestHistoryCalls(t *testing.T) {
	a, _ := newTestApp(t)
	if got := call(t, a, "GetHistory", nil); got != "[]" {
		t.Errorf("GetHistory = %s", got)
	}
	a.history.Record("download", "file", "a.txt", "1.2.3.4:8888", "", 3, nil)
	if got := call(t, a, "GetHistory", nil); !strings.Contains(got, `"name":"a.txt"`) {
		t.Errorf("GetHistory = %s", got)
	}
	call(t, a, "ClearHistory", nil)
	if got := call(t, a, "GetHistory", nil); got != "[]" {
		t.Errorf("after clear = %s", got)
	}
}

func TestUploadSharedValidation(t *testing.T) {
	a, _ := newTestApp(t)
	outside := filepath.Join(t.TempDir(), "x.txt")
	os.WriteFile(outside, []byte("x"), 0o644)
	for _, f := range []string{outside, a.shareDir, filepath.Join(a.shareDir, "..", "upload", "x"), "rel/x.txt"} {
		if _, err := a.Call("UploadShared", `{"file":`+strconvQuote(f)+`}`); err == nil || !strings.Contains(err.Error(), "invalid shared file") {
			t.Errorf("%s: err = %v", f, err)
		}
	}
	inside := filepath.Join(a.shareDir, "1", "x.txt")
	if _, err := a.Call("UploadShared", `{"file":`+strconvQuote(inside)+`}`); err == nil || !strings.Contains(err.Error(), "gone") {
		t.Errorf("missing shared file: %v", err)
	}
	os.MkdirAll(filepath.Dir(inside), 0o755)
	os.WriteFile(inside, []byte("x"), 0o644)
	other := filepath.Join(a.shareDir, "2", "y.txt") // another share, still being copied
	os.MkdirAll(filepath.Dir(other), 0o755)
	os.WriteFile(other, []byte("y"), 0o644)
	call(t, a, "DiscardShared", map[string]any{"files": []string{inside}})
	if _, err := os.Stat(filepath.Dir(inside)); !os.IsNotExist(err) {
		t.Errorf("discarded share's folder kept: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("other share deleted: %v", err)
	}
	if _, err := a.Call("DiscardShared", `{"files":[`+strconvQuote(outside)+`]}`); err == nil {
		t.Error("discarding outside the share folder accepted")
	}
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
