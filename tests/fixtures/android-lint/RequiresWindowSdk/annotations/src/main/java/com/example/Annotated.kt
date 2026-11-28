package com.example

import android.content.Context
import androidx.window.RequiresWindowSdkExtension
import androidx.window.layout.WindowInfoTracker

class Annotated(private val tracker: WindowInfoTracker, private val context: Context) {
    @RequiresWindowSdkExtension(version = 6)
    fun annotated() {
        tracker.supportedPostures
        tracker.getCurrentWindowLayoutInfo(context)
    }

    @RequiresWindowSdkExtension(6)
    fun positional() {
        tracker.supportedPostures
    }
}

@RequiresWindowSdkExtension(version = 9)
class AnnotatedClass(private val tracker: WindowInfoTracker, private val context: Context) {
    fun f() {
        tracker.getCurrentWindowLayoutInfo(context)
    }
}
