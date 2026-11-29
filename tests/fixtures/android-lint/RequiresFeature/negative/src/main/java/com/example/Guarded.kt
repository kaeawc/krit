package com.example

import android.content.Context
import android.webkit.WebSettings
import androidx.webkit.Profile
import androidx.webkit.WebSettingsCompat
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature

fun supportsDark(): Boolean = WebViewFeature.isFeatureSupported(WebViewFeature.ALGORITHMIC_DARKENING)

fun supports(feature: String): Boolean = WebViewFeature.isFeatureSupported(feature)

fun withFeature(feature: String, block: () -> Unit) {
    if (WebViewFeature.isFeatureSupported(feature)) {
        block()
    }
}

class Guarded(private val settings: WebSettings, private val profile: Profile) {
    fun guarded(context: Context, flag: Boolean) {
        if (WebViewFeature.isFeatureSupported(WebViewFeature.ALGORITHMIC_DARKENING)) {
            WebSettingsCompat.setAlgorithmicDarkeningAllowed(settings, true)
        }
        if (WebViewFeature.isFeatureSupported(WebViewFeature.START_SAFE_BROWSING) && flag) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
        if (flag && WebViewFeature.isFeatureSupported("MULTI_PROFILE")) {
            profile.cookieManager
        }
        if (WebViewFeature.isFeatureSupported(WebViewFeature.SPECULATIVE_LOADING)) {
            WebSettingsCompat.getSpeculativeLoadingStatus(settings)
        }
        if (supportsDark()) {
            WebSettingsCompat.setAlgorithmicDarkeningAllowed(settings, true)
        }
        if (supports(WebViewFeature.ALGORITHMIC_DARKENING)) {
            WebSettingsCompat.setAlgorithmicDarkeningAllowed(settings, false)
        }
        withFeature(WebViewFeature.START_SAFE_BROWSING) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
        when {
            WebViewFeature.isFeatureSupported(WebViewFeature.MULTI_PROFILE) -> profile.cookieManager
        }
        val ok = WebViewFeature.isFeatureSupported(WebViewFeature.ALGORITHMIC_DARKENING) && run {
            WebSettingsCompat.setAlgorithmicDarkeningAllowed(settings, true)
            true
        }
        if (WebViewFeature.isFeatureSupported(WebViewFeature.START_SAFE_BROWSING)) {
            run { WebViewCompat.startSafeBrowsing(context, null) }
        }
    }

    fun earlyReturn(context: Context) {
        if (!WebViewFeature.isFeatureSupported(WebViewFeature.START_SAFE_BROWSING)) {
            return
        }
        WebViewCompat.startSafeBrowsing(context, null)
    }

    fun earlyReturnBare(context: Context) {
        if (!WebViewFeature.isFeatureSupported(WebViewFeature.START_SAFE_BROWSING)) return
        WebViewCompat.startSafeBrowsing(context, null)
    }

    fun elseOfNegated(context: Context) {
        if (!WebViewFeature.isFeatureSupported(WebViewFeature.START_SAFE_BROWSING)) {
            println()
        } else {
            WebViewCompat.startSafeBrowsing(context, null)
        }
    }

    // A callable reference does not call the API.
    fun reference() {
        val f = WebSettingsCompat::setAlgorithmicDarkeningAllowed
    }
}
