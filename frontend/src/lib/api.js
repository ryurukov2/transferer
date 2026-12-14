// Single entry point to the backend. Views import from here instead of the generated
// wailsjs bindings. On desktop calls go to Wails; on Android (no window.go) they go to the
// Capacitor "Transferer" plugin, which forwards them to the Go core (see mobile/mobile.go).
import { Capacitor, registerPlugin } from "@capacitor/core";
import * as App from "../../wailsjs/go/main/App.js";
import * as runtime from "../../wailsjs/runtime/runtime.js";

const isWails = () => typeof window !== "undefined" && Boolean(window.go?.main?.App && window.runtime);
const isNative = () => !isWails() && Capacitor.isNativePlatform();
const Plugin = registerPlugin("Transferer");

// Native folder dialogs and "open in file manager" exist only on desktop; Android uses
// the in-app FolderChooser instead.
export const canChooseFolders = () => !isNative();

const unsupported = (name) =>
  new Error(`${name} is unavailable: Transferer's backend was not found (not running inside the app)`);

const nativeCall = (name, args = {}) => Plugin.call({ method: name, args }).then((r) => r.value ?? null);

// Wraps a backend method: Wails on desktop, the Capacitor plugin on Android. argNames maps
// positional arguments to the JSON fields the Go side expects; android overrides the call.
const call =
  (name, argNames = [], android) =>
  (...args) => {
    if (isWails()) return App[name](...args);
    if (!isNative()) return Promise.reject(unsupported(name));
    if (android) return android(...args);
    return nativeCall(name, Object.fromEntries(argNames.map((n, i) => [n, args[i]])));
  };

// Like call, for methods only the Android backend has; rejects cleanly on desktop.
const androidOnly = (name, argNames = [], android) => {
  const native = call(name, argNames, android);
  return (...args) =>
    isWails() ? Promise.reject(new Error(`${name} is only available on Android`)) : native(...args);
};

const desktopOnly = (name) => () => Promise.reject(new Error(`${name} is not available on Android yet`));

// UploadFiles on Android: pick files in the WebView, stream each to Go in base64 chunks,
// then upload the staged copy, one file after another. Resolves [] if the picker is cancelled.
const CHUNK = 512 * 1024;
// Resolves with the picked files, or [] if the picker is closed. The input's "cancel" event
// needs WebView 113+, so as a fallback: when the window regains focus and no file arrives
// shortly after, treat it as cancelled.
function pickFiles() {
  return new Promise((resolve) => {
    const input = document.createElement("input");
    input.type = "file";
    input.multiple = true;
    let done = false;
    const finish = (files) => {
      if (done) return;
      done = true;
      window.removeEventListener("focus", onFocus);
      resolve(files);
    };
    const onFocus = () => setTimeout(() => !input.files?.length && finish([]), 1000);
    input.onchange = () => finish(Array.from(input.files ?? []));
    input.oncancel = () => finish([]);
    window.addEventListener("focus", onFocus);
    input.click();
  });
}
function toBase64(blob) {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result).split(",", 2)[1] ?? "");
    reader.onerror = () => reject(reader.error);
    reader.readAsDataURL(blob);
  });
}
// Set by CancelDownload: staging happens in JS, before Go's transfer starts.
let stagingCancelled = false;
const progressListeners = new Set(); // "upload-progress" subscribers, also told about staging
const cancelledError = () => new Error("transfer cancelled"); // same message as core.ErrCancelled
let uploadSeq = 0;

const batchLabel = (files) => (files.length === 1 ? files[0].name : `${files.length} files`);
const emitUploadProgress = (p) => progressListeners.forEach((cb) => cb(p));

// Stages one picked file in Go's cache. Progress shows the staging of this file.
async function stageFile(file, id, label) {
  stagingCancelled = false;
  try {
    for (let off = 0; off === 0 || off < file.size; off += CHUNK) {
      if (stagingCancelled) throw cancelledError();
      const data = await toBase64(file.slice(off, off + CHUNK));
      await nativeCall("StageUpload", { id, name: file.name, data, first: off === 0 });
      emitUploadProgress({ path: `${label} (preparing ${file.name})`, done: Math.min(off + CHUNK, file.size), total: file.size });
    }
    if (stagingCancelled) throw cancelledError();
  } catch (err) {
    nativeCall("DiscardStaged", { id }).catch(() => {});
    throw err;
  }
}

async function uploadFromWebView(folder) {
  const files = await pickFiles();
  if (!files.length) return [];
  const label = batchLabel(files);
  const total = files.reduce((n, f) => n + f.size, 0);
  const saved = [];
  let base = 0;
  for (const file of files) {
    const id = `${Date.now()}-${++uploadSeq}`;
    await stageFile(file, id, label);
    // removes the staged copy; Go reports progress across the whole batch
    saved.push(await nativeCall("UploadStaged", { id, name: file.name, path: folder, base, total, label }));
    base += file.size;
  }
  return saved;
}

// Server mode
export const StartServer = call("StartServer");
export const Stop = call("Stop");
export const GetLocalAddresses = call("GetLocalAddresses");
export const GetSharedDir = call("GetSharedDir");
export const ListSharedFiles = call("ListSharedFiles", ["path"]);
export const OpenSharedDir = call("OpenSharedDir", [], desktopOnly("Opening folders"));
export const SelectSharedDir = call("SelectSharedDir", [], desktopOnly("Choosing a folder"));
export const GetAllowUploads = call("GetAllowUploads");
export const SetAllowUploads = call("SetAllowUploads", ["on"]);
export const GetRequirePairing = call("GetRequirePairing");
export const SetRequirePairing = call("SetRequirePairing", ["on"]);
export const GetPairingCode = call("GetPairingCode");

// Android only: set a folder chosen in the in-app folder chooser (desktop uses Select*Dir).
export const SetSharedDir = androidOnly("SetSharedDir", ["path"]);
export const SetSaveDir = androidOnly("SetSaveDir", ["path"]);
// Android only: folders inside path ({path, parent, folders}), and the app's own folder.
export const ListFolders = androidOnly("ListFolders", ["path"]);
export const GetAppDir = androidOnly("GetAppDir");
// Android only: "All files access", needed for folders outside the app's own folder.
// On Android 11+ RequestAllFilesAccess only opens the system settings and so resolves false
// by design; check again with HasAllFilesAccess when the app resumes.
export const HasAllFilesAccess = androidOnly("HasAllFilesAccess", [], () =>
  Plugin.hasAllFilesAccess().then((r) => r.granted),
);
export const RequestAllFilesAccess = androidOnly("RequestAllFilesAccess", [], () =>
  Plugin.requestAllFilesAccess().then((r) => r.granted),
);

// Client mode
export const DiscoverServers = call("DiscoverServers");
export const Connect = call("Connect", ["addr"]);
export const Pair = call("Pair", ["code"]);
export const GetRemoteDir = call("GetRemoteDir");
export const ListRemoteFiles = call("ListRemoteFiles", ["path"]);
export const DownloadFile = call("DownloadFile", ["path"]);
export const DownloadFolder = call("DownloadFolder", ["path"]);
// Resolves with the saved remote paths ([] if the picker is cancelled).
export const UploadFiles = call("UploadFiles", [], uploadFromWebView);
// Desktop only: uploads local paths (files dropped onto the window) into folder.
export const UploadPaths = call("UploadPaths", [], desktopOnly("Dropping files"));
// Cancels uploads too, including a file still being staged on Android.
export const CancelDownload = call("CancelDownload", [], () => {
  stagingCancelled = true;
  return nativeCall("CancelDownload");
});
export const GetSaveDir = call("GetSaveDir");
export const OpenSaveDir = call("OpenSaveDir", [], desktopOnly("Opening folders"));
export const SelectSaveDir = call("SelectSaveDir", [], desktopOnly("Choosing a folder"));

// Android only: files shared to Transferer from other apps ("Share" menu), staged by the plugin.
// TakeSharedFiles resolves [{path, name, size}] and forgets them; a "shared-files" event
// announces new ones ({count, failed}). UploadSharedFiles sends them into folder one after
// another (overall progress as "upload-progress"), calls onSent(file) after each one and
// resolves the saved remote paths; DiscardSharedFiles(files) deletes those staged copies.
export const canReceiveShares = () => isNative();
export const TakeSharedFiles = androidOnly("TakeSharedFiles", [], () =>
  Plugin.takeSharedFiles().then((r) => r.files ?? []),
);
export const UploadSharedFiles = androidOnly("UploadShared", [], async (folder, files, onSent) => {
  const label = batchLabel(files);
  const total = files.reduce((n, f) => n + f.size, 0);
  const saved = [];
  let base = 0;
  for (const f of files) {
    saved.push(await nativeCall("UploadShared", { file: f.path, path: folder, base, total, label }));
    onSent?.(f);
    base += f.size;
  }
  return saved;
});
export const DiscardSharedFiles = androidOnly("DiscardShared", [], (files) =>
  nativeCall("DiscardShared", { files: files.map((f) => f.path) }),
);

// History: the last 50 transfers, newest first ({time, direction, kind, name, peer, size, result, error, local}).
export const GetHistory = call("GetHistory");
export const ClearHistory = call("ClearHistory");
// Desktop only: opens the folder holding a downloaded file (the save folder if it's gone).
export const OpenHistoryFolder = call("OpenHistoryFolder", [], desktopOnly("Opening folders"));

// Error message the backend uses when the server wants a pairing code first.
export const PAIRING_REQUIRED = "pairing required";

// Desktop only: calls onDrop(paths) when files are dropped anywhere on the window and returns
// an unsubscribe function. A no-op elsewhere.
export function OnFileDrop(onDrop) {
  if (!isWails()) return () => {};
  runtime.OnFileDrop((_x, _y, paths) => onDrop(paths ?? []), false);
  return () => runtime.OnFileDropOff();
}
export const canDropFiles = () => isWails();

// Subscribes to a backend event ("server-activity", "download-progress", "upload-progress") and returns
// an unsubscribe function. On Android it maps to the plugin's addListener. Elsewhere it warns
// once and returns a no-op, so a subscription inside useEffect doesn't take down the whole UI.
let warnedEvents = false;
export function EventsOn(event, callback) {
  if (isNative()) {
    const handle = Plugin.addListener(event, callback);
    if (event === "upload-progress") progressListeners.add(callback);
    return () => {
      progressListeners.delete(callback);
      handle.then((h) => h.remove());
    };
  }
  if (!isWails()) {
    if (!warnedEvents) {
      warnedEvents = true;
      console.warn(unsupported(`EventsOn("${event}")`).message);
    }
    return () => {};
  }
  return runtime.EventsOn(event, callback);
}
