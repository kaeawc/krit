package com.example.rules

import dev.jasonpearson.krit.api.Finding
import com.intellij.psi.PsiElement
import org.jetbrains.kotlin.psi.KtFile

/** A finding at [element]'s first character, with its 1-based line and column. */
internal fun findingAt(file: KtFile, element: PsiElement, message: String): Finding {
    val offset = element.textOffset
    val text = file.text
    var line = 1
    var lineStart = 0
    for (i in 0 until offset) {
        if (text[i] == '\n') {
            line++
            lineStart = i + 1
        }
    }
    return Finding(message = message, line = line, column = offset - lineStart + 1)
}
