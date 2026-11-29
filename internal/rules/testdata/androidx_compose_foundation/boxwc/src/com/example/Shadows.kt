package com.example

import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.material.Text
import androidx.compose.runtime.Composable

// #1861: names a declaration introduces, a lambda parameter that shadows a scope property and a call of a same-named
// local function are not reads of the scope. Any `this`, even `this@Outer`, counts as one.
class Outer {
    @Composable
    fun Labelled() {
        BoxWithConstraints { println(this@Outer) }
        BoxWithConstraints { println(this@BoxWithConstraints) }
    }
}

@Composable
fun Shadows() {
    BoxWithConstraints { val maxWidth = 3; println(maxWidth) }
    BoxWithConstraints { listOf(1).map { maxWidth -> maxWidth } }
    BoxWithConstraints { listOf(1).map { maxWidth -> maxWidth + minWidth.value.toInt() } }
    BoxWithConstraints { fun maxHeight() = 1; println(maxHeight()) }
    BoxWithConstraints { listOf(1).map { it + maxHeight.value.toInt() } }
    BoxWithConstraints { Text("$maxWidth") }
}
