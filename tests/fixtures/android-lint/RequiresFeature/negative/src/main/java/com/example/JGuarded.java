package com.example;

import android.content.Context;
import android.webkit.WebSettings;
import androidx.webkit.WebSettingsCompat;
import androidx.webkit.WebViewCompat;
import androidx.webkit.WebViewFeature;

public class JGuarded {
    void guarded(Context context, WebSettings settings) {
        if (WebViewFeature.isFeatureSupported(WebViewFeature.ALGORITHMIC_DARKENING)) {
            WebSettingsCompat.setAlgorithmicDarkeningAllowed(settings, true);
        }
        boolean on = WebViewFeature.isFeatureSupported(WebViewFeature.ALGORITHMIC_DARKENING)
                ? WebSettingsCompat.isAlgorithmicDarkeningAllowed(settings) : false;
        if (!WebViewFeature.isFeatureSupported(WebViewFeature.START_SAFE_BROWSING)) {
            return;
        }
        WebViewCompat.startSafeBrowsing(context, null);
    }

    // A class of the project with the same simple method name.
    void lookalike(Context context) {
        WebViewCompat2.startSafeBrowsing(context, null);
    }

    static class WebViewCompat2 {
        static void startSafeBrowsing(Context c, Object o) {}
    }
}
