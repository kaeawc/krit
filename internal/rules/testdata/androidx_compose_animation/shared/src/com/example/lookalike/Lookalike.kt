package com.example.lookalike

import androidx.compose.animation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.*
import androidx.compose.runtime.*
import androidx.compose.ui.*

// #1840: a same-file class named Card is a constructor, not a composable, even with androidx.compose star imports.
class Card(val modifier: Modifier, val title: String)

@OptIn(ExperimentalSharedTransitionApi::class)
@Composable
fun Lookalike(names: List<String>, visible: Boolean) {
    SharedTransitionLayout {
        AnimatedVisibility(visible) {
            LazyColumn {
                items(names) { name ->
                    val card = Card(Modifier.sharedElement(rememberSharedContentState("card"), this@AnimatedVisibility), name)
                    Box(card.modifier)
                    Box(Modifier.sharedElement(rememberSharedContentState("box"), this@AnimatedVisibility))
                }
            }
        }
    }
}
