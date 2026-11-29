package com.example.javafunctional

import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

// Same-package classes annotated @FunctionalInterface shadow kotlin.Function0, kotlin.Comparator and
// kotlin.Function2 but are still functional interfaces to Lint, so these last parameters are trailing functions.
@Composable
fun JavaFunctionalFunctionLast(text: String, modifier: Modifier = Modifier, block: Function0<Unit>) {
    Text(text, modifier)
}

@Composable
fun JavaFunctionalComparatorLast(text: String, modifier: Modifier = Modifier, cmp: Comparator<String>) {
    Text(text, modifier)
}

@Composable
fun KotlinFunctionalLast(text: String, modifier: Modifier = Modifier, block: Function2<String, Unit>) {
    Text(text, modifier)
}
