package com.example

import android.content.Context
import android.content.pm.PackageManager
import androidx.annotation.RequiresFeature
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import androidx.webkit.WebViewFeature.*

class Lens {
    @RequiresFeature(name = "android.hardware.camera", enforcement = "android.content.pm.PackageManager#hasSystemFeature")
    fun open() {}
}

class Round2(private val lens: Lens, private val configured: String) {
    // The early return leaves the function before the lambda runs.
    fun returnBeforeLambda(context: Context, items: List<Int>) {
        if (!WebViewFeature.isFeatureSupported(START_SAFE_BROWSING)) return
        items.forEach { WebViewCompat.startSafeBrowsing(context, null) }
    }

    fun wrongSdkFeature(pm: PackageManager) {
        if (pm.hasSystemFeature(PackageManager.FEATURE_WIFI)) {
            lens.open()
        }
        if (pm.hasSystemFeature(PackageManager.FEATURE_CAMERA)) {
            lens.open()
        }
    }

    fun wrongStar(context: Context) {
        if (WebViewFeature.isFeatureSupported(VISUAL_STATE_CALLBACK)) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
    }

    fun wrongVal(context: Context) {
        val f = VISUAL_STATE_CALLBACK
        if (WebViewFeature.isFeatureSupported(f)) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
    }

    fun reassignedVar(context: Context) {
        var f = START_SAFE_BROWSING
        f = VISUAL_STATE_CALLBACK
        if (WebViewFeature.isFeatureSupported(f)) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
    }

    // krit cannot see these names.
    fun opaque(context: Context, feature: String) {
        if (WebViewFeature.isFeatureSupported(feature)) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
        if (WebViewFeature.isFeatureSupported(configured)) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
        if (WebViewFeature.isFeatureSupported(pick())) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
    }

    private fun pick(): String = START_SAFE_BROWSING
}
