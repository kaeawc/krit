package com.example

import android.os.Handler
import android.os.Looper
import android.view.View
import android.widget.TextView

fun interface KListener {
    fun onEvent()
}

class KRegistry {
    fun addKListener(l: KListener) {}
    fun removeKListener(l: KListener) {}
}

class Removals(private val view: View, private val text: TextView, private val kRegistry: KRegistry) {
    private val handler = Handler(Looper.getMainLooper())
    private val stored = { tick() }

    fun tick() {}

    fun lambdaVariables(callback: () -> Unit) {
        val r = { tick() }
        handler.postDelayed(r, 100)
        handler.removeCallbacks(r)
        view.removeCallbacks(r)
        text.removeCallbacks(callback)
        handler.removeCallbacks(stored)
        var assigned: () -> Unit = {}
        assigned = { tick() }
        handler.removeCallbacks(assigned)
    }

    fun lambdas() {
        handler.removeCallbacks { tick() }
        view.viewTreeObserver.removeOnGlobalLayoutListener { tick() }
    }

    fun references() {
        handler.removeCallbacks(::tick)
        view.removeCallbacks(::tick)
    }

    fun funInterface() {
        val l = { tick() }
        kRegistry.addKListener(l)
        kRegistry.removeKListener(l)
        kRegistry.removeKListener(KListener { tick() })
    }
}
