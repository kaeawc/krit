package com.example;

import android.content.Context;
import android.webkit.WebSettings;
import androidx.webkit.Profile;
import androidx.webkit.WebSettingsCompat;
import androidx.webkit.WebViewCompat;

public class JUnguarded {
    void calls(Context context, WebSettings settings, Profile profile) {
        WebSettingsCompat.setAlgorithmicDarkeningAllowed(settings, true);
        WebViewCompat.startSafeBrowsing(context, null);
        profile.getCookieManager();
    }

    boolean start(Context context) {
        WebViewCompat.startSafeBrowsing(context, null);
        return true;
    }
}
