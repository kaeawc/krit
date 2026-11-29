package com.example.shadow

// A same-package function that can take the lambda still shadows kotlin.runCatching.
fun <T> runCatching(block: () -> T): T = block()

fun f() = runCatching { 1 }
