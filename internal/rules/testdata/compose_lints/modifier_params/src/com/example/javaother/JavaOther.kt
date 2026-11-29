package com.example.javaother

import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

// A Java Function1 in this package does not shadow kotlin.Function0, so the last parameter is a trailing function.
@Composable
fun DefaultFunctionLast(text: String, modifier: Modifier = Modifier, block: Function0<Unit>) {
    Text(text, modifier)
}
