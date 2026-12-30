package io.github.yaocccc.mogu;

import android.os.Bundle;
import androidx.core.splashscreen.SplashScreen;
import com.getcapacitor.BridgeActivity;
import com.getcapacitor.ServerPath;
import java.io.File;

public class MainActivity extends BridgeActivity {
    @Override
    protected void onCreate(Bundle state) {
        SplashScreen.installSplashScreen(this);
        registerPlugin(MoguWindowPlugin.class);
        registerPlugin(PairScannerPlugin.class);
        super.onCreate(state);
    }

    @Override
    protected void load() {
        // A sideload can replace the APK without changing its version code.
        File apk = new File(getPackageCodePath());
        WebUpdateStore store = new WebUpdateStore(new File(getFilesDir(), "web-updates"),
            apk.getAbsolutePath() + ":" + apk.lastModified());
        String id = store.prepareStartup();
        if (id != null) {
            bridgeBuilder.setServerPath(new ServerPath(ServerPath.PathType.BASE_PATH, store.directory(id).getAbsolutePath()));
        }
        bridgeBuilder.addPluginInstance(new WebUpdatePlugin(store, id));
        super.load();
    }
}
