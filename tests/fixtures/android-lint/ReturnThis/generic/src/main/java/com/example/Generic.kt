package com.example

import androidx.annotation.ReturnThis

open class Setter<T> {
    @ReturnThis
    open fun set(value: T): Setter<T> = this

    open fun set(value: String): Setter<T> = this

    @ReturnThis
    open fun setAll(values: List<T>): Setter<T> = this
}

class IntSetter : Setter<Int>() {
    // Overrides the annotated set(T), with T = Int.
    override fun set(value: Int): Setter<Int> = IntSetter()

    // Overrides set(String), which is not annotated.
    override fun set(value: String): Setter<Int> = IntSetter()

    override fun setAll(values: List<Int>): Setter<Int> = IntSetter()
}

// T reaches Setter through a generic class in between.
open class Middle<U> : Setter<U>()

class LongSetter : Middle<Long>() {
    override fun set(value: Long): Setter<Long> = LongSetter()
}

// A subclass that passes its own type parameter on.
open class Pass<V> : Setter<V>() {
    override fun set(value: V): Setter<V> = Pass()
}

interface Builder<B> {
    @ReturnThis
    fun with(value: B): Builder<B>
}

class TextBuilder : Builder<CharSequence> {
    override fun with(value: CharSequence): Builder<CharSequence> = TextBuilder()
}

class NullableSetter : Setter<Int?>() {
    override fun set(value: Int?): Setter<Int?> = NullableSetter()
}

open class Maybe<T> {
    @ReturnThis
    open fun maybe(value: T?): Maybe<T> = this
}

// T? with T = Int? is Int?.
class NullableMaybe : Maybe<Int?>() {
    override fun maybe(value: Int?): Maybe<Int?> = NullableMaybe()
}

open class Shadow<T> {
    // The method's own T shadows the class's.
    @ReturnThis
    open fun <T> put(value: T): Shadow<*> = this
}

class IntShadow : Shadow<Int>() {
    override fun <T> put(value: T): Shadow<*> = IntShadow()
}

open class Reader<T> {
    @ReturnThis
    open fun readAll(values: List<out T>): Reader<T> = this

    @ReturnThis
    open fun sortWith(comparator: Comparator<in T>): Reader<T> = this
}

// Use-site variance keeps T apart from `out` and `in`: these override readAll and sortWith.
class TextReader : Reader<CharSequence>() {
    override fun readAll(values: List<out CharSequence>): Reader<CharSequence> = TextReader()

    override fun sortWith(comparator: Comparator<in CharSequence>): Reader<CharSequence> = TextReader()
}
