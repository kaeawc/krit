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
