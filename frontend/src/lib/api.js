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

const desktopOnly = (name) => () => Promise.reject(new Error(`${name} is not available on Android yet`));

// UploadFile on Android: pick a file in the WebView, stream it to Go in base64 chunks,
// then upload the staged copy. Resolves "" if the picker is cancelled.
const CHUNK = 512 * 1024;
function pickFile() {
  return new Promise((resolve) => {
    const input = document.createElement("input");
    input.type = "file";
    input.onchange = () => resolve(input.files?.[0] ?? null);
    input.oncancel = () => resolve(null);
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
async function uploadFromWebView(folder) {
  const file = await pickFile();
  if (!file) return "";
  for (let off = 0; off === 0 || off < file.size; off += CHUNK) {
    const data = await toBase64(file.slice(off, off + CHUNK));
    await nativeCall("StageUpload", { name: file.name, data, first: off === 0 });
  }
  return nativeCall("UploadStaged", { name: file.name, path: folder });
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
export const SetSharedDir = call("SetSharedDir", ["path"]);
export const SetSaveDir = call("SetSaveDir", ["path"]);
// Android only: folders inside path ({path, parent, folders}), and the app's own folder.
export const ListFolders = call("ListFolders", ["path"]);
export const GetAppDir = call("GetAppDir");
// Android only: "All files access", needed for folders outside the app's own folder.
// RequestAllFilesAccess opens the system settings on Android 11+; check again on resume.
export const HasAllFilesAccess = () => Plugin.hasAllFilesAccess().then((r) => r.granted);
export const RequestAllFilesAccess = () => Plugin.requestAllFilesAccess().then((r) => r.granted);

// Client mode
export const DiscoverServers = call("DiscoverServers");
export const Connect = call("Connect", ["addr"]);
export const Pair = call("Pair", ["code"]);
export const GetRemoteDir = call("GetRemoteDir");
export const ListRemoteFiles = call("ListRemoteFiles", ["path"]);
export const DownloadFile = call("DownloadFile", ["path"]);
export const DownloadFolder = call("DownloadFolder", ["path"]);
export const UploadFile = call("UploadFile", [], uploadFromWebView);
export const CancelDownload = call("CancelDownload"); // cancels uploads too
export const GetSaveDir = call("GetSaveDir");
export const OpenSaveDir = call("OpenSaveDir", [], desktopOnly("Opening folders"));
export const SelectSaveDir = call("SelectSaveDir", [], desktopOnly("Choosing a folder"));

// Error message the backend uses when the server wants a pairing code first.
export const PAIRING_REQUIRED = "pairing required";

// Subscribes to a backend event ("server-activity", "download-progress", "upload-progress") and returns
// an unsubscribe function. On Android it maps to the plugin's addListener. Elsewhere it warns
// once and returns a no-op, so a subscription inside useEffect doesn't take down the whole UI.
let warnedEvents = false;
export function EventsOn(event, callback) {
  if (isNative()) {
    const handle = Plugin.addListener(event, callback);
    return () => {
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
