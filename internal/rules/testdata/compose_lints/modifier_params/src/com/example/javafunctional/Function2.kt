package com.example.javafunctional

// A Kotlin interface annotated with java.lang.FunctionalInterface (default-imported on the JVM).
@FunctionalInterface
interface Function2<A, R> {
    fun invoke(a: A): R
}
