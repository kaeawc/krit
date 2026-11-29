package com.example;

import android.os.Trace;
import java.io.IOException;

public class J {
    void work() {}
    void io() throws IOException {}

    void javaCall() {
        Trace.beginSection("x");
        work();
        Trace.endSection();
    }

    void javaThrows() throws IOException {
        Trace.beginSection("x");
        io();
        Trace.endSection();
    }

    void javaReturn(int a) {
        Trace.beginSection("x");
        if (a > 0) {
            return;
        }
        Trace.endSection();
    }

    void javaNever() {
        Trace.beginSection("x");
        work();
    }

    void javaLibrary() throws InterruptedException {
        Trace.beginSection("x");
        Thread.sleep(10);
        Trace.endSection();
    }

    void javaRuntime(String s) {
        Trace.beginSection("x");
        Integer.parseInt(s);
        Trace.endSection();
    }
}
