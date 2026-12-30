package io.github.yaocccc.mogu;

import com.getcapacitor.Bridge;
import com.getcapacitor.JSObject;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.CapacitorPlugin;
import java.io.File;
import java.io.IOException;

@CapacitorPlugin(name = "MoguUpdate")
public class WebUpdatePlugin extends Plugin {
    private final WebUpdateStore store;
    private String loaded;
    private boolean trial;
    private int boot;
    private boolean waiting;

    WebUpdatePlugin(WebUpdateStore store, String loaded) {
        this.store = store;
        this.loaded = loaded;
    }

    // Capacitor serializes plugin calls on its own HandlerThread. Use that
    // same queue for the watchdog and cleanup, not the UI thread.
    @Override
    public void load() {
        getBridge().execute(() -> {
            if (loaded != null) awaitMount();
            store.cleanupUnused(loaded);
        });
    }

    private void awaitMount() {
        int attempt = ++boot;
        waiting = true;
        getBridge().getWebView().postDelayed(() -> getBridge().execute(() -> {
            if (waiting && boot == attempt) useBuiltin();
        }), 15000);
    }

    @PluginMethod
    public void install(PluginCall call) {
        String id = call.getString("id");
        if (waiting || !Integer.valueOf(1).equals(call.getInt("bridge")) || !WebUpdateStore.isHex64(id) || id.equals(loaded)) {
            call.reject("Invalid or incompatible Web update");
            return;
        }
        try {
            File dir = store.installBundle(id, call.getString("sha256"), call.getString("data"));
            // No startup pointer during a trial: even a hard exit boots the APK.
            store.clearActive();
            loaded = id;
            trial = true;
            awaitMount();
            call.resolve();
            getBridge().executeOnMainThread(() -> getBridge().setServerBasePath(dir.getAbsolutePath()));
        } catch (IOException | RuntimeException e) {
            call.reject("Cannot install Web update");
        }
    }

    @PluginMethod
    public void ready(PluginCall call) {
        boolean updated = loaded != null && loaded.equals(call.getString("id"));
        if (updated && waiting) {
            try {
                if (trial) store.confirmActive(loaded);
                waiting = trial = false;
                store.cleanupUnused(loaded);
            } catch (IOException e) {
                useBuiltin();
                call.reject("Cannot save Web update");
                return;
            }
        }
        JSObject result = new JSObject();
        result.put("updated", updated);
        call.resolve(result);
    }

    @PluginMethod
    public void restore(PluginCall call) {
        if (useBuiltin()) call.resolve();
        else call.reject("Cannot restore Web app");
    }

    private boolean useBuiltin() {
        try {
            store.clearActive();
        } catch (IOException e) {
            return false;
        }
        loaded = null;
        waiting = trial = false;
        getBridge().executeOnMainThread(() -> getBridge().setServerAssetPath(Bridge.DEFAULT_WEB_ASSET_DIR));
        store.cleanupUnused(null);
        return true;
    }
}
