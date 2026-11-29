package com.example;

import android.content.Context;
import android.view.View;
import androidx.webkit.WebViewCompat;
import androidx.webkit.WebViewFeature;

public class JRound2 {
    void returnBeforeLambda(Context context, View v) {
        if (!WebViewFeature.isFeatureSupported(WebViewFeature.START_SAFE_BROWSING)) {
            return;
        }
        v.post(() -> WebViewCompat.startSafeBrowsing(context, null));
    }
}
