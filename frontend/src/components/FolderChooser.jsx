import { useCallback, useEffect, useRef, useState } from "react";
import { GetAppDir, HasAllFilesAccess, ListFolders, RequestAllFilesAccess } from "../lib/api.js";
import { errorMessage } from "../lib/format.js";
import { BackIcon, FolderIcon, XIcon } from "./icons.jsx";
import { Button, Panel, Spinner } from "./ui.jsx";

const STORAGE = "/storage/emulated/0";
const shortcuts = [
  ["Phone", STORAGE],
  ["Download", `${STORAGE}/Download`],
  ["DCIM", `${STORAGE}/DCIM`],
  ["Documents", `${STORAGE}/Documents`],
];

/**
 * In-app folder chooser for Android, where there is no native folder dialog that returns a
 * plain path. Lists folders through the Go core; folders outside the app's own folder need
 * "All files access", so it asks for that first.
 */
function FolderChooser({ title, initial, onChoose, onClose }) {
  const [access, setAccess] = useState(null); // null while checking
  const [appDir, setAppDir] = useState("");
  const [listing, setListing] = useState(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);

  const open = useCallback(async (path) => {
    setError("");
    try {
      setListing(await ListFolders(path));
    } catch (err) {
      setError(errorMessage(err));
    }
  }, []);

  // Check access now and whenever the app comes back from the settings screen.
  useEffect(() => {
    const check = () => HasAllFilesAccess().then(setAccess, () => setAccess(false));
    check();
    GetAppDir().then(setAppDir, () => {});
    const onVisible = () => document.visibilityState === "visible" && check();
    document.addEventListener("visibilitychange", onVisible);
    return () => document.removeEventListener("visibilitychange", onVisible);
  }, []);

  useEffect(() => {
    if (access && !listing) open(initial || STORAGE);
  }, [access, listing, initial, open]);

  const choose = async () => {
    setBusy(true);
    try {
      await onChoose(listing.path);
    } catch (err) {
      setError(errorMessage(err));
      setBusy(false);
    }
  };

  const links = [...(access ? shortcuts : []), ...(appDir ? [["App folder", appDir]] : [])];
  const name = listing?.path.split("/").pop() || "/";

  return (
    <div className="fixed inset-0 z-40 flex items-end justify-center bg-black/60 p-3 sm:items-center">
      <Panel className="flex max-h-full w-full max-w-md flex-col bg-slate-900">
        <div className="flex items-center gap-2 border-b border-slate-800 px-4 py-3">
          <h2 className="min-w-0 flex-1 font-semibold text-white">{title}</h2>
          <Button variant="ghost" onClick={onClose} className="px-2" title="Close">
            <XIcon className="h-5 w-5" />
          </Button>
        </div>

        {access === null && (
          <div className="flex justify-center p-8">
            <Spinner className="h-6 w-6" />
          </div>
        )}

        {access === false && (
          <div className="flex flex-col gap-3 p-4 text-sm text-slate-300">
            <p>
              To use folders anywhere on the phone, Transferer needs <b>All files access</b>. Android opens its
              settings: turn it on for Transferer, then come back.
            </p>
            <p className="text-slate-500">Without it, only the app's own folder can be used.</p>
            <div className="flex flex-wrap gap-2">
              <Button variant="primary" onClick={() => RequestAllFilesAccess().then(setAccess, (e) => setError(errorMessage(e)))}>
                Grant access
              </Button>
              {appDir && (
                <Button onClick={() => onChoose(appDir)}>Use the app folder</Button>
              )}
            </div>
          </div>
        )}

        {access && (
          <>
            <div className="flex gap-2 overflow-x-auto border-b border-slate-800 px-3 py-2">
              {links.map(([label, path]) => (
                <Button key={path} onClick={() => open(path)} className="shrink-0 px-3 py-1.5 text-xs">
                  {label}
                </Button>
              ))}
            </div>
            <div className="truncate px-4 pt-2 font-mono text-xs text-slate-400" title={listing?.path}>
              {listing?.path ?? "…"}
            </div>
            <ul className="min-h-[30vh] flex-1 divide-y divide-slate-800/70 overflow-y-auto">
              {listing?.parent && (
                <li>
                  <button type="button" onClick={() => open(listing.parent)} className="flex w-full items-center gap-3 px-4 py-3.5 text-left text-sm text-slate-300 hover:bg-slate-800">
                    <BackIcon className="h-5 w-5 shrink-0 text-slate-500" /> ..
                  </button>
                </li>
              )}
              {listing?.folders.map((f) => (
                <li key={f}>
                  <button type="button" onClick={() => open(`${listing.path === "/" ? "" : listing.path}/${f}`)} className="flex w-full items-center gap-3 px-4 py-3.5 text-left text-sm text-slate-200 hover:bg-slate-800">
                    <FolderIcon className="h-5 w-5 shrink-0 text-amber-400" />
                    <span className="truncate">{f}</span>
                  </button>
                </li>
              ))}
              {listing && listing.folders.length === 0 && (
                <li className="px-4 py-6 text-center text-sm text-slate-500">No folders here</li>
              )}
            </ul>
            <div className="border-t border-slate-800 p-3">
              <Button variant="primary" onClick={choose} disabled={!listing || busy} className="w-full">
                <span className="truncate">Use “{name}”</span>
              </Button>
            </div>
          </>
        )}

        {error && <p className="px-4 pb-3 text-sm text-rose-400">{error}</p>}
      </Panel>
    </div>
  );
}

/**
 * Returns [choose, element]: choose(title, current, save) shows the chooser and resolves with
 * what save(path) returns, or "" if the user closes it. Render element somewhere in the view.
 */
export function useFolderChooser() {
  const [state, setState] = useState(null);
  const resolver = useRef(null);
  const choose = useCallback(
    (title, initial, save) =>
      new Promise((resolve) => {
        resolver.current = resolve;
        setState({ title, initial, save });
      }),
    [],
  );
  const finish = (value) => {
    setState(null);
    resolver.current?.(value);
  };
  const element = state && (
    <FolderChooser
      title={state.title}
      initial={state.initial}
      onClose={() => finish("")}
      onChoose={async (path) => finish(await state.save(path))}
    />
  );
  return [choose, element];
}
