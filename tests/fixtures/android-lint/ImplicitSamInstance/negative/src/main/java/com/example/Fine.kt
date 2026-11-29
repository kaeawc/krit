package com.example

import android.os.Handler
import android.os.Looper
import android.view.View

fun interface KListener {
    fun onEvent()
}

// No paired add method and no Listener suffix: a filter, not an instance removal.
class Filters {
    fun removeMatching(l: KListener) {}
}

// Not android.os.Handler.
class Scheduler {
    fun postDelayed(r: Runnable, delay: Long) {}
    fun removeCallbacks(r: Runnable) {}
}

class Fine(private val view: View, private val filters: Filters, private val scheduler: Scheduler) {
    private val handler = Handler(Looper.getMainLooper())

    fun tick() {}

    fun fine() {
        // Shared explicit instances match.
        val r = Runnable { tick() }
        handler.postDelayed(r, 100)
        handler.removeCallbacks(r)
        // Adding is fine; only removal compares instances.
        handler.post { tick() }
        view.post(::tick)
        filters.removeMatching { tick() }
        scheduler.removeCallbacks(::tick)
        // A lambda parameter is not a function-typed variable of the method.
        listOf(r).forEach { r -> handler.removeCallbacks(r) }
    }
}
