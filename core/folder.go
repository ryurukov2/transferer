package core

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// FolderResult describes a finished folder download.
type FolderResult struct {
	Path    string // local folder the files were saved into
	Files   int    // files downloaded
	Skipped int    // files the server refused to send (unreadable, symlinked folders, ...)
}

// Limits on what DownloadFolder will walk, so a huge or malicious tree can't run forever.
// Variables so tests can lower them.
var (
	maxFolderDepth   = 64
	maxFolderEntries = 100_000
)

type remoteFile struct {
	rel  string
	size int64
}

// DownloadFolder fetches the remote folder rel and everything below it into a new folder
// in saveDir (named like the remote one, with " (1)" etc. if taken), recreating the tree.
// progress (which may be nil) is told the bytes received across all files.
//
// The tree is listed first (at most maxFolderDepth levels and maxFolderEntries entries,
// otherwise it fails before writing anything). Files the server refuses are skipped and counted. On cancel or a lost connection the
// files completed so far are kept and only the partial file is removed.
func (c *Client) DownloadFolder(rel, saveDir string, progress ProgressHandler) (*FolderResult, error) {
	if rel == "" || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return nil, fmt.Errorf("invalid folder path %q", rel)
	}
	rel = path.Clean(rel)
	if progress == nil {
		progress = ProgressFunc(func(int64, int64) {})
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.beginTransfer()()

	var (
		dirs    []string
		files   []remoteFile
		total   int64
		invalid int
	)
	seen := 0
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		if depth > maxFolderDepth {
			return fmt.Errorf("folder is nested more than %d levels deep", maxFolderDepth)
		}
		entries, err := c.listLocked(dir)
		if err != nil {
			return err
		}
		if seen += len(entries); seen > maxFolderEntries {
			return fmt.Errorf("folder has more than %d entries", maxFolderEntries)
		}
		for _, e := range entries {
			if !validName(e.Name) {
				invalid++ // a name that could escape the target folder
				continue
			}
			child := path.Join(dir, e.Name)
			if e.IsFolder {
				dirs = append(dirs, child)
				if err := walk(child, depth+1); err != nil {
					return err
				}
			} else {
				files = append(files, remoteFile{child, e.Size})
				total += e.Size
			}
		}
		return nil
	}
	if err := walk(rel, 0); err != nil {
		if c.wasCancelled() {
			return nil, ErrCancelled
		}
		return nil, err
	}

	top := UniquePath(saveDir, path.Base(rel))
	local := func(remote string) string {
		inner := remote[len(rel)+1:] // remote is always below rel
		return filepath.Join(top, filepath.FromSlash(inner))
	}
	if err := os.Mkdir(top, 0o755); err != nil {
		return nil, err
	}
	for _, d := range dirs {
		if err := os.MkdirAll(local(d), 0o755); err != nil {
			return nil, err
		}
	}

	res := &FolderResult{Path: top, Skipped: invalid}
	var base int64
	progress.OnProgress(0, total)
	for _, f := range files {
		err := c.downloadLocked(f.rel, local(f.rel), ProgressFunc(func(done, _ int64) {
			progress.OnProgress(base+done, total)
		}))
		switch {
		case err == nil:
			res.Files++
		case c.conn != nil && !c.wasCancelled():
			res.Skipped++ // the server answered with an error; the connection is fine
		default:
			return res, err
		}
		base += f.size
	}
	progress.OnProgress(total, total)
	return res, nil
}

// validName reports whether name is a single, harmless path element.
func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`) &&
		filepath.IsLocal(name)
}
