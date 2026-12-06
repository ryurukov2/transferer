package dev.ryurukov.transferer;

import android.content.Context;
import android.net.wifi.WifiManager;
import com.getcapacitor.JSObject;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.CapacitorPlugin;
import java.io.File;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import org.json.JSONArray;

// Forwards calls from frontend/src/lib/api.js to the Go core (mobile.App.call) and Go
// events to JavaScript listeners. All logic lives in Go; see mobile/mobile.go.
@CapacitorPlugin(name = "Transferer")
public class TransfererPlugin extends Plugin implements dev.ryurukov.mobile.Listener {
    private dev.ryurukov.mobile.App app;
    // Transfers block, so they get their own threads; everything else is quick.
    private final ExecutorService pool = Executors.newCachedThreadPool();

    @Override
    public void load() {
        Context ctx = getContext();
        File files = ctx.getExternalFilesDir(null);
        if (files == null) files = ctx.getFilesDir();
        app = dev.ryurukov.mobile.Mobile.new_(
            new File(ctx.getFilesDir(), "config.json").getPath(),
            new File(files, "Transferer").getPath(),
            ctx.getCacheDir().getPath(),
            this);
    }

    @Override
    protected void handleOnDestroy() {
        try { app.call("Stop", ""); } catch (Exception ignored) {}
        pool.shutdown();
    }

    // call({method, args}) resolves with {value: <result>}.
    @PluginMethod
    public void call(PluginCall call) {
        String method = call.getString("method", "");
        JSObject args = call.getObject("args", new JSObject());
        pool.execute(() -> {
            WifiManager.MulticastLock lock = null;
            if ("DiscoverServers".equals(method)) {
                // Android drops broadcast replies unless a multicast lock is held.
                WifiManager wifi = (WifiManager) getContext().getApplicationContext().getSystemService(Context.WIFI_SERVICE);
                lock = wifi.createMulticastLock("transferer-discovery");
                lock.acquire();
            }
            try {
                String json = app.call(method, args.toString());
                JSONArray wrapped = new JSONArray("[" + json + "]");
                JSObject ret = new JSObject();
                ret.put("value", wrapped.isNull(0) ? null : wrapped.get(0));
                call.resolve(ret);
            } catch (Exception e) {
                call.reject(e.getMessage());
            } finally {
                if (lock != null) lock.release();
            }
        });
    }

    @Override
    public void onEvent(String name, String data) {
        try {
            notifyListeners(name, new JSObject(data));
        } catch (Exception ignored) {}
    }
}
