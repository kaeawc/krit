package com.example

import android.graphics.Rect
import androidx.compose.animation.core.Animatable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.offset
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp

// #1861: a receiver reached through a same-file class member resolves to that member's type.
class Holder(val rect: Rect)

class ModifierHolder(val modifier: Modifier)

class Self(val rect: Rect) {
    @Composable
    fun Draw() {
        val a = remember { Animatable(0f) }
        this.rect.offset(a.value.toInt(), 0)
    }
}

@Composable
fun Holders(h: Holder, m: ModifierHolder) {
    val a = remember { Animatable(0f) }
    h.rect.offset(a.value.toInt(), 0)
    (h.rect).offset(a.value.toInt(), 0)
    Box(m.modifier.offset(a.value.dp, 0.dp))
}
