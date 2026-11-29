package com.example

import android.content.Context
import android.content.pm.PackageManager
import androidx.annotation.RequiresFeature
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import androidx.webkit.WebViewFeature.*

class FakePm {
    fun hasSystemFeature(name: String): Boolean = true
}

class Camera {
    @RequiresFeature(name = "android.hardware.camera", enforcement = "android.content.pm.PackageManager#hasSystemFeature")
    fun open() {}
}

class StarGuard(private val camera: Camera) {
    fun star(context: Context) {
        if (WebViewFeature.isFeatureSupported(START_SAFE_BROWSING)) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
    }

    fun local(context: Context) {
        val feature = WebViewFeature.START_SAFE_BROWSING
        if (WebViewFeature.isFeatureSupported(feature)) {
            WebViewCompat.startSafeBrowsing(context, null)
        }
    }

    // PackageManager.FEATURE_CAMERA is "android.hardware.camera".
    fun sdkConstant(pm: PackageManager) {
        if (pm.hasSystemFeature(PackageManager.FEATURE_CAMERA)) {
            camera.open()
        }
    }

    // Not PackageManager.
    fun lookalike(fake: FakePm) {
        if (fake.hasSystemFeature("android.hardware.camera")) {
            camera.open()
        }
    }

    // These early returns need not leave the function.
    fun nestedReturn(context: Context, flag: Boolean) {
        if (flag) {
            if (!WebViewFeature.isFeatureSupported(START_SAFE_BROWSING)) return
        }
        WebViewCompat.startSafeBrowsing(context, null)
    }

    fun lambdaReturn(context: Context, items: List<Int>) {
        items.forEach {
            if (!WebViewFeature.isFeatureSupported(START_SAFE_BROWSING)) return@forEach
        }
        WebViewCompat.startSafeBrowsing(context, null)
    }

    fun localFunctionReturn(context: Context) {
        fun check() {
            if (!WebViewFeature.isFeatureSupported(START_SAFE_BROWSING)) return
        }
        check()
        WebViewCompat.startSafeBrowsing(context, null)
    }
}
