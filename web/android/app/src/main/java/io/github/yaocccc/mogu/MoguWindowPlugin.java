package io.github.yaocccc.mogu;

import android.graphics.Color;
import android.graphics.drawable.ColorDrawable;
import android.view.View;
import androidx.activity.EdgeToEdge;
import androidx.activity.SystemBarStyle;
import androidx.core.graphics.Insets;
import androidx.core.view.ViewCompat;
import androidx.core.view.WindowInsetsCompat;
import com.getcapacitor.Plugin;
import com.getcapacitor.PluginCall;
import com.getcapacitor.PluginMethod;
import com.getcapacitor.annotation.CapacitorPlugin;

@CapacitorPlugin(name = "MoguWindow")
public class MoguWindowPlugin extends Plugin {
    @Override
    public void load() {
        EdgeToEdge.enable(getActivity());
        View content = getActivity().findViewById(android.R.id.content);
        // Inset the container once, rather than letting Capacitor consume
        // system bars before the WebView can resize for the keyboard.
        ViewCompat.setOnApplyWindowInsetsListener(content, (view, window) -> {
            // The union takes the max per side: the IME overlaps the nav bar.
            Insets insets = window.getInsets(WindowInsetsCompat.Type.systemBars()
                | WindowInsetsCompat.Type.displayCutout() | WindowInsetsCompat.Type.ime());
            view.setPadding(insets.left, insets.top, insets.right, insets.bottom);
            return WindowInsetsCompat.CONSUMED;
        });
        ViewCompat.requestApplyInsets(content);
    }

    @PluginMethod
    public void setBars(PluginCall call) {
        String hex = call.getString("color");
        if (hex == null || !hex.matches("#[0-9a-fA-F]{6}")) {
            call.reject("Expected a #RRGGBB color");
            return;
        }
        int color = Color.parseColor(hex);
        getActivity().runOnUiThread(() -> {
            // Let the window itself show through the transparent system bars.
            getActivity().getWindow().setBackgroundDrawable(new ColorDrawable(color));
            SystemBarStyle style = Color.luminance(color) > 0.179
                ? SystemBarStyle.light(Color.TRANSPARENT, Color.TRANSPARENT)
                : SystemBarStyle.dark(Color.TRANSPARENT);
            EdgeToEdge.enable(getActivity(), style, style);
            call.resolve();
        });
    }
}
