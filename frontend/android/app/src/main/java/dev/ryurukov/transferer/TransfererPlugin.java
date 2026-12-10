package dev.ryurukov.transferer;

import android.Manifest;
import android.content.Context;
import android.content.Intent;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.Uri;
import android.net.wifi.WifiManager;
import android.os.Build;
import android.os.Environment;
import android.provider.Settings;
import com.getcapacitor.JSObject;
import com.getcapacitor.PermissionState;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.CapacitorPlugin;
import com.getcapacitor.annotation.Permission;
import com.getcapacitor.annotation.PermissionCallback;
import java.io.File;
import java.net.Inet4Address;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import org.json.JSONArray;

// Forwards calls from frontend/src/lib/api.js to the Go core (mobile.App.call) and Go
// events to JavaScript listeners. All logic lives in Go; see mobile/mobile.go.
@CapacitorPlugin(
    name = "Transferer",
    permissions = @Permission(
        alias = "storage",
        strings = { Manifest.permission.READ_EXTERNAL_STORAGE, Manifest.permission.WRITE_EXTERNAL_STORAGE }))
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
                if ("DiscoverServers".equals(method) || "GetLocalAddresses".equals(method) || "Start".equals(method)) {
                    app.call("SetNetworks", networks());
                }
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

    // Android 11+ won't let Go list network interfaces, so pass the active network's IPv4
    // addresses in as {"networks": ["192.168.1.5/24"]}. Empty means Go falls back to
    // the 255.255.255.255 broadcast.
    private String networks() {
        JSONArray list = new JSONArray();
        try {
            ConnectivityManager cm = (ConnectivityManager) getContext().getSystemService(Context.CONNECTIVITY_SERVICE);
            Network net = cm.getActiveNetwork();
            LinkProperties props = net == null ? null : cm.getLinkProperties(net);
            if (props != null) {
                for (LinkAddress la : props.getLinkAddresses()) {
                    if (la.getAddress() instanceof Inet4Address) {
                        list.put(la.getAddress().getHostAddress() + "/" + la.getPrefixLength());
                    }
                }
            }
        } catch (Exception ignored) {}
        JSObject o = new JSObject();
        o.put("networks", list);
        return o.toString();
    }

    // "All files access" lets the user share or save to any folder with plain paths.
    // Android 11+ grants it in Settings; older versions use the storage runtime permission.
    private boolean allFilesAccess() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) return Environment.isExternalStorageManager();
        return getPermissionState("storage") == PermissionState.GRANTED;
    }

    private void resolveAccess(PluginCall call) {
        JSObject ret = new JSObject();
        ret.put("granted", allFilesAccess());
        call.resolve(ret);
    }

    @PluginMethod
    public void hasAllFilesAccess(PluginCall call) {
        resolveAccess(call);
    }

    // Opens the settings screen on Android 11+ (the UI re-checks when the app resumes).
    @PluginMethod
    public void requestAllFilesAccess(PluginCall call) {
        if (allFilesAccess()) {
            resolveAccess(call);
        } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
            try {
                getActivity().startActivity(new Intent(Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION,
                    Uri.parse("package:" + getContext().getPackageName())));
            } catch (Exception e) {
                try {
                    getActivity().startActivity(new Intent(Settings.ACTION_MANAGE_ALL_FILES_ACCESS_PERMISSION));
                } catch (Exception e2) {
                    call.reject("Couldn't open the All files access settings");
                    return;
                }
            }
            resolveAccess(call);
        } else {
            requestPermissionForAlias("storage", call, "storageResult");
        }
    }

    @PermissionCallback
    private void storageResult(PluginCall call) {
        resolveAccess(call);
    }

    @Override
    public void onEvent(String name, String data) {
        try {
            notifyListeners(name, new JSObject(data));
        } catch (Exception ignored) {}
    }
}
