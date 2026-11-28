package com.example

import android.content.Context
import android.webkit.WebSettings
import androidx.webkit.ProcessGlobalConfig
import androidx.webkit.Profile
import androidx.webkit.WebSettingsCompat
import androidx.webkit.WebViewCompat

class Unguarded(private val settings: WebSettings, private val profile: Profile) {
    fun calls(context: Context) {
        WebSettingsCompat.setAlgorithmicDarkeningAllowed(settings, true)
        WebViewCompat.startSafeBrowsing(context, null)
        profile.cookieManager
        profile.getCookieManager()
        // The feature's value differs from its WebViewFeature constant (SPECULATIVE_LOADING).
        WebSettingsCompat.getSpeculativeLoadingStatus(settings)
        // A startup feature, checked with isStartupFeatureSupported.
        ProcessGlobalConfig().setDataDirectorySuffix(context, "x")
        settings.let { WebSettingsCompat.setAlgorithmicDarkeningAllowed(it, true) }
    }
}
