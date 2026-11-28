package com.example;

import android.content.Context;
import androidx.window.WindowSdkExtensions;
import androidx.window.layout.WindowInfoTracker;

public class JGuards {
    void guards(WindowInfoTracker tracker, Context context, WindowSdkExtensions extensions) {
        if (WindowSdkExtensions.getInstance().getExtensionVersion() >= 6) {
            tracker.getSupportedPostures();
        }
        if (WindowSdkExtensions.getInstance().getExtensionVersion() > 5) {
            tracker.getSupportedPostures();
        }
        if (6 <= WindowSdkExtensions.getInstance().getExtensionVersion()) {
            tracker.getSupportedPostures();
        }
        if (WindowSdkExtensions.getInstance().getExtensionVersion() < 6) {
        } else {
            tracker.getSupportedPostures();
        }
        int version = WindowSdkExtensions.getInstance().getExtensionVersion();
        if (version >= 9) {
            tracker.getCurrentWindowLayoutInfo(context);
        }
        if (extensions.getExtensionVersion() >= 9 && context != null) {
            tracker.getCurrentWindowLayoutInfo(context);
        }
        boolean ok = WindowSdkExtensions.getInstance().getExtensionVersion() >= 9 && tracker.getCurrentWindowLayoutInfo(context) != null;
        Object layout = WindowSdkExtensions.getInstance().getExtensionVersion() >= 9 ? tracker.getCurrentWindowLayoutInfo(context) : null;
    }

    void tooLow(WindowInfoTracker tracker, Context context) {
        if (WindowSdkExtensions.getInstance().getExtensionVersion() >= 5) {
            tracker.getSupportedPostures();
        }
        if (WindowSdkExtensions.getInstance().getExtensionVersion() >= 6) {
            tracker.getCurrentWindowLayoutInfo(context);
        }
        if (WindowSdkExtensions.getInstance().getExtensionVersion() < 6) {
            return;
        }
        tracker.getSupportedPostures();
    }
}
