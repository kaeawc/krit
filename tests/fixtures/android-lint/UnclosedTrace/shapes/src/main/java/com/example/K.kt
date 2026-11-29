package com.example

import android.os.Trace
import kotlinx.coroutines.delay

class K {
    fun work() {}
    fun flag(): Boolean = true
    suspend fun pause() {}

    fun ok() {
        Trace.beginSection("ok")
        Trace.endSection()
    }

    fun okTryFinally(): Boolean {
        try {
            Trace.beginSection("ok")
            work()
            return true
        } finally {
            Trace.endSection()
        }
    }

    fun okBeginOutsideTry() {
        Trace.beginSection("ok")
        try {
            work()
        } finally {
            Trace.endSection()
        }
    }

    fun throwsBetween() {
        Trace.beginSection("x")
        work()
        Trace.endSection()
    }

    fun returnsBetween(a: Int) {
        Trace.beginSection("x")
        if (a > 0) return
        Trace.endSection()
    }

    fun neverClosed() {
        Trace.beginSection("x")
    }

    fun neverClosedAfterCall() {
        Trace.beginSection("x")
        work()
    }

    fun conditionalEnd(a: Int) {
        Trace.beginSection("x")
        if (a > 0) {
            Trace.endSection()
        }
    }

    fun bothBranches(a: Int) {
        Trace.beginSection("x")
        if (a > 0) {
            Trace.endSection()
        } else {
            Trace.endSection()
        }
    }

    suspend fun suspends() {
        Trace.beginSection("x")
        delay(10)
        Trace.endSection()
    }

    suspend fun suspendsLocal() {
        Trace.beginSection("x")
        pause()
        Trace.endSection()
    }

    fun nested() {
        Trace.beginSection("outer")
        Trace.beginSection("inner")
        Trace.endSection()
    }

    fun enabled() {
        if (Trace.isEnabled()) {
            Trace.beginSection("x")
        }
        if (Trace.isEnabled()) {
            Trace.endSection()
        }
    }

    fun throwStatement(a: Int) {
        Trace.beginSection("x")
        if (a > 0) throw IllegalStateException()
        Trace.endSection()
    }

    fun caught() {
        Trace.beginSection("x")
        try {
            work()
        } catch (e: Exception) {
        }
        Trace.endSection()
    }

    fun inLambda(items: List<Int>) {
        Trace.beginSection("x")
        items.forEach { work() }
        Trace.endSection()
    }

    fun scoping() {
        Trace.beginSection("x")
        run { }
        Trace.endSection()
    }

    fun loop(items: List<Int>) {
        Trace.beginSection("x")
        for (i in items) {
            if (i > 3) break
        }
        Trace.endSection()
    }

    fun arithmetic(a: Int, b: Int): Int {
        Trace.beginSection("x")
        val c = a / b
        Trace.endSection()
        return c
    }

    fun safeCalls(list: List<Int>) {
        Trace.beginSection("x")
        list.isEmpty()
        Trace.endSection()
    }

    fun androidx() {
        androidx.tracing.Trace.beginSection("x")
        work()
        androidx.tracing.Trace.endSection()
    }

    fun systemTrace() {
        Trace.beginAsyncSection("x", 1)
        Trace.endAsyncSection("x", 1)
    }

    fun elvis(s: String?) {
        Trace.beginSection("x")
        val l = s?.length ?: return
        Trace.endSection()
    }

    fun whenBranches(a: Int) {
        Trace.beginSection("x")
        when (a) {
            1 -> Trace.endSection()
            else -> {}
        }
    }
}
