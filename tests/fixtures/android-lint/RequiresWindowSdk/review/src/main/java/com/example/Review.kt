package com.example

import androidx.window.WindowSdkExtensions
import androidx.window.layout.WindowInfoTracker

class Review(private val tracker: WindowInfoTracker) {
    private val ext = WindowSdkExtensions.getInstance()

    fun stored() {
        if (ext.extensionVersion >= 6) {
            tracker.supportedPostures
        }
    }

    fun reference() {
        val postures = tracker::supportedPostures
    }
}
