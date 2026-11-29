package com.example

import android.os.Trace

class Closed {
    fun work() {}
    fun fetch(): Int = 1

    fun straight() {
        Trace.beginSection("a")
        Trace.endSection()
    }

    fun tryFinally(): Int {
        try {
            Trace.beginSection("b")
            return fetch() / 2
        } finally {
            Trace.endSection()
        }
    }

    fun beginBeforeTry(items: List<Int>) {
        Trace.beginSection("c")
        try {
            items.forEach { work() }
        } finally {
            Trace.endSection()
        }
    }

    fun bothBranches(a: Int) {
        Trace.beginSection("d")
        if (a > 0) {
            Trace.endSection()
        } else {
            Trace.endSection()
        }
    }

    fun nested() {
        Trace.beginSection("outer")
        Trace.beginSection("inner")
        Trace.endSection()
        Trace.endSection()
    }

    fun enabled() {
        if (Trace.isEnabled()) {
            Trace.beginSection("e")
        }
        if (Trace.isEnabled()) {
            Trace.endSection()
        }
    }

    // Safe calls in between: a same-file function with an empty body, isEmpty and a scope function.
    fun safeCalls(list: List<Int>) {
        Trace.beginSection("f")
        work()
        list.isEmpty()
        run { }
        Trace.endSection()
    }

    // Not android.os.Trace.
    fun lookalike() {
        FakeTrace.beginSection("g")
    }
}

object FakeTrace {
    fun beginSection(name: String) {}
}
