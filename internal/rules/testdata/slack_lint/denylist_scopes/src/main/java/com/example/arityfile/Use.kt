package com.example.arityfile

private fun runCatching(a: Int, b: Int): Int = a + b

fun f() = runCatching { 1 }
