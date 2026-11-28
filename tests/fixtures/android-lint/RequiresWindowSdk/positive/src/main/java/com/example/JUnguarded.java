package com.example;

import android.content.Context;
import androidx.window.layout.WindowInfoTracker;

public class JUnguarded {
    void calls(WindowInfoTracker tracker, Context context) {
        tracker.getSupportedPostures();
        tracker.getCurrentWindowLayoutInfo(context);
        WindowInfoTracker.getOrCreate(context).getSupportedPostures();
        new Lookalike().getSupportedPostures();
    }

    static class Lookalike {
        Object getSupportedPostures() { return null; }
    }
}
