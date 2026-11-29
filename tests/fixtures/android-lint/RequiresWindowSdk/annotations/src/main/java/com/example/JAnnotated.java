package com.example;

import android.content.Context;
import androidx.window.RequiresWindowSdkExtension;
import androidx.window.layout.WindowInfoTracker;

public class JAnnotated {
    @RequiresWindowSdkExtension(version = 6)
    void annotated(WindowInfoTracker tracker, Context context) {
        tracker.getSupportedPostures();
        tracker.getCurrentWindowLayoutInfo(context);
    }
}
