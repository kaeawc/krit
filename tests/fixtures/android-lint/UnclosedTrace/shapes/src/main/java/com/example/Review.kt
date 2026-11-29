package com.example

import android.os.Trace
import com.example.other.delay

class Review {
    fun work() {
        println()
    }

    fun catchRethrow() {
        Trace.beginSection("x")
        try {
            work()
        } catch (e: Exception) {
            throw e
        }
        Trace.endSection()
    }

    fun catchThrowNew() {
        Trace.beginSection("x")
        try {
            work()
        } catch (e: IllegalStateException) {
            throw IllegalArgumentException(e)
        }
        Trace.endSection()
    }

    fun catchThrowWithFinally() {
        Trace.beginSection("x")
        try {
            work()
        } catch (e: Exception) {
            throw e
        } finally {
            Trace.endSection()
        }
    }

    fun catchThrowCaughtOutside() {
        Trace.beginSection("x")
        try {
            try {
                work()
            } catch (e: IllegalStateException) {
                throw e
            }
        } catch (e: Exception) {
        }
        Trace.endSection()
    }

    suspend fun lookalikeDelay() {
        Trace.beginSection("x")
        delay(10)
        Trace.endSection()
    }
}
