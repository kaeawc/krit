package com.example

import androidx.lifecycle.MutableLiveData

class Review(private val flag: Boolean) {
    private val live = MutableLiveData<String>()

    // A proof in a branch, a loop body or a short-circuited operand does not hold after its statement.
    fun conditionalProof(x: String?) {
        if (flag) x!!
        live.value = x
    }

    fun loopProof(x: String?, items: List<Int>) {
        for (i in items) x!!
        live.value = x
    }

    fun shortCircuitProof(x: String?) {
        flag && x!!.isEmpty()
        live.value = x
    }

    fun unconditionalProof(x: String?) {
        x!!
        live.value = x
    }

    fun conditionProof(x: String?) {
        if (x!!.isEmpty()) println()
        live.value = x
    }

    // A test of an outer x does not prove an inner x declared after it.
    fun innerShadow(x: String?, y: String?) {
        if (x != null) {
            val x: String? = y
            live.value = x
        }
    }

    // A write to an inner x does not undo the proof of the outer one.
    fun innerVarWrite(x: String?) {
        x ?: return
        run {
            var x: String? = "a"
            x = null
            println(x)
        }
        live.value = x
    }

    // A write after the proving term, or after the proof in the same statement, undoes it.
    fun writeInCondition(y: String) {
        var x: String? = y
        if (x != null && run { x = null; true }) live.value = x
    }

    fun writeInStatement(y: String) {
        var x: String? = y
        val pair = Pair(x!!, run { x = null })
        println(pair)
        live.value = x
    }
}
