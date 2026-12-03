// Single entry point to the backend. Views import from here instead of the generated
// wailsjs bindings, so another runtime (e.g. a Capacitor plugin on Android) can be
// plugged in later without touching the UI.
import * as App from "../../wailsjs/go/main/App.js";
import * as runtime from "../../wailsjs/runtime/runtime.js";

const isWails = () => typeof window !== "undefined" && Boolean(window.go?.main?.App && window.runtime);

const unsupported = (name) =>
  new Error(`${name} is unavailable: Transferer's backend was not found (not running inside the desktop app)`);

// Wraps a Wails binding so it rejects with a clear error outside Wails.
const call =
  (name) =>
  (...args) =>
    isWails() ? App[name](...args) : Promise.reject(unsupported(name));

// Server mode
export const StartServer = call("StartServer");
export const Stop = call("Stop");
export const GetLocalAddresses = call("GetLocalAddresses");
export const GetSharedDir = call("GetSharedDir");
export const ListSharedFiles = call("ListSharedFiles");
export const OpenSharedDir = call("OpenSharedDir");
export const SelectSharedDir = call("SelectSharedDir");
export const GetAllowUploads = call("GetAllowUploads");
export const SetAllowUploads = call("SetAllowUploads");
export const GetRequirePairing = call("GetRequirePairing");
export const SetRequirePairing = call("SetRequirePairing");
export const GetPairingCode = call("GetPairingCode");

// Client mode
export const DiscoverServers = call("DiscoverServers");
export const Connect = call("Connect");
export const Pair = call("Pair");
export const GetRemoteDir = call("GetRemoteDir");
export const ListRemoteFiles = call("ListRemoteFiles");
export const DownloadFile = call("DownloadFile");
export const DownloadFolder = call("DownloadFolder");
export const UploadFile = call("UploadFile");
export const CancelDownload = call("CancelDownload"); // cancels uploads too
export const GetSaveDir = call("GetSaveDir");
export const OpenSaveDir = call("OpenSaveDir");
export const SelectSaveDir = call("SelectSaveDir");

// Error message the backend uses when the server wants a pairing code first.
export const PAIRING_REQUIRED = "pairing required";

// Subscribes to a backend event ("server-activity", "download-progress", "upload-progress") and returns
// an unsubscribe function. Outside Wails it warns once and returns a no-op, so a
// subscription inside useEffect doesn't take down the whole UI.
let warnedEvents = false;
export function EventsOn(event, callback) {
  if (!isWails()) {
    if (!warnedEvents) {
      warnedEvents = true;
      console.warn(unsupported(`EventsOn("${event}")`).message);
    }
    return () => {};
  }
  return runtime.EventsOn(event, callback);
}
