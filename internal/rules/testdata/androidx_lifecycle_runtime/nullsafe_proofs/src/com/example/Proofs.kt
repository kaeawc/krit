package com.example

import androidx.lifecycle.MutableLiveData

class Proofs(private val items: List<String>, private val pairs: List<Pair<String, Int>>) {
    private val live = MutableLiveData<String>()
    private val errors = MutableLiveData<Throwable>()
    private var x: String? = null

    // A loop variable, a destructured local and a catch parameter shadow the nullable property x.
    fun loopVariable() {
        for (x in items) live.value = x
    }

    fun destructured() {
        val (x, _) = pairs.first()
        live.value = x
    }

    fun destructuredLoop() {
        for ((x, _) in pairs) live.value = x
    }

    fun catchParameter() {
        try {
            items.first()
        } catch (x: Throwable) {
            errors.value = x
        }
    }

    // A guard proves only the name it tests, only in a conjunction, and only in its own branch.
    fun otherNameGuard(x: String?, xx: String?) {
        if (xx != null) live.value = x
    }

    fun disjunctionGuard(x: String?, f: Boolean) {
        if (f || x != null) live.value = x
    }

    fun elseOfPositiveGuard(x: String?) {
        if (x != null) {
            println()
        } else {
            live.value = x
        }
    }

    fun conjunctionGuard(x: String?, f: Boolean) {
        if (f && x != null) live.value = x
    }

    // A var assigned after its proof is no longer proven.
    fun reassignedAfterGuard(y: String?) {
        var x: String? = y
        if (x != null) {
            x = y
            live.value = x
        }
    }

    fun nulledInLambda(y: String) {
        var x: String? = y
        x!!
        run { x = null }
        live.value = x
    }

    // A proof inside a lambda does not hold after it, and `?: returnLater()` is no exit.
    fun proofInLambda(x: String?) {
        val g = { x ?: error("m") }
        g()
        live.value = x
    }

    fun notAnExit(x: String?) {
        x ?: returnLater()
        live.value = x
    }

    fun exits(x: String?) {
        x ?: return
        live.value = x
    }

    private fun returnLater() {}
}
