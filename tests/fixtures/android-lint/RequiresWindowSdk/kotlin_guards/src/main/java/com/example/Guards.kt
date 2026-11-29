package com.example

import android.content.Context
import androidx.window.WindowSdkExtensions
import androidx.window.layout.WindowInfoTracker

class Guards(private val tracker: WindowInfoTracker, private val context: Context) {
    fun guards() {
        if (WindowSdkExtensions.getInstance().extensionVersion >= 6) {
            tracker.supportedPostures
        }
        if (WindowSdkExtensions.getInstance().extensionVersion > 5) {
            tracker.supportedPostures
        }
        if (WindowSdkExtensions.getInstance().extensionVersion < 6) {
            println()
        } else {
            tracker.supportedPostures
        }
        val version = WindowSdkExtensions.getInstance().extensionVersion
        if (version >= 9) {
            tracker.getCurrentWindowLayoutInfo(context)
        }
        val ok = WindowSdkExtensions.getInstance().extensionVersion >= 9 && tracker.getCurrentWindowLayoutInfo(context) != null
        if (WindowSdkExtensions.getInstance().extensionVersion >= 6) {
            run { tracker.supportedPostures }
        }
    }

    fun tooLow() {
        if (WindowSdkExtensions.getInstance().extensionVersion >= 5) {
            tracker.supportedPostures
        }
    }
}
