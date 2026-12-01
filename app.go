package main

import (
	"context"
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
	ctx    context.Context
	cfg    *core.Config
	server *core.Server
	client *core.Client
}

func NewApp() *App {
	cfg := core.LoadConfig()
	return &App{
		cfg:    cfg,
		server: core.NewServer(cfg),
		client: core.NewClient(),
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
	a.server.SetActivityHandler(activityEmitter{ctx})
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

// ---- Client mode ----

func (a *App) DiscoverServers() ([]string, error) { return core.DiscoverServers(2 * time.Second) }

func (a *App) Connect(addr string) error { return a.client.Connect(addr) }

func (a *App) GetRemoteDir() (string, error) { return a.client.RemoteDir() }

// ListRemoteFiles lists a folder on the server, relative to its shared folder.
func (a *App) ListRemoteFiles(rel string) ([]fileData, error) {
	return toFileData(a.client.ListFiles(rel))
}

// DownloadFile saves the remote file at rel into the save folder and returns its local path.
// Progress is emitted as "download-progress" events: {path, done, total}.
func (a *App) DownloadFile(rel string) (string, error) {
	return a.client.Download(rel, a.cfg.SaveDir(), core.ProgressFunc(func(done, total int64) {
		runtime.EventsEmit(a.ctx, "download-progress", map[string]any{
			"path": rel, "done": done, "total": total,
		})
	}))
}

// CancelDownload aborts the download in progress, if any.
func (a *App) CancelDownload() { a.client.CancelDownload() }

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
