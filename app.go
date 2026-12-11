package main

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"transferer/core"
)

// fileData is the entry type returned to the frontend. It is a defined type, not an alias,
// so the generated bindings keep naming it main.fileData.
type fileData core.FileData

func toFileData(files []core.FileData, err error) ([]fileData, error) {
	if err != nil {
		return nil, err
	}
	out := make([]fileData, len(files))
	for i, f := range files {
		out[i] = fileData(f)
	}
	return out, nil
}

// App is bound to the frontend; its exported methods are callable from JavaScript.
// Methods that return an error reject the JS promise with the error message.
type App struct {
	ctx     context.Context
	cfg     *core.Config
	server  *core.Server
	client  *core.Client
	history *core.History
}

func NewApp() *App {
	cfg := core.LoadConfig()
	server := core.NewServer(cfg)
	server.SetAllowUploads(cfg.AllowUploads())
	server.SetRequirePairing(cfg.RequirePairing())
	go core.CleanStalePartials(cfg.SaveDir()) // abandoned partial downloads
	return &App{
		cfg:     cfg,
		server:  server,
		client:  core.NewClient(),
		history: core.LoadHistoryAt(core.DefaultHistoryPath()),
	}
}

// activityEmitter forwards server activity to the frontend.
type activityEmitter struct{ ctx context.Context }

func (e activityEmitter) OnActivity(a *core.Activity) {
	runtime.EventsEmit(e.ctx, "server-activity", *a)
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	// Emitted as "server-activity" events: {kind, client, path, size}.
	// Transfers served to others are also recorded in the history.
	a.server.SetActivityHandler(core.HistoryRecorder{History: a.history, Next: activityEmitter{ctx}})
}

func (a *App) shutdown(ctx context.Context) { a.Stop() }

// Stop shuts down the server and closes any client connection.
func (a *App) Stop() {
	a.server.Stop()
	a.client.Close()
}

// ---- Server mode ----

func (a *App) StartServer() error { return a.server.Start() }

// GetLocalAddresses returns the addresses other machines can use to reach this one.
func (a *App) GetLocalAddresses() []string { return core.LocalAddresses() }

func (a *App) GetSharedDir() string { return a.cfg.SharedDir() }

// ListSharedFiles lists a folder inside the shared folder ("" for the shared folder itself).
func (a *App) ListSharedFiles(rel string) ([]fileData, error) {
	dir, err := core.ResolveInside(a.cfg.SharedDir(), rel)
	if err != nil {
		return nil, err
	}
	return toFileData(core.ListDir(dir))
}

// OpenSharedDir opens the shared folder in the system file manager.
func (a *App) OpenSharedDir() error { return openInFileManager(a.cfg.SharedDir()) }

// SelectSharedDir opens a folder picker; it returns "" if the user cancels.
func (a *App) SelectSharedDir() (string, error) {
	dir, err := a.pickFolder("Select a folder to share", a.cfg.SharedDir())
	if err != nil || dir == "" {
		return "", err
	}
	return dir, a.cfg.SetSharedDir(dir)
}

func (a *App) GetAllowUploads() bool { return a.cfg.AllowUploads() }

// SetAllowUploads turns accepting uploads on or off; the choice is remembered.
func (a *App) SetAllowUploads(on bool) error {
	a.server.SetAllowUploads(on)
	return a.cfg.SetAllowUploads(on)
}

func (a *App) GetRequirePairing() bool { return a.cfg.RequirePairing() }

// SetRequirePairing turns the pairing code on or off; the choice is remembered.
func (a *App) SetRequirePairing(on bool) error {
	a.server.SetRequirePairing(on)
	return a.cfg.SetRequirePairing(on)
}

// GetPairingCode returns the code clients must enter, or "" when pairing is off.
// A new code is generated every time sharing starts.
func (a *App) GetPairingCode() string { return a.server.PairingCode() }

// ---- Client mode ----

func (a *App) DiscoverServers() ([]string, error) { return core.DiscoverServers(2 * time.Second) }

func (a *App) Connect(addr string) error { return a.client.Connect(addr) }

// Pair sends the server's pairing code; needed when a request fails with "pairing required".
func (a *App) Pair(code string) error { return a.client.Pair(code) }

func (a *App) GetRemoteDir() (string, error) { return a.client.RemoteDir() }

// ListRemoteFiles lists a folder on the server, relative to its shared folder.
func (a *App) ListRemoteFiles(rel string) ([]fileData, error) {
	return toFileData(a.client.ListFiles(rel))
}

// DownloadFile saves the remote file at rel into the save folder and returns its local path.
// Progress is emitted as "download-progress" events: {path, done, total}.
func (a *App) DownloadFile(rel string) (string, error) {
	progress, size := a.progress("download-progress", rel)
	saved, err := a.client.Download(rel, a.cfg.SaveDir(), progress)
	a.history.Record("download", "file", rel, a.client.Addr(), saved, *size, err)
	return saved, err
}

// progress emits event as {path, done, total} and remembers the total it last saw.
func (a *App) progress(event, label string) (core.ProgressHandler, *int64) {
	size := new(int64)
	return core.ProgressFunc(func(done, total int64) {
		*size = total
		runtime.EventsEmit(a.ctx, event, map[string]any{"path": label, "done": done, "total": total})
	}), size
}

// folderResult is what DownloadFolder returns to the frontend.
type folderResult struct {
	Path    string `json:"path"`
	Files   int    `json:"files"`
	Skipped int    `json:"skipped"`
}

// DownloadFolder saves the remote folder rel, with everything in it, into the save folder.
// Progress across all its files is emitted as "download-progress" events: {path, done, total}.
// On cancel, files already completed are kept.
func (a *App) DownloadFolder(rel string) (folderResult, error) {
	progress, size := a.progress("download-progress", rel)
	res, err := a.client.DownloadFolder(rel, a.cfg.SaveDir(), progress)
	local := ""
	if res != nil {
		local = res.Path
	}
	a.history.Record("download", "folder", rel, a.client.Addr(), local, *size, err)
	if err != nil {
		return folderResult{}, err
	}
	return folderResult{res.Path, res.Files, res.Skipped}, nil
}

// CancelDownload aborts the download or upload in progress, if any.
func (a *App) CancelDownload() { a.client.CancelTransfer() }

// UploadFiles asks for one or more local files and sends them, one after another, into the
// remote folder rel. It returns the paths the server saved them under, or nothing if the
// user cancels the picker. Progress across all files is emitted as "upload-progress"
// events: {path, done, total}.
func (a *App) UploadFiles(rel string) ([]string, error) {
	paths, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{Title: "Select files to upload"})
	if err != nil || len(paths) == 0 {
		return []string{}, err
	}
	return a.UploadPaths(rel, paths)
}

// UploadPaths sends the given local files (e.g. dropped onto the window) into the remote
// folder rel, like UploadFiles.
func (a *App) UploadPaths(rel string, paths []string) ([]string, error) {
	label := uploadLabel(paths)
	progress, size := a.progress("upload-progress", label)
	saved, err := a.client.UploadFiles(paths, rel, progress)
	kind, name := "files", label
	if len(paths) == 1 {
		kind, name = "file", path.Join(rel, label)
	}
	a.history.Record("upload", kind, name, a.client.Addr(), "", *size, err)
	if saved == nil {
		saved = []string{}
	}
	return saved, err
}

func uploadLabel(paths []string) string {
	if len(paths) == 1 {
		return filepath.Base(paths[0])
	}
	return fmt.Sprintf("%d files", len(paths))
}

// ---- History ----

// GetHistory returns the last transfers, newest first.
func (a *App) GetHistory() []core.HistoryEntry { return a.history.Entries() }

func (a *App) ClearHistory() error { return a.history.Clear() }

// OpenHistoryFolder opens the folder holding local (a downloaded file or folder), or the
// save folder when local is "" or gone.
func (a *App) OpenHistoryFolder(local string) error {
	if local != "" {
		if _, err := os.Stat(local); err == nil {
			return openInFileManager(filepath.Dir(local))
		}
	}
	return openInFileManager(a.cfg.SaveDir())
}

func (a *App) GetSaveDir() string { return a.cfg.SaveDir() }

// SelectSaveDir opens a folder picker; it returns "" if the user cancels.
func (a *App) SelectSaveDir() (string, error) {
	dir, err := a.pickFolder("Select where to save downloads", a.cfg.SaveDir())
	if err != nil || dir == "" {
		return "", err
	}
	return dir, a.cfg.SetSaveDir(dir)
}

// OpenSaveDir opens the save folder in the system file manager.
func (a *App) OpenSaveDir() error { return openInFileManager(a.cfg.SaveDir()) }

func (a *App) pickFolder(title, current string) (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{
		Title:            title,
		DefaultDirectory: current,
	})
}
