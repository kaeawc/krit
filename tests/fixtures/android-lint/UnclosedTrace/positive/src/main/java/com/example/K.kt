package com.example

import android.os.Trace
import java.io.Closeable

class K(private val res: Closeable) {
    private var counter = 0
    val custom: Int get() = counter + 1
    val lazyValue by lazy { 3 }

    fun work() {}

    fun not(flag: Boolean) {
        Trace.beginSection("x")
        val b = !flag
        Trace.endSection()
    }

    fun minus(a: Int) {
        Trace.beginSection("x")
        val b = -a
        Trace.endSection()
    }

    fun concat(a: Int) {
        Trace.beginSection("x")
        val s = "a" + a
        Trace.endSection()
    }

    fun index(list: List<Int>) {
        Trace.beginSection("x")
        val v = list[0]
        Trace.endSection()
    }

    fun contains(list: List<Int>) {
        Trace.beginSection("x")
        val v = 3 in list
        Trace.endSection()
    }

    fun notNull(s: String?) {
        Trace.beginSection("x")
        val v = s!!
        Trace.endSection()
    }

    fun customGetter() {
        Trace.beginSection("x")
        val v = custom
        Trace.endSection()
    }

    fun delegated() {
        Trace.beginSection("x")
        val v = lazyValue
        Trace.endSection()
    }

    fun plainProperty() {
        Trace.beginSection("x")
        val v = counter
        Trace.endSection()
    }

    fun returnInTryWithCatchAndFinally(a: Int) {
        try {
            Trace.beginSection("x")
            if (a > 0) return
        } catch (e: Exception) {
        } finally {
        }
        Trace.endSection()
    }

    fun returnInTryWithFinally(a: Int) {
        try {
            Trace.beginSection("x")
            if (a > 0) return
        } finally {
        }
        Trace.endSection()
    }

    fun throwInCatch(a: Int) {
        Trace.beginSection("x")
        try {
            if (a > 0) throw IllegalStateException()
        } catch (e: IllegalStateException) {
            throw e
        }
        Trace.endSection()
    }

    fun caughtThrow(a: Int) {
        Trace.beginSection("x")
        try {
            if (a > 0) throw IllegalStateException()
        } catch (e: Exception) {
        }
        Trace.endSection()
    }

    fun uncaughtType(a: Int) {
        Trace.beginSection("x")
        try {
            if (a > 0) throw IllegalStateException()
        } catch (e: java.io.IOException) {
        }
        Trace.endSection()
    }

    fun whenExpression(a: Int): Int {
        Trace.beginSection("x")
        val v = when (a) {
            1 -> 2
            else -> 3
        }
        Trace.endSection()
        return v
    }

    fun useBlock() {
        Trace.beginSection("x")
        res.use { }
        Trace.endSection()
    }

    fun inLambda(items: List<Int>) {
        items.forEach {
            Trace.beginSection("x")
            work()
        }
    }

    val runnable = Runnable {
        Trace.beginSection("x")
    }

    init {
        Trace.beginSection("init")
    }

    fun endInLambda(items: List<Int>) {
        Trace.beginSection("x")
        items.forEach {
            Trace.endSection()
        }
    }

    fun letBlock(s: String?) {
        Trace.beginSection("x")
        s?.let { work() }
        Trace.endSection()
    }

    fun whileLoop(a: Int) {
        Trace.beginSection("x")
        var i = a
        while (i > 0) {
            i--
        }
        Trace.endSection()
    }

    fun continueLoop(items: List<Int>) {
        Trace.beginSection("x")
        for (i in items) {
            if (i > 3) continue
        }
        Trace.endSection()
    }

    fun labeledReturn(items: List<Int>) {
        Trace.beginSection("x")
        items.forEach {
            if (it > 3) return@forEach
        }
        Trace.endSection()
    }
}
