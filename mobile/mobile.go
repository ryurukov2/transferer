// Package mobile wraps core for gomobile (gomobile bind -target=android ./mobile).
//
// gomobile only binds simple types, so the Android plugin talks to Go through a single
// entry point: Call(method, argsJSON) returns a JSON result. Events (progress, server
// activity) go to a Listener as (name, JSON) pairs. The method names match the exported
// functions of frontend/src/lib/api.js, which keeps the native plugin a thin forwarder.
package mobile

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"time"

	"transferer/core"
)

// Listener receives events; data is a JSON object.
type Listener interface {
	OnEvent(name, data string)
}

// App holds the server, the client and the settings of one Android app instance.
type App struct {
	cfg      *core.Config
	server   *core.Server
	client   *core.Client
	history  *core.History
	listener Listener
	stageDir string // where picked files are assembled before uploading
	shareDir string // where the Android plugin copies files shared to the app
	appDir   string // the default folder, usable without storage permission
}

// New creates the app. configPath is the settings file, defaultDir the folder used for
// sharing and saving until the user changes them, cacheDir a scratch folder for uploads.
func New(configPath, defaultDir, cacheDir string, l Listener) *App {
	os.MkdirAll(defaultDir, 0o755)
	cfg := core.LoadConfigAt(configPath, defaultDir, defaultDir)
	a := &App{
		cfg:      cfg,
		server:   core.NewServer(cfg),
		client:   core.NewClient(),
		history:  core.LoadHistoryAt(filepath.Join(filepath.Dir(configPath), "history.json")),
		listener: l,
		stageDir: filepath.Join(cacheDir, "upload"),
		shareDir: filepath.Join(cacheDir, "shared"),
		appDir:   defaultDir,
	}
	os.RemoveAll(a.stageDir) // leftovers from uploads abandoned in an earlier run
	os.RemoveAll(a.shareDir) // files shared in an earlier run (the plugin copies new ones after New)
	go core.CleanStalePartials(cfg.SaveDir()) // abandoned partial downloads
	a.server.SetAllowUploads(cfg.AllowUploads())
	a.server.SetRequirePairing(cfg.RequirePairing())
	a.server.SetActivityHandler(core.HistoryRecorder{History: a.history, Next: activityForwarder{a}})
	return a
}

// activityForwarder sends server activity as "server-activity" events. It is unexported
// so gomobile doesn't try to bind core.Activity.
type activityForwarder struct{ a *App }

func (f activityForwarder) OnActivity(act *core.Activity) { f.a.emit("server-activity", act) }

func (a *App) emit(name string, v any) {
	if a.listener == nil {
		return
	}
	data, _ := json.Marshal(v)
	a.listener.OnEvent(name, string(data))
}

func (a *App) progress(event, path string) core.ProgressHandler {
	h, _ := a.sizedProgress(event, path)
	return h
}

// sizedProgress is progress that also remembers the total it last saw (for the history).
func (a *App) sizedProgress(event, path string) (core.ProgressHandler, *int64) {
	size := new(int64)
	return core.ProgressFunc(func(done, total int64) {
		*size = total
		a.emit(event, map[string]any{"path": path, "done": done, "total": total})
	}), size
}

// args is the union of every method's arguments.
type args struct {
	Path      string   `json:"path"`
	Addr      string   `json:"addr"`
	Code      string   `json:"code"`
	On        bool     `json:"on"`
	ID        string   `json:"id"` // upload id for StageUpload / UploadStaged / DiscardStaged
	Name      string   `json:"name"`
	Data      string   `json:"data"` // base64 chunk for StageUpload
	First     bool     `json:"first"`
	Base      int64    `json:"base"`  // UploadStaged: bytes of earlier files in the same batch
	Total     int64    `json:"total"` // UploadStaged: size of the whole batch (0: just this file)
	Label     string   `json:"label"` // UploadStaged / UploadShared: progress label for the batch
	File      string   `json:"file"`  // UploadShared: a file the plugin copied into cacheDir/shared
	Files     []string `json:"files"` // DiscardShared: shared files to delete
	TimeoutMs int64    `json:"timeoutMs"`
	Networks  []string `json:"networks"`
}

// Call runs method with JSON arguments and returns its JSON-encoded result ("null" when
// there is none). Errors carry the same messages as on desktop.
func (a *App) Call(method, argsJSON string) (string, error) {
	var p args
	if argsJSON != "" {
		if err := json.Unmarshal([]byte(argsJSON), &p); err != nil {
			return "", fmt.Errorf("invalid arguments for %s: %w", method, err)
		}
	}
	res, err := a.dispatch(method, p)
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(res)
	return string(out), err
}

func (a *App) dispatch(method string, p args) (any, error) {
	switch method {
	// Server mode
	case "StartServer":
		return nil, a.server.Start()
	case "Stop":
		a.server.Stop()
		a.client.Close()
		return nil, nil
	case "SetNetworks":
		core.SetNetworks(p.Networks)
		return nil, nil
	case "GetLocalAddresses":
		return core.LocalAddresses(), nil
	case "GetSharedDir":
		return a.cfg.SharedDir(), nil
	case "ListSharedFiles":
		dir, err := core.ResolveInside(a.cfg.SharedDir(), p.Path)
		if err != nil {
			return nil, err
		}
		return orEmpty(core.ListDir(dir))
	case "GetAllowUploads":
		return a.cfg.AllowUploads(), nil
	case "SetAllowUploads":
		a.server.SetAllowUploads(p.On)
		return nil, a.cfg.SetAllowUploads(p.On)
	case "GetRequirePairing":
		return a.cfg.RequirePairing(), nil
	case "SetRequirePairing":
		a.server.SetRequirePairing(p.On)
		return nil, a.cfg.SetRequirePairing(p.On)
	case "GetPairingCode":
		return a.server.PairingCode(), nil

	// Client mode
	case "DiscoverServers":
		timeout := 2 * time.Second
		if p.TimeoutMs > 0 {
			timeout = time.Duration(p.TimeoutMs) * time.Millisecond
		}
		servers, err := core.DiscoverServers(timeout)
		if servers == nil {
			servers = []string{}
		}
		return servers, err
	case "Connect":
		return nil, a.client.Connect(p.Addr)
	case "Pair":
		return nil, a.client.Pair(p.Code)
	case "GetRemoteDir":
		return a.client.RemoteDir()
	case "ListRemoteFiles":
		return orEmpty(a.client.ListFiles(p.Path))
	case "DownloadFile":
		progress, size := a.sizedProgress("download-progress", p.Path)
		saved, err := a.client.Download(p.Path, a.cfg.SaveDir(), progress)
		a.history.Record("download", "file", p.Path, a.client.Addr(), saved, *size, err)
		return saved, err
	case "DownloadFolder":
		progress, size := a.sizedProgress("download-progress", p.Path)
		res, err := a.client.DownloadFolder(p.Path, a.cfg.SaveDir(), progress)
		local := ""
		if res != nil {
			local = res.Path
		}
		a.history.Record("download", "folder", p.Path, a.client.Addr(), local, *size, err)
		if err != nil {
			return nil, err
		}
		return map[string]any{"path": res.Path, "files": res.Files, "skipped": res.Skipped}, nil
	case "CancelDownload":
		a.client.CancelTransfer()
		return nil, nil
	case "GetSaveDir":
		return a.cfg.SaveDir(), nil
	case "SetSharedDir":
		if err := checkDir(p.Path); err != nil {
			return nil, err
		}
		return p.Path, a.cfg.SetSharedDir(p.Path)
	case "SetSaveDir":
		if err := checkDir(p.Path); err != nil {
			return nil, err
		}
		return p.Path, a.cfg.SetSaveDir(p.Path)
	case "GetAppDir":
		return a.appDir, nil
	case "ListFolders":
		return listFolders(p.Path)
	case "StageUpload":
		return nil, a.stageUpload(p.ID, p.Name, p.Data, p.First)
	case "UploadStaged":
		return a.uploadStaged(p)
	case "GetHistory":
		return a.history.Entries(), nil
	case "ClearHistory":
		return nil, a.history.Clear()
	case "UploadShared":
		return a.uploadShared(p)
	case "DiscardShared":
		return nil, a.discardShared(p.Files)
	case "DiscardStaged":
		return nil, a.discardStaged(p.ID)
	}
	return nil, fmt.Errorf("unknown method %q", method)
}

func orEmpty(files []core.FileData, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	if files == nil {
		files = []core.FileData{}
	}
	return files, nil
}

// stagedPath returns where upload id assembles the picked file name. Each upload gets its own
// folder, so two picks of files with the same name don't mix.
func (a *App) stagedPath(id, name string) (string, error) {
	if !validID(id) {
		return "", fmt.Errorf("invalid upload id %q", id)
	}
	if name == "" || name != filepath.Base(name) || !filepath.IsLocal(name) {
		return "", fmt.Errorf("invalid file name %q", name)
	}
	return filepath.Join(a.stageDir, id, name), nil
}

func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}

// discardStaged removes whatever upload id staged (after a failure or cancel).
func (a *App) discardStaged(id string) error {
	if !validID(id) {
		return fmt.Errorf("invalid upload id %q", id)
	}
	return os.RemoveAll(filepath.Join(a.stageDir, id))
}

// stageUpload appends a base64 chunk of a file picked in the WebView; first starts the file over.
func (a *App) stageUpload(id, name, chunk string, first bool) error {
	dest, err := a.stagedPath(id, name)
	if err != nil {
		return err
	}
	data, err := base64.StdEncoding.DecodeString(chunk)
	if err != nil {
		return fmt.Errorf("invalid upload chunk: %w", err)
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if first {
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return err
		}
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(dest, flags, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// uploadStaged sends a staged file into remoteDir and deletes the staged copy.
// When the file is part of a batch (p.Total > 0), progress covers the whole batch.
func (a *App) uploadStaged(p args) (string, error) {
	src, err := a.stagedPath(p.ID, p.Name)
	if err != nil {
		return "", err
	}
	defer a.discardStaged(p.ID)
	if _, err := os.Stat(src); err != nil {
		return "", errors.New("nothing staged to upload")
	}
	saved, err := a.client.Upload(src, p.Path, a.batchProgress(p.Name, p))
	size := int64(0)
	if info, serr := os.Stat(src); serr == nil {
		size = info.Size()
	}
	a.history.Record("upload", "file", path.Join(p.Path, p.Name), a.client.Addr(), "", size, err)
	return saved, err
}

// uploadShared sends a file shared to the app from another app (copied below shareDir by
// the plugin) into the remote folder p.Path. The copy is kept until DiscardShared.
func (a *App) uploadShared(p args) (string, error) {
	if !a.inShareDir(p.File) {
		return "", fmt.Errorf("invalid shared file %q", p.File)
	}
	info, err := os.Stat(p.File)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("the shared file is gone; share it again")
	}
	name := filepath.Base(p.File)
	saved, err := a.client.Upload(p.File, p.Path, a.batchProgress(name, p))
	a.history.Record("upload", "file", path.Join(p.Path, name), a.client.Addr(), "", info.Size(), err)
	return saved, err
}

func (a *App) inShareDir(file string) bool {
	rel, err := filepath.Rel(a.shareDir, filepath.Clean(file))
	return err == nil && rel != "." && filepath.IsLocal(rel) && filepath.IsAbs(file)
}

// discardShared deletes the given shared files and their folders once empty. Files still being
// copied for another share live in other folders and are left alone.
func (a *App) discardShared(files []string) error {
	for _, f := range files {
		if !a.inShareDir(f) {
			return fmt.Errorf("invalid shared file %q", f)
		}
	}
	for _, f := range files {
		os.Remove(f)
		if dir := filepath.Dir(f); filepath.Clean(dir) != filepath.Clean(a.shareDir) {
			os.Remove(dir) // only succeeds when empty
		}
	}
	return nil
}

// batchProgress reports "upload-progress" for one file, or for its batch when p.Total > 0.
func (a *App) batchProgress(name string, p args) core.ProgressHandler {
	if p.Total <= 0 {
		return a.progress("upload-progress", name)
	}
	label := p.Label
	if label == "" {
		label = name
	}
	return core.ProgressFunc(func(done, _ int64) {
		a.emit("upload-progress", map[string]any{"path": label, "done": p.Base + done, "total": p.Total})
	})
}

func checkDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("invalid folder %q", dir)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	return nil
}

// folderListing is what ListFolders returns to the in-app folder chooser.
type folderListing struct {
	Path    string   `json:"path"`
	Parent  string   `json:"parent"` // "" at the filesystem root
	Folders []string `json:"folders"`
}

// listFolders lists the visible subfolders of dir, for choosing a folder without a native picker.
func listFolders(dir string) (any, error) {
	if err := checkDir(dir); err != nil {
		return nil, err
	}
	dir = filepath.Clean(dir)
	entries, err := core.ListDir(dir)
	if err != nil {
		return nil, err
	}
	res := folderListing{Path: dir, Folders: []string{}}
	if parent := filepath.Dir(dir); parent != dir {
		res.Parent = parent
	}
	for _, e := range entries {
		if e.IsFolder {
			res.Folders = append(res.Folders, e.Name)
		}
	}
	return res, nil
}
