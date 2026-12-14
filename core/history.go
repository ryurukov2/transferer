package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// MaxHistory is how many transfers History keeps (newest first).
const MaxHistory = 50

// HistoryEntry is one finished, cancelled or failed transfer.
type HistoryEntry struct {
	Time      int64  `json:"time"`      // Unix milliseconds
	Direction string `json:"direction"` // "download", "upload" (this device as client), "sent", "received" (as server)
	Kind      string `json:"kind"`      // "file", "folder" or "files" (an upload batch)
	Name      string `json:"name"`      // remote path, or a label such as "3 files"
	Peer      string `json:"peer"`      // the other device's address
	Size      int64  `json:"size"`      // bytes transferred (or expected, when it didn't finish)
	Result    string `json:"result"`    // "done", "cancelled" or "failed"
	Error     string `json:"error,omitempty"`
	Local     string `json:"local,omitempty"` // where a download was saved
	Files     int    `json:"files,omitempty"` // "sent" entries: files merged into this one (0 or 1: just Name)
}

// sentMergeWindow: files a peer fetches within this time of the previous one (e.g. while it
// downloads a whole folder) are merged into one "sent" entry.
const sentMergeWindow = 10 * time.Second

// History is a small JSON-persisted list of recent transfers. Safe for concurrent use.
type History struct {
	mu      sync.Mutex
	path    string // "" keeps it in memory only
	entries []HistoryEntry
	now     func() time.Time
}

// DefaultHistoryPath is history.json next to the desktop config ("" if there's no config dir).
func DefaultHistoryPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "transferer", "history.json")
}

// LoadHistoryAt reads the history stored at path; a missing or invalid file starts empty.
func LoadHistoryAt(path string) *History {
	h := &History{path: path, now: time.Now}
	if path == "" {
		return h
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return h
	}
	if err := json.Unmarshal(data, &h.entries); err != nil {
		log.Printf("ignoring invalid history %s: %v", path, err)
		h.entries = nil
	}
	if len(h.entries) > MaxHistory {
		h.entries = h.entries[:MaxHistory]
	}
	return h
}

// Add records e (newest first), filling in Time if unset, and saves the list.
func (h *History) Add(e HistoryEntry) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if e.Time == 0 {
		e.Time = h.now().UnixMilli()
	}
	h.entries = append([]HistoryEntry{e}, h.entries...)
	if len(h.entries) > MaxHistory {
		h.entries = h.entries[:MaxHistory]
	}
	return h.saveLocked()
}

// Record adds a client or server transfer whose outcome is err (nil: done).
func (h *History) Record(direction, kind, name, peer, local string, size int64, err error) {
	e := HistoryEntry{Direction: direction, Kind: kind, Name: name, Peer: peer, Size: size, Result: ResultOf(err)}
	if e.Result == "failed" {
		e.Error = err.Error()
	}
	if err == nil {
		e.Local = local
	}
	if err := h.Add(e); err != nil {
		log.Printf("saving history failed: %v", err)
	}
}

// addSent records a file served to peer, merging it into the newest entry when that is a
// "sent" entry from the same peer less than sentMergeWindow old (a folder download).
func (h *History) addSent(name, peer string, size int64) {
	h.mu.Lock()
	now := h.now()
	if len(h.entries) > 0 {
		top := &h.entries[0]
		if top.Direction == "sent" && top.Peer == peer && now.Sub(time.UnixMilli(top.Time)) < sentMergeWindow {
			if top.Files < 1 {
				top.Files = 1
			}
			top.Files++
			top.Kind = "files"
			top.Name = fmt.Sprintf("%d files", top.Files)
			top.Size += size
			top.Time = now.UnixMilli()
			err := h.saveLocked()
			h.mu.Unlock()
			if err != nil {
				log.Printf("saving history failed: %v", err)
			}
			return
		}
	}
	h.mu.Unlock()
	h.Record("sent", "file", name, peer, "", size, nil)
}

// Entries returns a copy of the history, newest first (never nil).
func (h *History) Entries() []HistoryEntry {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]HistoryEntry{}, h.entries...)
}

// Clear empties the history.
func (h *History) Clear() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.entries = nil
	return h.saveLocked()
}

func (h *History) saveLocked() error {
	if h.path == "" {
		return nil
	}
	data, err := json.Marshal(h.entries)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(h.path), 0o755); err != nil {
		return err
	}
	tmp := h.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, h.path)
}

// ResultOf maps a transfer error to "done", "cancelled" or "failed".
func ResultOf(err error) string {
	switch {
	case err == nil:
		return "done"
	case errors.Is(err, ErrCancelled):
		return "cancelled"
	}
	return "failed"
}

// HistoryRecorder records the transfers a Server reports, as "sent"/"received" entries.
// It forwards every activity to next (which may be nil).
type HistoryRecorder struct {
	History *History
	Next    ActivityHandler
}

func (r HistoryRecorder) OnActivity(a *Activity) {
	switch a.Kind {
	case "download":
		r.History.addSent(a.Path, a.Client, a.Size)
	case "upload":
		r.History.Record("received", "file", a.Path, a.Client, "", a.Size, nil)
	}
	if r.Next != nil {
		r.Next.OnActivity(a)
	}
}
