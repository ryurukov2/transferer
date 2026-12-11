import { useEffect, useState } from "react";
import { DiscardSharedFiles, EventsOn, StartServer, Stop, TakeSharedFiles, canReceiveShares } from "./lib/api.js";
import { Button } from "./components/ui.jsx";
import { ToastProvider, useToast } from "./components/Toast.jsx";
import { errorMessage } from "./lib/format.js";
import ClientView from "./views/ClientView.jsx";
import HistoryView from "./views/HistoryView.jsx";
import Home from "./views/Home.jsx";
import ServerView from "./views/ServerView.jsx";

function Screens() {
  const notify = useToast();
  const [mode, setMode] = useState(null); // null | "server" | "client" | "history"
  const [starting, setStarting] = useState(false);
  const [shared, setShared] = useState([]); // Android: files shared to Transferer, waiting to be sent

  useEffect(() => {
    if (!canReceiveShares()) return undefined;
    const take = () =>
      TakeSharedFiles()
        .then((files) => {
          if (!files.length) return;
          setShared((prev) => [...prev, ...files]);
          setMode((m) => m ?? "client"); // open "Receive files" to pick a computer
        })
        .catch(() => {});
    take();
    return EventsOn("shared-files", take);
  }, []);

  const discardShared = () => {
    setShared([]);
    DiscardSharedFiles().catch(() => {});
  };

  const share = async () => {
    setStarting(true);
    try {
      await StartServer();
      setMode("server");
    } catch (err) {
      notify(`Couldn't start sharing: ${errorMessage(err)}`, { type: "error", duration: 6000 });
    } finally {
      setStarting(false);
    }
  };

  const goHome = async () => {
    await Stop();
    setMode(null);
  };

  if (mode === "server") return <ServerView onBack={goHome} />;
  if (mode === "client")
    return <ClientView onBack={goHome} shared={shared} onSharedDone={discardShared} />;
  if (mode === "history") return <HistoryView onBack={() => setMode(null)} />;
  return (
    <Home onShare={share} onReceive={() => setMode("client")} onHistory={() => setMode("history")} starting={starting}>
      {shared.length > 0 && (
        <div className="mt-6 flex flex-wrap items-center justify-center gap-2 text-sm text-slate-300">
          {shared.length} shared {shared.length === 1 ? "file" : "files"} waiting to be sent.
          <Button variant="primary" onClick={() => setMode("client")} className="px-3 py-1.5">
            Send to a computer
          </Button>
          <Button variant="ghost" onClick={discardShared} className="px-3 py-1.5">
            Discard
          </Button>
        </div>
      )}
    </Home>
  );
}

function App() {
  return (
    <ToastProvider>
      <Screens />
    </ToastProvider>
  );
}

export default App;
