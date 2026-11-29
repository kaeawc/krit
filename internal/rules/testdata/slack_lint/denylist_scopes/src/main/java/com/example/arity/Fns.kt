package com.example.arity

// Two Int parameters cannot take one lambda, so the call falls through to kotlin.runCatching.
fun runCatching(a: Int, b: Int): Int = a + b
