package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistoryPersistsAndCaps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "history.json")
	h := LoadHistoryAt(path)
	h.now = func() time.Time { return time.UnixMilli(1000) }
	for i := 0; i < MaxHistory+5; i++ {
		h.Record("download", "file", fmt.Sprintf("f%d", i), "1.2.3.4:8888", "/x", int64(i), nil)
	}
	got := LoadHistoryAt(path).Entries()
	if len(got) != MaxHistory {
		t.Fatalf("len = %d, want %d", len(got), MaxHistory)
	}
	if got[0].Name != fmt.Sprintf("f%d", MaxHistory+4) || got[0].Time != 1000 || got[0].Result != "done" || got[0].Local != "/x" {
		t.Errorf("newest = %+v", got[0])
	}
	if err := h.Clear(); err != nil {
		t.Fatal(err)
	}
	if n := len(LoadHistoryAt(path).Entries()); n != 0 {
		t.Errorf("after clear: %d entries", n)
	}
}

func TestHistoryResults(t *testing.T) {
	h := LoadHistoryAt("")
	h.Record("upload", "files", "2 files", "p", "", 5, fmt.Errorf("wrapped: %w", ErrCancelled))
	h.Record("download", "file", "a", "p", "/local", 5, errors.New("boom"))
	e := h.Entries()
	if e[0].Result != "failed" || e[0].Error != "boom" || e[0].Local != "" {
		t.Errorf("failed entry = %+v", e[0])
	}
	if e[1].Result != "cancelled" || e[1].Error != "" {
		t.Errorf("cancelled entry = %+v", e[1])
	}
	if Entries := LoadHistoryAt("").Entries(); Entries == nil {
		t.Error("Entries returned nil")
	}
}

func TestHistoryInvalidFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	os.WriteFile(path, []byte("not json"), 0o644)
	if n := len(LoadHistoryAt(path).Entries()); n != 0 {
		t.Errorf("invalid file gave %d entries", n)
	}
}

func TestHistoryRecorder(t *testing.T) {
	h := LoadHistoryAt("")
	next := &recorder{}
	r := HistoryRecorder{History: h, Next: next}
	r.OnActivity(&Activity{Kind: "connected", Client: "c"})
	r.OnActivity(&Activity{Kind: "download", Client: "c", Path: "a.txt", Size: 3})
	r.OnActivity(&Activity{Kind: "upload", Client: "c", Path: "b.txt", Size: 4})
	e := h.Entries()
	if len(e) != 2 || e[0].Direction != "received" || e[1].Direction != "sent" || e[1].Size != 3 {
		t.Errorf("entries = %+v", e)
	}
	if len(next.acts) != 3 {
		t.Errorf("forwarded %d activities", len(next.acts))
	}
}

func TestHistoryMergesSentBurst(t *testing.T) {
	h := LoadHistoryAt("")
	now := time.UnixMilli(1_000_000)
	h.now = func() time.Time { return now }
	r := HistoryRecorder{History: h}
	r.OnActivity(&Activity{Kind: "download", Client: "a", Path: "f/1", Size: 1})
	now = now.Add(time.Second)
	r.OnActivity(&Activity{Kind: "download", Client: "a", Path: "f/2", Size: 2})
	r.OnActivity(&Activity{Kind: "download", Client: "b", Path: "x", Size: 5}) // other peer
	now = now.Add(time.Minute)
	r.OnActivity(&Activity{Kind: "download", Client: "b", Path: "y", Size: 7}) // much later
	e := h.Entries()
	if len(e) != 3 || e[2].Name != "2 files" || e[2].Size != 3 || e[2].Kind != "files" || e[1].Name != "x" || e[0].Name != "y" {
		t.Errorf("entries = %+v", e)
	}
}
