package com.example

import android.content.Context
import android.view.View

fun interface Listener {
    fun onEvent()
}

class Registry {
    fun addListener(l: Listener) {}
    fun removeListener(l: Listener) {}

    // Named arguments in another order: only the Listener parameter is converted.
    fun addBoth(listener: Listener, callback: () -> Unit) {}
    fun removeBoth(listener: Listener, callback: () -> Unit) {}

    // An implicit receiver inside the declaring class.
    fun clear() {
        removeListener { }
    }
}

// Runnable comes from the default java.lang import.
class Queue {
    fun addTask(task: Runnable) {}
    fun removeTask(task: Runnable) {}
}

// Two removeOverloaded methods of one arity: the argument type picks one.
class Overloads {
    fun addOverloaded(callback: (Int) -> Unit) {}
    fun removeOverloaded(callback: (Int) -> Unit) {}
    fun removeOverloaded(l: Listener) {}
}

class Holder(private val registry: Registry) {
    val listener: Listener = Listener { }

    fun member() {
        registry.removeListener(listener)
    }
}

val listener = { }

// An unqualified removal in a View subclass.
class Custom(context: Context) : View(context) {
    fun stop(r: () -> Unit) {
        removeCallbacks(r)
    }
}

class Review(private val registry: Registry, private val queue: Queue, private val overloads: Overloads) {
    fun named(saved: Listener, cb: () -> Unit) {
        registry.removeBoth(callback = cb, listener = saved)
        registry.removeBoth(callback = {}, listener = { })
    }

    fun defaultImport() {
        queue.removeTask { }
    }

    fun overloaded(cb: (Int) -> Unit) {
        overloads.removeOverloaded(cb)
    }

    // A nested function's local does not hide the parameter.
    fun probe(listener: Listener) {
        fun nested() {
            val listener = { }
        }
        registry.removeListener(listener)
    }
}
