import { useEffect, useState } from "react";
import {
  EventsOn,
  GetAllowUploads,
  GetLocalAddresses,
  GetPairingCode,
  GetRequirePairing,
  GetSharedDir,
  ListSharedFiles,
  OpenSharedDir,
  SelectSharedDir,
  SetAllowUploads,
  SetRequirePairing,
  canChooseFolders,
  SetSharedDir,
} from "../lib/api.js";
import { useFolderChooser } from "../components/FolderChooser.jsx";
import FileBrowser from "../components/FileBrowser.jsx";
import { DownloadIcon, UploadIcon, UserIcon } from "../components/icons.jsx";
import { useToast } from "../components/Toast.jsx";
import { Button, FolderField, PageHeader, Panel, Toggle } from "../components/ui.jsx";
import { errorMessage, formatBytes } from "../lib/format.js";
import { basename, useFileBrowser } from "../lib/useFileBrowser.js";

const MAX_ACTIVITY = 50;

/** Tracks connected clients and recent downloads from "server-activity" events. */
function useServerActivity() {
  const [clients, setClients] = useState({}); // ip -> open connection count
  const [events, setEvents] = useState([]);

  useEffect(
    () =>
      EventsOn("server-activity", (act) => {
        if (act.kind === "connected" || act.kind === "disconnected") {
          setClients((c) => {
            const n = (c[act.client] ?? 0) + (act.kind === "connected" ? 1 : -1);
            const { [act.client]: _, ...rest } = c;
            return n > 0 ? { ...rest, [act.client]: n } : rest;
          });
        }
        if (act.kind !== "disconnected" && act.kind !== "pairing-code") {
          setEvents((e) => [{ ...act, at: new Date() }, ...e].slice(0, MAX_ACTIVITY));
        }
      }),
    []
  );

  return { clients: Object.keys(clients), events };
}

function ActivityFeed({ clients, events }) {
  return (
    <Panel className="flex max-h-72 w-full shrink-0 flex-col md:max-h-none md:w-72">
      <div className="border-b border-slate-800 px-4 py-2.5 text-sm font-medium text-slate-300">
        Activity
        <span className="ml-2 font-normal text-slate-500">
          {clients.length} {clients.length === 1 ? "computer" : "computers"} connected
        </span>
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        {events.length === 0 ? (
          <div className="px-4 py-8 text-center text-sm text-slate-500">
            Nothing yet. Downloads and uploads from other computers will show up here.
          </div>
        ) : (
          <ul className="divide-y divide-slate-800/70">
            {events.map((e, i) => (
              <li key={i} className="flex gap-3 px-4 py-2.5 text-sm">
                {e.kind === "download" ? (
                  <DownloadIcon className="mt-0.5 h-4 w-4 shrink-0 text-sky-400" />
                ) : e.kind === "upload" ? (
                  <UploadIcon className="mt-0.5 h-4 w-4 shrink-0 text-amber-400" />
                ) : (
                  <UserIcon className="mt-0.5 h-4 w-4 shrink-0 text-emerald-400" />
                )}
                <div className="min-w-0 flex-1">
                  <div className="truncate text-slate-200" title={e.path}>
                    {e.kind === "connected" ? "Connected" : `${e.kind === "upload" ? "Received " : ""}${basename(e.path)}`}
                  </div>
                  <div className="text-xs text-slate-500">
                    <span className="font-mono">{e.client}</span>
                    {e.kind !== "connected" && ` · ${formatBytes(e.size ?? 0)}`} · {e.at.toLocaleTimeString()}
                  </div>
                </div>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Panel>
  );
}

function ServerView({ onBack }) {
  const notify = useToast();
  const [addresses, setAddresses] = useState([]);
  const [sharedDir, setSharedDir] = useState("");
  const [allowUploads, setAllowUploadsState] = useState(false);
  const [requirePairing, setRequirePairingState] = useState(false);
  const [pairingCode, setPairingCode] = useState("");
  const browser = useFileBrowser(ListSharedFiles);
  const { clients, events } = useServerActivity();

  useEffect(() => {
    GetLocalAddresses().then((a) => setAddresses(a ?? []));
    GetSharedDir().then(setSharedDir);
    GetAllowUploads().then(setAllowUploadsState);
    GetRequirePairing().then(setRequirePairingState);
    GetPairingCode().then(setPairingCode);
    browser.open("");
    // Too many wrong codes make the server switch to a new one.
    return EventsOn("server-activity", (act) => {
      if (act.kind === "pairing-code") {
        GetPairingCode().then(setPairingCode);
        notify("Too many wrong pairing codes: a new code was generated", { type: "error" });
      }
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const [chooseFolder, folderChooser] = useFolderChooser();

  const changeFolder = async () => {
    try {
      const dir = canChooseFolders()
        ? await SelectSharedDir()
        : await chooseFolder("Folder to share", sharedDir, SetSharedDir);
      if (dir) {
        setSharedDir(dir);
        browser.open("");
      }
    } catch (err) {
      notify(errorMessage(err), { type: "error" });
    }
  };

  const toggleUploads = async (on) => {
    try {
      await SetAllowUploads(on);
      setAllowUploadsState(on);
    } catch (err) {
      notify(errorMessage(err), { type: "error" });
    }
  };

  const togglePairing = async (on) => {
    try {
      await SetRequirePairing(on);
      setRequirePairingState(on);
      setPairingCode(await GetPairingCode());
    } catch (err) {
      notify(errorMessage(err), { type: "error" });
    }
  };

  const openFolder = () => OpenSharedDir().catch((err) => notify(errorMessage(err), { type: "error" }));

  return (
    <div className="flex h-full flex-col">
      <PageHeader
        title="Sharing files"
        onBack={onBack}
        subtitle={
          <span className="flex items-center gap-2">
            <span className="relative flex h-2 w-2">
              <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-emerald-400 opacity-60" />
              <span className="relative inline-flex h-2 w-2 rounded-full bg-emerald-400" />
            </span>
            Visible on the network
            {addresses.length > 0 && <span className="font-mono text-slate-500">· {addresses.join(", ")}</span>}
          </span>
        }
      />

      <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-3 md:flex-row md:gap-4 md:overflow-visible md:p-6">
        <div className="flex min-w-0 flex-1 flex-col gap-3 md:gap-4">
          <Panel className="p-4">
            <FolderField label="Shared folder" path={sharedDir} onChange={changeFolder}>
              {canChooseFolders() && (
                <Button variant="ghost" onClick={openFolder} className="shrink-0">
                  Open
                </Button>
              )}
            </FolderField>
            <div className="mt-3 border-t border-slate-800 pt-3">
              <Toggle
                label="Allow uploads"
                hint="Other computers can add files to the shared folder (existing files are never overwritten)"
                checked={allowUploads}
                onChange={toggleUploads}
              />
              <div className="mt-3 flex flex-wrap items-center gap-3 md:flex-nowrap md:gap-4">
                <div className="min-w-0 flex-1">
                  <Toggle
                    label="Require pairing code"
                    hint="Computers must enter the code shown here before they can browse (a new code each time you start sharing)"
                    checked={requirePairing}
                    onChange={togglePairing}
                  />
                </div>
                {requirePairing && pairingCode && (
                  <span className="shrink-0 rounded-lg bg-slate-800 px-3 py-1.5 font-mono text-xl tracking-[0.3em] text-white" title="Pairing code">
                    {pairingCode}
                  </span>
                )}
              </div>
            </div>
          </Panel>
          <FileBrowser rootLabel="Shared folder" browser={browser} className="min-h-[55vh] flex-1 md:min-h-0" />
        </div>
        <ActivityFeed clients={clients} events={events} />
      </div>
      {folderChooser}
    </div>
  );
}

export default ServerView;
