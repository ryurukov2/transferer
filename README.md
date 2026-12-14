# Transferer

A desktop app for sending files between computers on the same network, with no accounts, cloud or cables. One computer shares a folder; the others find it automatically and browse and download from it.

Built with **Go** and **[Wails](https://wails.io)** (a Go backend with a React + Tailwind frontend in a native window).

## Features

- **Automatic discovery**: clients broadcast on the local network and list every Transferer that's sharing, so there's no IP address to type (you can still enter one by hand).
- **Browse before you download**: navigate the shared folder's subfolders, see sizes, download single files or whole folders.
- **Uploads (opt-in)**: the sharing computer can tick **Allow uploads** (off by default, remembered) so others can send files into the shared folder.
- **Pairing code (opt-in)**: the sharing computer can tick **Require pairing code** (off by default, remembered); it then shows a 6-digit code, new each time sharing starts, that other computers must enter before they can browse.
- **Progress and cancel** for downloads and uploads; a cancelled or broken file download continues where it stopped next time; files never overwrite each other (`report.pdf` becomes `report (1).pdf`).
- **Transfer history**: the last 50 transfers (downloads, uploads, and files others fetched from or sent to you while sharing; files one computer fetches within 10 s of each other, such as a folder download, are merged into one entry) with time, peer, size and result (done, cancelled, failed); on desktop **Open folder** jumps to a download. Kept in `history.json` next to the settings (`~/.config/transferer/` on Linux, the app's private storage on Android); **Clear history** empties it.
- **Your folders**: choose which folder to share and where received files go; both are remembered between launches.
- **Safe paths**: every requested path is resolved inside the shared folder, so a client can't read anything outside it.

## Install

Download the Linux or Windows build from the [releases page](https://github.com/ryurukov2/transferer/releases/latest) (macOS: build from source). On Linux, make it executable first: `chmod +x transferer-linux-amd64`.

Both computers need to be on the same network, and the firewall must allow **UDP 9999** (discovery) and **TCP 8888** (transfers) on the sharing computer.

## Usage

1. On the computer with the files: **Share files**, pick the folder and start sharing.
2. On the other computer: **Receive files**. Servers on the network show up within a couple of seconds; pick one.
3. Browse and download. Received files go to the save folder (changeable in the app).
4. To send files the other way, open the target folder and click **Upload files** (pick one or several) or, on desktop, drop files onto the window (the sharing computer must have **Allow uploads** on). Several files are sent one after another with one progress bar and one Cancel.

## Build from source

Requires Go 1.26+, Node.js and the [Wails CLI](https://wails.io/docs/gettingstarted/installation) (`go install github.com/wailsapp/wails/v2/cmd/wails@latest`). On Linux also the WebKitGTK 4.1 and GTK 3 development packages (`wails doctor` lists what's missing).

```bash
git clone https://github.com/ryurukov2/transferer
cd transferer
wails dev        # run with hot reload
wails build      # binary in build/bin/
go test ./...    # protocol and path tests
```

## Android (preview)

The same React UI runs on Android through [Capacitor](https://capacitorjs.com), with the Go core
compiled by [gomobile](https://pkg.go.dev/golang.org/x/mobile/cmd/gomobile). A small plugin
(`frontend/android/.../TransfererPlugin.java`) forwards calls to the Go wrapper in `mobile/`.

Build a debug APK (needs Go, Node, the Android SDK + NDK, JDK 21 and
`go install golang.org/x/mobile/cmd/gomobile@latest && gomobile init`):

```sh
./scripts/build-android.sh
# -> frontend/android/app/build/outputs/apk/debug/app-debug.apk
```

What works: sharing (with uploads and pairing), discovering computers, browsing, downloading
files and folders, uploading files picked on the phone, and **Share → Transferer** from other apps: the shared files are copied into the app's cache, Transferer opens **Receive files**, and **Send here** uploads them into the folder open on the chosen computer (or **Discard** them). Each file is removed from the list once sent, so after a failure **Send here** only sends the rest; files that couldn't be read are reported.

Limits for now:
- The app must stay open while sharing or transferring (no background service yet).
- By default files are shared from and saved to the app's own folder,
  `Android/data/dev.ryurukov.transferer/files/Transferer`, which needs no permission.

Choosing another folder ("Change" on either screen) opens an in-app folder browser. Folders outside
the app's own one need **All files access** (`MANAGE_EXTERNAL_STORAGE`; on Android 10 and older the
storage permission): the app asks for it and opens the system setting. It is used so the Go core can
read and write ordinary file paths in any folder you pick. Play Store apps rarely get this permission,
but the APK is sideloaded, so it's fine here; you can revoke it in Settings at any time.

## How it works

```
 client                                   server (sharing a folder)
   │  UDP broadcast "DISCOVER_FILE_SERVER"  ──▶  :9999
   │  ◀── "FILE_SERVER_RESPONSE::8888"
   │
   │  TCP :8888, one request per line
   │  GETDIR            ──▶  DIR:<shared folder>
   │  GETFILES:<path>   ──▶  FILES:<json list>
   │  REQUEST:<path>    ──▶  SIZE:<bytes> + raw file bytes
   │  FETCH:<path>      ──▶  SIZE:<bytes>:<mtime> + raw file bytes   (REQUEST plus the modification time)
   │  RESUME:<offset>:<size>:<mtime>:<path> ──▶  SIZE:<size>:<mtime> + bytes from <offset> to the end
   │                                     (or ERROR:file changed if size or mtime differ)
   │  UPLOAD:<size>:<path> ──▶  READY, then <size> raw bytes ──▶ OK:<saved path>
   │  PAIR:<code>       ──▶  OK   (first, when the server requires a pairing code)
```

Any request can be answered with `ERROR:<message>`. **Resuming downloads**: new clients download a single file with `FETCH:<path>`, answered like `REQUEST` but with `SIZE:<size>:<mtime>` (`<mtime>` = modification time in Unix nanoseconds; `REQUEST` keeps the bare `SIZE:<size>` because v0.1.0 clients parse only a number there). A server that answers `ERROR:unknown request` gets a plain `REQUEST`. The file is written to a hidden `.transferer-<id>.part` in the save folder (`<id>` = first 32 hex digits of the SHA-256 of the remote path, so long names don't overflow) next to a `.transferer-<id>.part.json` sidecar holding `{"peer", "path", "size", "mtime"}`. If the download is cancelled or the connection drops, both are kept; downloading the same remote path from the same address again (and only if an mtime is known) sends `RESUME:<offset>:<size>:<mtime>:<path>` (offset = the partial file's length; the three numbers are plain decimal, so the path after the fourth colon may contain colons). The server answers `SIZE:<size>:<mtime>` followed by the remaining `<size> - <offset>` bytes only if the file still has exactly that size and mtime, otherwise `ERROR:file changed`, after which the client downloads it in full; old servers answer `ERROR:unknown request` and get a full `REQUEST`. A partial file that isn't a regular file (e.g. a symlink) is never appended to. On completion the partial file is renamed to its final name (never overwriting, `report (1).pdf` etc.) and the sidecar removed; partial downloads untouched for 7 days are deleted when the app starts. Paths are relative to the shared folder; anything leading outside it (`..`, absolute paths, symlinks pointing elsewhere) is refused, and request lines are capped at 64 KiB. The server hangs up on clients that stay silent for 10 minutes between requests or 60 seconds in the middle of an upload, and **Stop sharing** closes every open connection (unfinished uploads are discarded). Uploads are written to a hidden temp file and renamed into place only when complete (a dropped connection leaves nothing behind), never overwrite an existing file, and are limited to 256 GiB. Folder downloads are done by the client alone (it walks the folder with `GETFILES` and fetches each file with `REQUEST`, so they also work with older servers): the tree is recreated under a new local folder (`photos (1)` if `photos` exists), folders nested deeper than 64 levels or holding more than 100,000 entries in total are refused before anything is written, files the server refuses (such as symlinked folders) are skipped and counted, and on cancel the files already completed are kept while the partial one is removed. With a pairing code required, every request before a successful `PAIR` is answered with `ERROR:pairing required`; codes are compared in constant time, a connection is dropped after 5 wrong codes, each wrong code is answered a little slower (up to 2 s), and after 20 wrong codes in total the server switches to a new code (shown on its screen). Changing the code also cancels earlier pairings, and codes are never written to the request log. Discovery doesn't advertise pairing, because the reply format must stay exactly `FILE_SERVER_RESPONSE::8888` for older clients; clients learn it on connect. A server from before uploads existed answers `ERROR:unknown request`, which the client reports as "update Transferer on the server".

Security note: symlinks inside the shared folder that point outside it are no longer served.

The protocol is plain text over a single TCP connection, small enough to implement from another language (an Android client is planned).

| File | What it does |
| --- | --- |
| `core/` | Wails-free Go core, reusable by other front ends (e.g. a future mobile app) |
| `core/server.go` | UDP discovery replies, TCP request handling, streaming files |
| `core/client.go` | requests and downloads with progress and cancel |
| `core/upload.go` | uploads: client sending and server receiving (temp file, no overwrite) |
| `core/resume.go` | resumable single-file downloads (partial file + sidecar, RESUME) |
| `core/history.go` | transfer history (last 50, JSON file) |
| `core/folder.go` | recursive folder downloads |
| `core/pairing.go` | optional pairing code: generation, checking, client `PAIR` |
| `core/discovery.go` | discovery broadcast per network interface, local addresses |
| `core/common.go` | shared constants, directory listing, path checks, unique file names |
| `core/config.go` | remembered folders (JSON in the user config dir) |
| `app.go` | thin Wails wrapper exposing the core to the frontend |
| `frontend/` | React UI: home, sharing view, file browser |
| `frontend/src/lib/api.js` | the only place the UI talks to the backend (wraps the Wails bindings) |

## Limitations

- Local network only, and traffic isn't encrypted: use it on networks you trust. The pairing code keeps out casual visitors but isn't a substitute for encryption.
- Transfers run one at a time. Folders can be downloaded but not uploaded yet.
