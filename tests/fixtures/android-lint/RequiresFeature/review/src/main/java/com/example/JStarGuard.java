package com.example;

import static androidx.webkit.WebViewFeature.*;

import android.content.Context;
import androidx.webkit.WebViewCompat;

public class JStarGuard {
    void star(Context context) {
        if (isFeatureSupported(START_SAFE_BROWSING)) {
            WebViewCompat.startSafeBrowsing(context, null);
        }
    }
}
