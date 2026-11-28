package com.example

import android.content.Context
import androidx.window.embedding.ActivityEmbeddingController
import androidx.window.embedding.SplitController
import androidx.window.layout.WindowInfoTracker

class Unguarded(private val tracker: WindowInfoTracker, private val context: Context) {
    fun calls() {
        tracker.supportedPostures
        WindowInfoTracker.getOrCreate(context).supportedPostures
        tracker.getCurrentWindowLayoutInfo(context)
        ActivityEmbeddingController.getInstance(context).invalidateVisibleActivityStacks()
        SplitController.getInstance(context).clearSplitAttributesCalculator()
        val ref = tracker::getCurrentWindowLayoutInfo
        // An early return does not count, nor does a when entry.
        if (flag()) return
        when {
            flag() -> tracker.supportedPostures
        }
    }

    private fun flag() = true
}
