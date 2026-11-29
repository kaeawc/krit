package com.example

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.ExperimentalSharedTransitionApi
import androidx.compose.animation.SharedTransitionLayout
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

// #1840: same-file qualified constants fold, a val read through a var does not, and a local in a sibling lambda does
// not hide a top-level constant.
object Keys {
    const val K = "k"
}

class Holder {
    companion object {
        const val C = "c"
    }
}

const val TOP = "top"

@OptIn(ExperimentalSharedTransitionApi::class)
@Composable
fun Followups(names: List<String>, visible: Boolean) {
    SharedTransitionLayout {
        AnimatedVisibility(visible) {
            LazyColumn {
                items(names) { name ->
                    Box(Modifier.sharedElement(rememberSharedContentState(Keys.K), this@AnimatedVisibility))
                    Box(Modifier.sharedElement(rememberSharedContentState(Holder.C), this@AnimatedVisibility))
                    Box(Modifier.sharedElement(rememberSharedContentState(Keys.K + name), this@AnimatedVisibility))
                    Box(Modifier.sharedElement(rememberSharedContentState(Keys.K + "x"), this@AnimatedVisibility))
                    var m = "m"
                    val k = m
                    Box(Modifier.sharedElement(rememberSharedContentState(k), this@AnimatedVisibility))
                }
                items(names) { name ->
                    val TOP = name
                    Box(Modifier.sharedElement(rememberSharedContentState(TOP), this@AnimatedVisibility))
                }
                items(names) { name ->
                    Box(Modifier.sharedElement(rememberSharedContentState(TOP), this@AnimatedVisibility))
                }
            }
        }
    }
}

class RuntimeKey(val K: String)

fun key2(): String = "k2"

// #2103 review: a val aliasing a same-file qualified constant folds as the constant does; a local `Keys`, even one
// reassigned, shadows the object, so `Keys.K` is not that constant.
@OptIn(ExperimentalSharedTransitionApi::class)
@Composable
fun QualifiedAliases(names: List<String>, visible: Boolean) {
    SharedTransitionLayout {
        AnimatedVisibility(visible) {
            LazyColumn {
                items(names) { name ->
                    val key = Keys.K
                    val companionKey = Holder.C
                    val suffixed = key + "x"
                    Box(Modifier.sharedElement(rememberSharedContentState(key), this@AnimatedVisibility))
                    Box(Modifier.sharedElement(rememberSharedContentState(companionKey), this@AnimatedVisibility))
                    Box(Modifier.sharedElement(rememberSharedContentState(suffixed), this@AnimatedVisibility))
                }
                items(names) { name ->
                    var Keys = RuntimeKey(name)
                    Keys = RuntimeKey(name + "!")
                    Box(Modifier.sharedElement(rememberSharedContentState(Keys.K), this@AnimatedVisibility))
                }
                items(names) { name ->
                    val Holder = RuntimeKey(name)
                    Box(Modifier.sharedElement(rememberSharedContentState(Holder.K), this@AnimatedVisibility))
                }
                items(names) { name ->
                    // Lint follows one local to its initializer, not a local that initializer names.
                    val a = TOP
                    val b = a + "x"
                    val c = TOP + "x"
                    val d = a
                    val e = key2()
                    val q = Keys.K
                    val f = q + "x"
                    val g = Keys.K + "x"
                    Box(Modifier.sharedElement(rememberSharedContentState(a), this@AnimatedVisibility))
                    Box(Modifier.sharedElement(rememberSharedContentState(b), this@AnimatedVisibility))
                    Box(Modifier.sharedElement(rememberSharedContentState(c), this@AnimatedVisibility))
                    Box(Modifier.sharedElement(rememberSharedContentState(d), this@AnimatedVisibility))
                    Box(Modifier.sharedElement(rememberSharedContentState(e), this@AnimatedVisibility))
                    Box(Modifier.sharedElement(rememberSharedContentState(f), this@AnimatedVisibility))
                    Box(Modifier.sharedElement(rememberSharedContentState(g), this@AnimatedVisibility))
                    Box(Modifier.sharedElement(rememberSharedContentState(a + "y"), this@AnimatedVisibility))
                }
            }
        }
    }
}

// #2112 review: a primary-constructor property named like the object shadows it in the class body; a plain
// constructor parameter does in property initializers, not in member functions.
class PropertyScreen(val Keys: RuntimeKey) {
    @OptIn(ExperimentalSharedTransitionApi::class)
    @Composable
    fun Member(names: List<String>, visible: Boolean) {
        SharedTransitionLayout {
            AnimatedVisibility(visible) {
                LazyColumn {
                    items(names) { name ->
                        Box(Modifier.sharedElement(rememberSharedContentState(Keys.K), this@AnimatedVisibility))
                    }
                }
            }
        }
    }
}

class ParameterScreen(Keys: RuntimeKey) {
    @OptIn(ExperimentalSharedTransitionApi::class)
    val initialized: @Composable (List<String>, Boolean) -> Unit = { names, visible ->
        SharedTransitionLayout {
            AnimatedVisibility(visible) {
                LazyColumn {
                    items(names) { name ->
                        Box(Modifier.sharedElement(rememberSharedContentState(Keys.K), this@AnimatedVisibility))
                    }
                }
            }
        }
    }

    @OptIn(ExperimentalSharedTransitionApi::class)
    @Composable
    fun Member(names: List<String>, visible: Boolean) {
        SharedTransitionLayout {
            AnimatedVisibility(visible) {
                LazyColumn {
                    items(names) { name ->
                        Box(Modifier.sharedElement(rememberSharedContentState(Keys.K), this@AnimatedVisibility))
                    }
                }
            }
        }
    }
}
