package com.example;

import android.os.Trace;
import java.io.FileInputStream;
import java.io.IOException;

public class J {
    J() {
        Trace.beginSection("ctor");
    }

    void work() {}

    void javaBreak(int[] items) {
        Trace.beginSection("x");
        for (int i : items) {
            if (i > 3) break;
        }
        Trace.endSection();
    }

    void javaContinue(int[] items) {
        Trace.beginSection("x");
        for (int i = 0; i < items.length; i++) {
            if (i > 3) continue;
        }
        Trace.endSection();
    }

    void javaSwitch(int a) {
        Trace.beginSection("x");
        switch (a) {
            case 1:
                Trace.endSection();
                break;
            default:
                Trace.endSection();
        }
    }

    void javaTryResources(String path) throws IOException {
        Trace.beginSection("x");
        try (FileInputStream in = new FileInputStream(path)) {
            work();
        }
        Trace.endSection();
    }

    void javaReturnInFinally(int a) {
        try {
            Trace.beginSection("x");
            if (a > 0) return;
        } finally {
            Trace.endSection();
        }
    }

    void javaLambda(Runnable r) {
        Trace.beginSection("x");
        new Thread(() -> work()).start();
        Trace.endSection();
    }
}
