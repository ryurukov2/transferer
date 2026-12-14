import { useCallback, useEffect, useRef, useState } from "react";
import {
  CancelDownload,
  Connect,
  DiscoverServers,
  DownloadFile,
  DownloadFolder,
  EventsOn,
  GetRemoteDir,
  GetSaveDir,
  ListRemoteFiles,
  OpenSaveDir,
  PAIRING_REQUIRED,
  Pair,
  SelectSaveDir,
  OnFileDrop,
  UploadFiles,
  UploadPaths,
  UploadSharedFiles,
  canDropFiles,
  canChooseFolders,
  SetSaveDir,
} from "../lib/api.js";
import { useFolderChooser } from "../components/FolderChooser.jsx";
import FileBrowser from "../components/FileBrowser.jsx";
import { DownloadIcon, RefreshIcon, ServerIcon, UploadIcon, XIcon } from "../components/icons.jsx";
import { useToast } from "../components/Toast.jsx";
import { Button, EmptyState, FolderField, PageHeader, Panel, Spinner } from "../components/ui.jsx";
import { errorMessage, formatBytes } from "../lib/format.js";
import { basename, useFileBrowser } from "../lib/useFileBrowser.js";

function ServerSidebar({ servers, scanning, connected, connecting, onScan, onConnect }) {
  const [manualAddr, setManualAddr] = useState("");

  const submitManual = (e) => {
    e.preventDefault();
    const addr = manualAddr.trim();
    if (addr) onConnect(addr.includes(":") ? addr : `${addr}:8888`);
  };

  return (
    <Panel className="flex max-h-56 w-full shrink-0 flex-col md:max-h-none md:w-64">
      <div className="flex items-center justify-between border-b border-slate-800 px-4 py-2.5">
        <span className="text-sm font-medium text-slate-300">Computers</span>
        <Button variant="ghost" onClick={onScan} disabled={scanning} className="px-2 py-1.5" title="Scan again">
          <RefreshIcon className={`h-4 w-4 ${scanning ? "animate-spin" : ""}`} />
        </Button>
      </div>

      <div className="min-h-0 flex-1 overflow-auto p-2">
        {servers.length === 0 ? (
          <div className="px-2 py-6 text-center text-sm text-slate-500">
            {scanning ? "Searching the network…" : "No computers found. Start sharing on the other computer, then scan again."}
          </div>
        ) : (
          servers.map((addr) => {
            const active = addr === connected || addr === connecting;
            return (
              <button
                key={addr}
                type="button"
                onClick={() => onConnect(addr)}
                className={`flex w-full items-center gap-3 rounded-lg px-3 py-2.5 text-left text-sm transition
                  ${active ? "bg-sky-500/15 text-white" : "text-slate-300 hover:bg-slate-800"}`}
              >
                <ServerIcon className={`h-5 w-5 shrink-0 ${active ? "text-sky-300" : "text-slate-500"}`} />
                <span className="flex-1 truncate font-mono">{addr}</span>
                {addr === connecting && <Spinner className="h-3.5 w-3.5" />}
                {addr === connected && <span className="h-2 w-2 rounded-full bg-emerald-400" title="Connected" />}
              </button>
            );
          })
        )}
      </div>

      <form onSubmit={submitManual} className="border-t border-slate-800 p-3">
        <label className="text-xs font-medium uppercase tracking-wide text-slate-500" htmlFor="manual-addr">
          Connect by address
        </label>
        <div className="mt-1.5 flex gap-2">
          <input
            id="manual-addr"
            value={manualAddr}
            onChange={(e) => setManualAddr(e.target.value)}
            placeholder="192.168.1.20"
            className="min-w-0 flex-1 rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 font-mono text-sm text-slate-100 placeholder:text-slate-600 focus:border-sky-500 focus:outline-none"
          />
          <Button type="submit" className="px-3 py-1.5">
            Go
          </Button>
        </div>
      </form>
    </Panel>
  );
}

function TransferProgress({ verb, path, done, total, onCancel }) {
  const pct = total ? Math.round((done / total) * 100) : 0;
  return (
    <div>
      <div className="mb-1.5 flex items-center gap-2 text-sm text-slate-300">
        <span className="min-w-0 flex-1 truncate">
          {verb} {basename(path)}… <span className="text-slate-500">{pct}%</span>
        </span>
        <Button variant="ghost" onClick={onCancel} className="shrink-0 px-2 py-1 text-xs">
          <XIcon className="h-3.5 w-3.5" /> Cancel
        </Button>
      </div>
      <div className="flex items-center gap-3 text-xs text-slate-400">
      <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-slate-800">
        <div className="h-full rounded-full bg-sky-500 transition-[width]" style={{ width: `${pct}%` }} />
      </div>
      <span className="w-36 text-right tabular-nums">
        {formatBytes(done)} / {formatBytes(total)}
        </span>
      </div>
    </div>
  );
}

function PairingPrompt({ addr, onPair, onCancel }) {
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const submit = async (e) => {
    e.preventDefault();
    setBusy(true);
    try {
      await onPair(code.trim());
    } finally {
      setBusy(false);
      setCode("");
    }
  };
  return (
    <EmptyState icon={<ServerIcon className="h-10 w-10" />} title="Pairing code needed">
      <form onSubmit={submit} className="mt-2 flex flex-col items-center gap-3">
        <span>
          <span className="font-mono">{addr}</span> asks for the code shown on its sharing screen.
        </span>
        <input
          autoFocus
          value={code}
          onChange={(e) => setCode(e.target.value)}
          inputMode="numeric"
          maxLength={6}
          placeholder="000000"
          className="w-40 rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-center font-mono text-xl tracking-[0.3em] text-slate-100 placeholder:text-slate-700 focus:border-sky-500 focus:outline-none"
        />
        <div className="flex gap-2">
          <Button type="submit" variant="primary" disabled={busy || code.trim() === ""}>
            Pair
          </Button>
          <Button type="button" variant="ghost" onClick={onCancel}>
            Cancel
          </Button>
        </div>
      </form>
    </EmptyState>
  );
}

function ClientView({ onBack, shared = [], onSharedDone }) {
  const notify = useToast();
  const [servers, setServers] = useState([]);
  const [scanning, setScanning] = useState(false);
  const [connected, setConnected] = useState(null);
  const [connecting, setConnecting] = useState(null);
  const [remoteDir, setRemoteDir] = useState("");
  const [selected, setSelected] = useState(null); // relative path of the selected file
  const [saveDir, setSaveDir] = useState("");
  const [progress, setProgress] = useState(null);
  const [pairing, setPairing] = useState(null); // {addr, folder} while asking for a code
  const pairCodes = useRef({}); // addr -> accepted code, reused when reconnecting
  const browser = useFileBrowser(ListRemoteFiles);
  const { open: openFolder, reset: resetBrowser } = browser;

  const connect = useCallback(
    async (addr, folder = "") => {
      setConnecting(addr);
      setSelected(null);
      setPairing(null);
      try {
        await Connect(addr);
        if (pairCodes.current[addr]) await Pair(pairCodes.current[addr]).catch(() => {});
        setRemoteDir(await GetRemoteDir());
        setConnected(addr);
        await openFolder(folder);
      } catch (err) {
        setConnected(null);
        resetBrowser();
        if (errorMessage(err) === PAIRING_REQUIRED) {
          delete pairCodes.current[addr];
          setPairing({ addr, folder });
        } else {
          notify(errorMessage(err), { type: "error" });
        }
      } finally {
        setConnecting(null);
      }
    },
    [openFolder, resetBrowser, notify]
  );

  const pair = async (code) => {
    const { addr, folder } = pairing;
    try {
      await Pair(code);
    } catch (err) {
      notify(errorMessage(err), { type: "error" });
      // After too many wrong codes the server hangs up; start over with a fresh connection.
      if (errorMessage(err).startsWith("too many")) connect(addr, folder);
      return;
    }
    pairCodes.current[addr] = code;
    setPairing(null);
    try {
      setRemoteDir(await GetRemoteDir());
      setConnected(addr);
      await openFolder(folder);
    } catch (err) {
      notify(errorMessage(err), { type: "error" });
    }
  };

  const scan = useCallback(async () => {
    setScanning(true);
    try {
      const found = (await DiscoverServers()) ?? [];
      setServers(found);
      if (found.length === 1) connect(found[0]);
    } catch (err) {
      notify(`Network scan failed: ${errorMessage(err)}`, { type: "error" });
    } finally {
      setScanning(false);
    }
  }, [connect, notify]);

  useEffect(() => {
    GetSaveDir().then(setSaveDir);
    scan();
    // Progress events only update a transfer this view started.
    const update = (p) => setProgress((prev) => prev && { ...prev, ...p });
    const offDownload = EventsOn("download-progress", update);
    const offUpload = EventsOn("upload-progress", update);
    return () => {
      offDownload();
      offUpload();
    };
    // Run once on mount; scan is intentionally not re-triggered.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const download = async (path = selected) => {
    if (!path || progress) return;
    setProgress({ verb: "Downloading", path, done: 0, total: 0 });
    try {
      const saved = await DownloadFile(path);
      notify(`Saved ${saved}`);
    } catch (err) {
      transferFailed("Download", err);
    } finally {
      setProgress(null);
    }
  };

  const downloadFolder = async (path) => {
    if (progress) return;
    setProgress({ verb: "Downloading", path, done: 0, total: 0 });
    try {
      const res = await DownloadFolder(path);
      const skipped = res.skipped ? ` (${res.skipped} skipped)` : "";
      notify(`Saved ${res.files} ${res.files === 1 ? "file" : "files"} to ${res.path}${skipped}`);
    } catch (err) {
      transferFailed("Download", err);
    } finally {
      setProgress(null);
    }
  };

  // pick() resolves with the saved remote paths; [] means the picker was cancelled.
  const runUpload = async (pick, label) => {
    if (!connected || progress) return;
    const folder = browser.path;
    setProgress({ verb: "Uploading", path: label, done: 0, total: 0 });
    try {
      const saved = (await pick(folder)) ?? [];
      if (saved.length) {
        notify(saved.length === 1 ? `Uploaded as ${saved[0]}` : `Uploaded ${saved.length} files`);
        openFolder(folder);
      }
    } catch (err) {
      transferFailed("Upload", err);
    } finally {
      setProgress(null);
    }
  };

  const upload = () => runUpload(UploadFiles, "files");

  // Android: files shared to Transferer from another app. Each one is dropped from the list as
  // soon as it's sent, so retrying after a failure only sends the rest.
  const uploadShared = () => {
    const batch = shared;
    return runUpload(
      (folder) => UploadSharedFiles(folder, batch, (f) => onSharedDone?.([f])),
      batch.length === 1 ? batch[0].name : `${batch.length} files`,
    );
  };

  // Desktop: files dropped onto the window go into the open folder.
  const [dragging, setDragging] = useState(false);
  const dropRef = useRef(null);
  dropRef.current = (paths) => {
    setDragging(false);
    if (!paths.length) return;
    if (!connected) return notify("Connect to a computer before dropping files", { type: "error" });
    if (progress) return notify("Wait for the current transfer to finish", { type: "error" });
    runUpload((folder) => UploadPaths(folder, paths), paths.length === 1 ? basename(paths[0]) : `${paths.length} files`);
  };
  useEffect(() => {
    if (!canDropFiles()) return undefined;
    const off = OnFileDrop((paths) => dropRef.current(paths));
    let depth = 0; // dragenter/dragleave fire for every child element
    const hasFiles = (e) => Array.from(e.dataTransfer?.types ?? []).includes("Files");
    const enter = (e) => hasFiles(e) && ++depth === 1 && setDragging(true);
    const leave = (e) => hasFiles(e) && --depth <= 0 && ((depth = 0), setDragging(false));
    const drop = () => ((depth = 0), setDragging(false));
    window.addEventListener("dragenter", enter);
    window.addEventListener("dragleave", leave);
    window.addEventListener("drop", drop);
    return () => {
      off();
      window.removeEventListener("dragenter", enter);
      window.removeEventListener("dragleave", leave);
      window.removeEventListener("drop", drop);
    };
  }, []);

  const transferFailed = (what, err) => {
    const msg = errorMessage(err);
    const cancelled = msg === "transfer cancelled";
    notify(cancelled ? `${what} cancelled` : `${what} failed: ${msg}`, { type: cancelled ? "success" : "error" });
    // An interrupted transfer drops the connection; reconnect where we were.
    if (connected) connect(connected, browser.path);
  };

  const [chooseFolder, folderChooser] = useFolderChooser();

  const changeSaveDir = async () => {
    try {
      const dir = canChooseFolders()
        ? await SelectSaveDir()
        : await chooseFolder("Save downloads to", saveDir, SetSaveDir);
      if (dir) setSaveDir(dir);
    } catch (err) {
      notify(errorMessage(err), { type: "error" });
    }
  };

  const openSaveDir = () => OpenSaveDir().catch((err) => notify(errorMessage(err), { type: "error" }));

  const placeholder = pairing ? (
    <PairingPrompt addr={pairing.addr} onPair={pair} onCancel={() => setPairing(null)} />
  ) : !connected && (
    <EmptyState icon={<ServerIcon className="h-10 w-10" />} title={connecting ? "Connecting…" : "Not connected"}>
      {!connecting && "Pick a computer from the list on the left to see what it's sharing."}
    </EmptyState>
  );

  return (
    <div className="flex h-full flex-col">
      <PageHeader
        title="Receiving files"
        subtitle={connected ? `Connected to ${connected} · ${remoteDir}` : "Not connected"}
        onBack={onBack}
      />

      <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-3 md:flex-row md:gap-4 md:overflow-visible md:p-6">
        <ServerSidebar
          servers={servers}
          scanning={scanning}
          connected={connected}
          connecting={connecting}
          onScan={scan}
          onConnect={connect}
        />

        <div className="flex min-w-0 flex-1 flex-col gap-3 md:gap-4">
          <FileBrowser
            rootLabel={connected ? connected.split(":")[0] : "Server"}
            browser={browser}
            selected={selected}
            onSelect={setSelected}
            onOpenFile={download}
            onDownloadFolder={downloadFolder}
            placeholder={placeholder}
            className="min-h-[55vh] flex-1 md:min-h-0"
          />

          <Panel className="flex flex-col gap-3 p-4">
            <FolderField label="Save to" path={saveDir} onChange={changeSaveDir}>
              {canChooseFolders() && (
                <Button variant="ghost" onClick={openSaveDir} className="shrink-0">
                  Open
                </Button>
              )}
            </FolderField>
            {shared.length > 0 && !progress && (
              <div className="flex flex-wrap items-center gap-2 rounded-lg border border-sky-500/40 bg-sky-500/10 px-3 py-2 text-sm text-slate-200">
                <span className="min-w-0 flex-1 truncate">
                  {shared.length === 1 ? shared[0].name : `${shared.length} shared files`} ({formatBytes(shared.reduce((n, f) => n + f.size, 0))})
                  {!connected && <span className="text-slate-400"> · pick a computer to send to</span>}
                </span>
                <Button variant="primary" onClick={uploadShared} disabled={!connected} className="px-3 py-1.5">
                  <UploadIcon className="h-4 w-4" /> Send here
                </Button>
                <Button variant="ghost" onClick={() => onSharedDone?.(shared)} className="px-3 py-1.5">
                  Discard
                </Button>
              </div>
            )}
            {progress ? (
              <TransferProgress {...progress} onCancel={CancelDownload} />
            ) : (
              <div className="flex flex-wrap gap-2 md:flex-nowrap">
                <Button variant="primary" onClick={() => download()} disabled={!selected} className="min-w-0 flex-1 basis-full py-2.5 md:basis-auto">
                  <DownloadIcon className="h-4 w-4" />
                  <span className="truncate">
                    {selected ? `Download ${basename(selected)}` : "Select a file to download"}
                  </span>
                </Button>
                <Button onClick={upload} disabled={!connected} className="flex-1 shrink-0 py-2.5 md:flex-none" title="Send files to this folder">
                  <UploadIcon className="h-4 w-4" /> Upload files
                </Button>
              </div>
            )}
            <p className="hidden text-center text-xs text-slate-500 md:block">
              Click a folder to open it · double-click a file to download it · use ↓ on a folder to download all of it{canDropFiles() && " · drop files here to upload"}
            </p>
          </Panel>
        </div>
      </div>
      {folderChooser}
      {dragging && (
        <div className="pointer-events-none fixed inset-0 z-50 flex items-center justify-center bg-slate-950/80 p-6">
          <div className="flex flex-col items-center gap-3 rounded-2xl border-2 border-dashed border-sky-500 px-10 py-8 text-center">
            <UploadIcon className="h-10 w-10 text-sky-400" />
            <div className="text-lg font-semibold text-white">
              {connected ? "Drop to upload" : "Connect to a computer first"}
            </div>
            {connected && (
              <div className="text-sm text-slate-400">into {browser.path ? `/${browser.path}` : "the shared folder"} on {connected}</div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

export default ClientView;
