package dev.ryurukov.transferer;

import android.Manifest;
import android.content.Context;
import android.content.Intent;
import android.database.Cursor;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.Uri;
import android.net.wifi.WifiManager;
import android.os.Build;
import android.os.Environment;
import android.provider.OpenableColumns;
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
import java.io.FileOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.Inet4Address;
import java.util.ArrayList;
import java.util.List;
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
        stageShared(getActivity().getIntent());
    }

    @Override
    protected void handleOnNewIntent(Intent intent) {
        super.handleOnNewIntent(intent);
        stageShared(intent);
    }

    // ---- Share to Transferer ----
    // Files shared from other apps are copied to cacheDir/shared/<n>/<name> (Go uploads them
    // with UploadShared and deletes them with DiscardShared), then JS is told "shared-files".
    private final JSONArray shared = new JSONArray(); // staged files not yet taken by JS
    private int shareSeq = 0;

    private void stageShared(Intent intent) {
        if (intent == null) return;
        List<Uri> uris = new ArrayList<>();
        try {
            if (Intent.ACTION_SEND.equals(intent.getAction())) {
                Uri u = intent.getParcelableExtra(Intent.EXTRA_STREAM);
                if (u != null) uris.add(u);
            } else if (Intent.ACTION_SEND_MULTIPLE.equals(intent.getAction())) {
                ArrayList<Uri> list = intent.getParcelableArrayListExtra(Intent.EXTRA_STREAM);
                if (list != null) uris.addAll(list);
            }
        } catch (Exception ignored) {}
        if (uris.isEmpty()) return;
        intent.setAction(null); // don't stage the same share again (e.g. after a config change)
        File dir = new File(getContext().getCacheDir(), "shared/" + System.currentTimeMillis() + "-" + (++shareSeq));
        pool.execute(() -> {
            dir.mkdirs();
            JSONArray staged = new JSONArray();
            int failed = 0;
            for (Uri uri : uris) {
                File out = null;
                try {
                    out = uniqueFile(dir, displayName(uri));
                    try (InputStream in = getContext().getContentResolver().openInputStream(uri);
                         OutputStream os = new FileOutputStream(out)) {
                        byte[] buf = new byte[64 * 1024];
                        for (int n; (n = in.read(buf)) > 0; ) os.write(buf, 0, n);
                    }
                    JSObject f = new JSObject();
                    f.put("path", out.getPath());
                    f.put("name", out.getName());
                    f.put("size", out.length());
                    staged.put(f);
                } catch (Exception e) {
                    failed++;
                    if (out != null) out.delete(); // no half-copied file left behind
                }
            }
            if (staged.length() == 0) dir.delete();
            JSObject ev = new JSObject();
            synchronized (shared) {
                for (int i = 0; i < staged.length(); i++) shared.put(staged.opt(i));
                ev.put("count", shared.length());
            }
            ev.put("failed", failed);
            notifyListeners("shared-files", ev, true);
        });
    }

    private String displayName(Uri uri) {
        String name = null;
        try (Cursor c = getContext().getContentResolver().query(uri, new String[] { OpenableColumns.DISPLAY_NAME }, null, null, null)) {
            if (c != null && c.moveToFirst()) name = c.getString(0);
        } catch (Exception ignored) {}
        if (name == null) name = uri.getLastPathSegment();
        if (name != null) name = name.replaceAll("[/\\\\\\x00]", "_").replaceFirst("^\\.+", "");
        if (name == null || name.isEmpty()) return "shared-file";
        return truncateName(name, 200); // room for the "<n>-" prefix of uniqueFile within 255 bytes
    }

    // Shortens name to at most max UTF-8 bytes, keeping a short extension.
    private static String truncateName(String name, int max) {
        java.nio.charset.Charset utf8 = java.nio.charset.StandardCharsets.UTF_8;
        if (name.getBytes(utf8).length <= max) return name;
        int dot = name.lastIndexOf('.');
        String ext = dot > 0 && name.length() - dot <= 16 ? name.substring(dot) : "";
        String base = name.substring(0, name.length() - ext.length());
        while (!base.isEmpty() && (base + ext).getBytes(utf8).length > max) {
            int cut = base.length() - 1;
            if (cut > 0 && Character.isLowSurrogate(base.charAt(cut))) cut--;
            base = base.substring(0, cut);
        }
        return base + ext;
    }

    private static File uniqueFile(File dir, String name) {
        File f = new File(dir, name);
        for (int i = 1; f.exists(); i++) f = new File(dir, i + "-" + name);
        return f;
    }

    // takeSharedFiles() resolves {files: [{path, name, size}]} and forgets them.
    @PluginMethod
    public void takeSharedFiles(PluginCall call) {
        JSONArray files = new JSONArray();
        synchronized (shared) {
            while (shared.length() > 0) files.put(shared.remove(0));
        }
        JSObject ret = new JSObject();
        ret.put("files", files);
        call.resolve(ret);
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
