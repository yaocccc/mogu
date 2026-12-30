package io.github.yaocccc.mogu;

import android.os.Bundle;
import androidx.core.splashscreen.SplashScreen;
import com.getcapacitor.BridgeActivity;

public class MainActivity extends BridgeActivity {
    @Override
    protected void onCreate(Bundle state) {
        SplashScreen.installSplashScreen(this);
        registerPlugin(MoguWindowPlugin.class);
        registerPlugin(PairScannerPlugin.class);
        super.onCreate(state);
    }
}
