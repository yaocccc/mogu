package io.github.yaocccc.mogu;

import androidx.activity.result.ActivityResult;
import com.getcapacitor.JSObject;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.ActivityCallback;
import com.getcapacitor.annotation.CapacitorPlugin;
import com.journeyapps.barcodescanner.ScanIntentResult;
import com.journeyapps.barcodescanner.ScanOptions;

// Decode offline in our own activity. Only the pairing form interprets the result.
@CapacitorPlugin(name = "PairScanner")
public class PairScannerPlugin extends Plugin {
    @PluginMethod
    public void scan(PluginCall call) {
        ScanOptions options = new ScanOptions()
            .setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            .setPrompt(call.getString("prompt"))
            .setBeepEnabled(false)
            .setOrientationLocked(false);
        startActivityForResult(call, options.createScanIntent(getContext()), "scanned");
    }

    @ActivityCallback
    private void scanned(PluginCall call, ActivityResult result) {
        if (call == null) return;
        String text = ScanIntentResult.parseActivityResult(result.getResultCode(), result.getData()).getContents();
        JSObject response = new JSObject();
        if (text != null) response.put("text", text);
        call.resolve(response);
    }
}
