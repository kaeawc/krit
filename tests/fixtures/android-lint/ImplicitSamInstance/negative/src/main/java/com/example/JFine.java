package com.example;

import android.os.Handler;

// Lint checks Kotlin files only.
public class JFine {
    void f(Handler handler) {
        Runnable r = () -> {};
        handler.removeCallbacks(r);
    }
}
