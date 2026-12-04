// Package core is the Wails-free heart of Transferer: LAN discovery, the TCP file
// protocol (server and client), path checks and remembered settings. The desktop app
// wraps it, and it is kept simple enough to bind with gomobile later.
package core

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const (
	UDPPort          = 9999
	TCPPort          = 8888
	discoveryMessage = "DISCOVER_FILE_SERVER"
	discoveryReply   = "FILE_SERVER_RESPONSE:"
	messageDelim     = "\r\n"
)

type FileData struct {
	Name     string `json:"name"`
	IsFolder bool   `json:"isFolder"`
	Size     int64  `json:"size"`
}

// ListDir returns the visible entries of dir, folders first, then alphabetically.
func ListDir(dir string) ([]FileData, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	files := make([]FileData, 0, len(entries))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		fd := FileData{Name: e.Name(), IsFolder: e.IsDir()}
		if info, err := e.Info(); err == nil && !e.IsDir() {
			fd.Size = info.Size()
		}
		files = append(files, fd)
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].IsFolder != files[j].IsFolder {
			return files[i].IsFolder
		}
		return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name)
	})
	return files, nil
}

var ErrOutsideRoot = errors.New("path is outside the shared folder")

// ResolveInside joins a slash-separated relative path (as sent over the wire) onto root,
// rejecting anything that could escape it, such as "../secret", "/etc/passwd" or a
// symlink pointing outside root.
// An empty path refers to root itself.
func ResolveInside(root, rel string) (string, error) {
	if rel == "" {
		return root, nil
	}
	local := filepath.FromSlash(rel)
	if !filepath.IsLocal(local) {
		return "", ErrOutsideRoot
	}
	path := filepath.Join(root, local)
	// Symlinks inside the shared folder must not lead out of it.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			return "", err
		}
		if rel, err := filepath.Rel(realRoot, real); err != nil || !filepath.IsLocal(rel) && rel != "." {
			return "", ErrOutsideRoot
		}
	}
	return path, nil
}

// UniquePath returns a path in dir for name that doesn't exist yet,
// turning "report.pdf" into "report (1).pdf", "report (2).pdf", ...
func UniquePath(dir, name string) string {
	for i := 0; ; i++ {
		path := candidatePath(dir, name, i)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return path
		}
	}
}

// candidatePath returns the i-th name UniquePath tries: "report.pdf", "report (1).pdf", ...
func candidatePath(dir, name string, i int) string {
	if i == 0 {
		return filepath.Join(dir, name)
	}
	ext := filepath.Ext(name)
	return filepath.Join(dir, fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext))
}

var (
	logMu  sync.Mutex
	logDir = func() string {
		if dir, err := os.UserCacheDir(); err == nil {
			return filepath.Join(dir, "transferer", "logs")
		}
		return "logs"
	}()
)

func writeLog(filename, line string) {
	logMu.Lock()
	defer logMu.Unlock()
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		log.Println(err)
		return
	}
	f, err := os.OpenFile(filepath.Join(logDir, filename), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		log.Println(err)
		return
	}
	defer f.Close()
	log.New(f, "", log.LstdFlags).Println(line)
}
