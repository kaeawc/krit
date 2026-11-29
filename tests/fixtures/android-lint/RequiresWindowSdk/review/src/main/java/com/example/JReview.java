package com.example;

import android.content.Context;
import androidx.window.WindowSdkExtensions;
import androidx.window.layout.WindowInfoTracker;

public class JReview {
    static class Foo {
        static Foo getInstance() { return new Foo(); }
        int getExtensionVersion() { return 9; }
    }

    void review(WindowInfoTracker tracker, Context context) {
        // Reversed operands.
        if (9 <= WindowSdkExtensions.getInstance().getExtensionVersion()) {
            tracker.getCurrentWindowLayoutInfo(context);
        }
        if (5 < WindowSdkExtensions.getInstance().getExtensionVersion()) {
            tracker.getCurrentWindowLayoutInfo(context);
        }
        // The else branch of `< 5` proves 5.
        if (WindowSdkExtensions.getInstance().getExtensionVersion() < 5) {
        } else {
            tracker.getSupportedPostures();
        }
        // Not androidx.window's WindowSdkExtensions.
        if (Foo.getInstance().getExtensionVersion() >= 6) {
            tracker.getSupportedPostures();
        }
    }
}
