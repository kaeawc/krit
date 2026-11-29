package com.example;

import android.os.Trace;

public class JClosed {
    void work() {}

    void javaCalls() {
        Trace.beginSection("a");
        work();
        Trace.endSection();
    }

    int tryFinally(int a) {
        Trace.beginSection("b");
        try {
            return a / 2;
        } finally {
            Trace.endSection();
        }
    }
}
