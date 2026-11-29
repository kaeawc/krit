package com.example

import android.app.VoiceInteractor
import android.content.pm.PackageManager
import android.os.Handler
import android.os.Looper

class Scopes(private val pm: PackageManager, private val voice: VoiceInteractor) {
    private val handler = Handler(Looper.getMainLooper())
    private val job: Runnable = Runnable { tick() }

    fun tick() {}

    // A same-named local in a nested lambda, local function or block does not hide the outer Runnable.
    fun nestedShadow(cb: Runnable) {
        listOf(1).forEach { val cb = { tick() }; cb() }
        handler.removeCallbacks(cb)
    }

    fun nestedFun(cb: Runnable) {
        fun helper() {
            val cb: () -> Unit = {}
            cb()
        }
        handler.removeCallbacks(cb)
    }

    fun blockShadow(flag: Boolean) {
        if (flag) {
            val job = { tick() }
            job()
        }
        handler.removeCallbacks(job)
    }

    // PackageManager has no removeCallbacks.
    fun otherClass(r: () -> Unit) {
        pm.removeCallbacks(r)
    }

    // VoiceInteractor's Runnable removal is not one of the classes Lint checks callable references for.
    fun otherOwner() {
        voice.unregisterOnDestroyedCallback(::tick)
    }
}

class Inner {
    class Nested {
        val job = { }
    }
}

// A Kotlin function type is not a functional interface.
class Functions {
    fun addFn(f: () -> Unit) {}
    fun removeFn(f: () -> Unit) {}
}

// A same-file class whose parameter type is not a functional interface.
class Things {
    fun addThing(x: Any) {}
    fun removeThing(x: Any) {}
}

// The lambda resolves to the function-type overload.
class Overloaded {
    fun addListener(r: Runnable) {}
    fun removeListener(r: Runnable) {}
    fun removeListener(f: () -> Unit) {}
}

fun useFunctions(functions: Functions, overloaded: Overloaded, things: Things) {
    functions.removeFn { }
    things.removeThing { }
    overloaded.removeListener { }
}
