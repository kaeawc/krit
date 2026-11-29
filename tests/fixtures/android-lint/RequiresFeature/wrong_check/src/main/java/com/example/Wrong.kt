package com.example

import android.content.Context
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature

class Wrong {
    fun wrong(context: Context, flag: Boolean) {
        // Another feature.
        if (WebViewFeature.isFeatureSupported(WebViewFeature.MULTI_PROFILE)) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
        // The branch runs when the feature is missing.
        if (!WebViewFeature.isFeatureSupported(WebViewFeature.START_SAFE_BROWSING)) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
        if (WebViewFeature.isFeatureSupported(WebViewFeature.START_SAFE_BROWSING) || flag) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
        if (WebViewFeature.isFeatureSupported(WebViewFeature.START_SAFE_BROWSING)) {
        } else {
            WebViewCompat.startSafeBrowsing(context, null)
        }
        // Lint does not follow a Boolean local.
        val checked = WebViewFeature.isFeatureSupported(WebViewFeature.START_SAFE_BROWSING)
        if (checked) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
    }

    // An early return in another function does not guard this one.
    fun later(context: Context) {
        WebViewCompat.startSafeBrowsing(context, null)
    }
}
