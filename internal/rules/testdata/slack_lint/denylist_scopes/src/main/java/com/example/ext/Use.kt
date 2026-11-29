package com.example.ext

fun f() = runCatching { 1 }

fun g() = "x".runCatching { 1 }
