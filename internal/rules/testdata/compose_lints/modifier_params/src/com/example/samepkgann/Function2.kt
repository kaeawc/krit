package com.example.samepkgann

@FunctionalInterface
interface Function2<A, R> {
    fun invoke(a: A): R
}
