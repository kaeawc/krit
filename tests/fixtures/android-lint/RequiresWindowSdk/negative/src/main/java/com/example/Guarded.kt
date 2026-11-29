package com.example

import androidx.window.RequiresWindowSdkExtension
import androidx.window.layout.WindowInfoTracker

@RequiresWindowSdkExtension(version = 6)
class Guarded(private val tracker: WindowInfoTracker) {
    fun f() {
        tracker.supportedPostures
    }
}

// Not androidx.window's WindowInfoTracker.
class LocalTracker {
    val supportedPostures: List<Any> = emptyList()
}

fun local(tracker: LocalTracker) = tracker.supportedPostures
