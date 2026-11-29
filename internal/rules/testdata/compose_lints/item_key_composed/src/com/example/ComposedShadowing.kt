package com.example

import androidx.compose.ui.Modifier
import androidx.compose.ui.composed

// Receivers krit proves are a Modifier through `!!`, parentheses and typed bindings (#1821).
fun notNull(modifier: Modifier?) = modifier!!.composed { this }

fun parenthesized(modifier: Modifier) = (modifier).composed { this }

fun notNullChain(modifier: Modifier?) = modifier!!.then(Modifier).composed { this }

fun typedLambda(mods: List<Modifier>) = mods.map { m: Modifier -> m.composed { this } }

fun typedLoop(mods: List<Modifier>) {
    for (m: Modifier in mods) println(m.composed { this })
}

fun anonymous(mods: List<Modifier>) = mods.map(fun(m: Modifier) = m.composed { this })

// Lint infers an untyped lambda parameter's type; krit does not (known-false-negatives.txt).
fun untypedLambda(mods: List<Modifier>) = mods.map { m -> m.composed { this } }

// A binding of another type shadows the outer Modifier: composed resolves to Other's member.
fun shadowedByLambda(m: Modifier, others: List<Other>) = others.map { m: Other -> m.composed { } }

fun shadowedByUntypedLambda(m: Modifier, others: List<Other>) = others.forEach { m -> m.composed { } }

fun shadowedIt(it: Modifier, others: List<Other>) = others.forEach { it.composed { } }

fun shadowedByAnonymous(m: Modifier, others: List<Other>) = others.map(fun(m: Other) = m.composed { })

fun shadowedByLoop(m: Modifier, others: List<Other>) {
    for (m in others) m.composed { }
}

class Other {
    fun composed(block: () -> Unit) = block()
}

class ShadowHolder(val m: Modifier) {
    fun shadowedMember(others: List<Other>) = others.map { m: Other -> m.composed { } }

    fun outerThroughLambda(others: List<Other>) = others.map { o -> m.composed { this } }
}

// `{ -> }` takes no parameters, so `it` is the outer one; a loop variable is not in scope in the iterated expression.
fun emptyParameterList(it: Modifier) = run { -> it.composed { this } }

fun loopIterable(m: Modifier) {
    for (m in listOf(m.composed { this })) println(m)
}

// A catch parameter or a `when` subject binding shadows the outer Modifier in its scope; the subject's initializer
// still sees the outer one.
fun Throwable.composed(block: () -> Unit) = block()

fun shadowedInCatch(m: Modifier) {
    try {
        println()
    } catch (m: Exception) {
        m.composed { }
    }
}

fun shadowedByWhenSubject(m: Modifier, other: Other) = when (val m = other) {
    else -> m.composed { }
}

fun typedWhenSubject(x: Any) = when (val m: Modifier = x as Modifier) {
    else -> m.composed { this }
}

fun whenSubjectInitializer(m: Modifier) = when (val m = m.composed { this }) {
    else -> m
}
