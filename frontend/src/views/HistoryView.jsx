import { useCallback, useEffect, useState } from "react";
import { ClearHistory, GetHistory, OpenHistoryFolder, canChooseFolders } from "../lib/api.js";
import { DownloadIcon, ShareIcon, UploadIcon } from "../components/icons.jsx";
import { useToast } from "../components/Toast.jsx";
import { Button, EmptyState, PageHeader, Panel, Spinner } from "../components/ui.jsx";
import { errorMessage, formatBytes } from "../lib/format.js";

const directions = {
  download: { label: "Downloaded from", icon: DownloadIcon, accent: "text-emerald-300" },
  upload: { label: "Uploaded to", icon: UploadIcon, accent: "text-sky-300" },
  sent: { label: "Sent to", icon: ShareIcon, accent: "text-sky-300" },
  received: { label: "Received from", icon: DownloadIcon, accent: "text-emerald-300" },
};

const results = {
  done: "text-emerald-300",
  cancelled: "text-amber-300",
  failed: "text-rose-300",
};

function HistoryRow({ entry, onOpen }) {
  const dir = directions[entry.direction] ?? directions.download;
  const Icon = dir.icon;
  const peer = (entry.peer ?? "").replace(/:8888$/, "");
  return (
    <li className="flex items-center gap-3 px-4 py-3">
      <Icon className={`h-5 w-5 shrink-0 ${dir.accent}`} />
      <div className="min-w-0 flex-1">
        <div className="truncate text-sm text-slate-100" title={entry.name}>
          {entry.name}
          {entry.kind === "folder" && <span className="text-slate-500"> (folder)</span>}
        </div>
        <div className="truncate text-xs text-slate-500" title={entry.error || undefined}>
          {dir.label} {peer || "?"} · {new Date(entry.time).toLocaleString()} · {formatBytes(entry.size)}
          {entry.error ? ` · ${entry.error}` : ""}
        </div>
      </div>
      <span className={`shrink-0 text-xs font-medium ${results[entry.result] ?? "text-slate-400"}`}>{entry.result}</span>
      {onOpen && entry.local && (
        <Button variant="ghost" onClick={() => onOpen(entry.local)} className="shrink-0 px-2 py-1 text-xs">
          Open folder
        </Button>
      )}
    </li>
  );
}

function HistoryView({ onBack }) {
  const notify = useToast();
  const [entries, setEntries] = useState(null);

  const load = useCallback(
    () =>
      GetHistory()
        .then((e) => setEntries(e ?? []))
        .catch((err) => {
          setEntries([]);
          notify(errorMessage(err), { type: "error" });
        }),
    [notify],
  );
  useEffect(() => {
    load();
  }, [load]);

  const clear = async () => {
    try {
      await ClearHistory();
      setEntries([]);
    } catch (err) {
      notify(errorMessage(err), { type: "error" });
    }
  };

  const open = canChooseFolders()
    ? (local) => OpenHistoryFolder(local).catch((err) => notify(errorMessage(err), { type: "error" }))
    : null;

  return (
    <div className="flex h-full flex-col">
      <PageHeader
        title="History"
        subtitle="The last 50 transfers"
        onBack={onBack}
        actions={
          <Button variant="ghost" onClick={clear} disabled={!entries?.length}>
            Clear history
          </Button>
        }
      />
      <div className="min-h-0 flex-1 overflow-y-auto p-3 md:p-6">
        <Panel>
          {entries === null ? (
            <div className="flex justify-center p-8">
              <Spinner className="h-6 w-6" />
            </div>
          ) : entries.length === 0 ? (
            <EmptyState title="No transfers yet">Downloads and uploads show up here.</EmptyState>
          ) : (
            <ul className="divide-y divide-slate-800">
              {entries.map((e, i) => (
                <HistoryRow key={`${e.time}-${i}`} entry={e} onOpen={open} />
              ))}
            </ul>
          )}
        </Panel>
      </div>
    </div>
  );
}

export default HistoryView;
