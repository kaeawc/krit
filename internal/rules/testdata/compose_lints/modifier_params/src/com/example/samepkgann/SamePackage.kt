package com.example.samepkgann

import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

// Function0 and Function2 carry the same-package FunctionalInterface, so they are plain classes and these last
// parameters are out of order; Comparator spells out java.lang's and stays a trailing function (#2097).
@Composable
fun SamePackageAnnotatedLast(text: String, modifier: Modifier = Modifier, block: Function0<Unit>) {
    Text(text, modifier)
}

@Composable
fun SamePackageAnnotatedKotlinLast(text: String, modifier: Modifier = Modifier, block: Function2<String, Unit>) {
    Text(text, modifier)
}

@Composable
fun QualifiedJavaLangLast(text: String, modifier: Modifier = Modifier, cmp: Comparator<String>) {
    Text(text, modifier)
}
