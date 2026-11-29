package com.example.javashadow

import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

// Same-package Java classes shadow the default-imported kotlin.Function0 and kotlin.Comparator, so these last
// parameters are not trailing functions (#1821).
@Composable
fun JavaShadowedFunctionLast(text: String, modifier: Modifier = Modifier, block: Function0<Unit>) {
    Text(text, modifier)
}

@Composable
fun JavaShadowedComparatorLast(text: String, modifier: Modifier = Modifier, cmp: Comparator<String>) {
    Text(text, modifier)
}

@Composable
fun JavaShadowedRunnableLast(text: String, modifier: Modifier = Modifier, task: Runnable) {
    Text(text, modifier)
}
