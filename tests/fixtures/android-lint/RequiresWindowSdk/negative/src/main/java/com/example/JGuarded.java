package com.example;

import android.content.Context;
import androidx.window.RequiresWindowSdkExtension;
import androidx.window.WindowSdkExtensions;
import androidx.window.layout.WindowInfoTracker;

public class JGuarded {
    void guarded(WindowInfoTracker tracker, Context context) {
        if (WindowSdkExtensions.getInstance().getExtensionVersion() >= 9) {
            tracker.getSupportedPostures();
            tracker.getCurrentWindowLayoutInfo(context);
        }
        if (WindowSdkExtensions.getInstance().getExtensionVersion() < 6) {
        } else {
            tracker.getSupportedPostures();
        }
    }

    @RequiresWindowSdkExtension(version = 9)
    void annotated(WindowInfoTracker tracker, Context context) {
        tracker.getCurrentWindowLayoutInfo(context);
    }

    // A project class with the same member names.
    void lookalike(Tracker tracker) {
        tracker.getSupportedPostures();
    }

    static class Tracker {
        Object getSupportedPostures() { return null; }
    }
}
