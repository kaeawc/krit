package com.example;

import android.os.Trace;

public class JReview {
    void risky() throws IllegalStateException {
        if (System.nanoTime() < 0) {
            throw new IllegalStateException();
        }
    }

    boolean check(int i) throws IllegalStateException {
        return i > 0 && System.nanoTime() > 0;
    }

    void catchRethrow() {
        Trace.beginSection("x");
        try {
            risky();
        } catch (RuntimeException e) {
            throw e;
        }
        Trace.endSection();
    }

    void catchThrowNew() {
        Trace.beginSection("x");
        try {
            risky();
        } catch (IllegalStateException e) {
            throw new IllegalArgumentException(e);
        }
        Trace.endSection();
    }

    void forAssignedInit(int n) {
        int i;
        Trace.beginSection("x");
        for (i = 0; check(i); i++) {
            n--;
        }
        Trace.endSection();
    }

    void forDeclaredInit(int n) {
        Trace.beginSection("x");
        for (int i = 0; check(i); i++) {
            n--;
        }
        Trace.endSection();
    }

    void labeledBreak(int[][] rows) {
        outer:
        for (int[] row : rows) {
            Trace.beginSection("x");
            for (int x : row) {
                if (x > 0) {
                    break outer;
                }
            }
            Trace.endSection();
        }
    }

    void labeledContinue(int[][] rows) {
        outer:
        for (int[] row : rows) {
            Trace.beginSection("x");
            for (int x : row) {
                if (x > 0) {
                    continue outer;
                }
            }
            Trace.endSection();
        }
    }

    void unlabeledBreak(int[][] rows) {
        for (int[] row : rows) {
            Trace.beginSection("x");
            for (int x : row) {
                if (x > 0) {
                    break;
                }
            }
            Trace.endSection();
        }
    }
}
