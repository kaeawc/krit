package androidx.compose.foundation.text.internal

import androidx.compose.foundation.text.input.TextFieldState

// #1861: only TextFieldState.edit { } runs its lambda on a TextFieldBuffer, and a receiver-less run { } keeps that
// receiver.
class Doc {
    fun edit(block: StringBuilder.() -> Unit) = StringBuilder().block()
}

fun edits(state: TextFieldState, doc: Doc, sb: StringBuilder) {
    state.edit { run { append("x") } }
    state.edit { append("y") }
    val local = TextFieldState()
    local.edit { append("z") }
    doc.edit { append("w") }
    doc.edit { run { append("u") } }
    state.edit { sb.run { append("v") } }
}
