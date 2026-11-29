package com.example.arity

fun f() = runCatching { 1 }

fun g() = runCatching(1, 2)
