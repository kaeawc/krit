package com.example.ext

// An extension needs a receiver: it does not shadow kotlin.runCatching for a plain call.
fun <T> String.runCatching(block: () -> T): T = block()
