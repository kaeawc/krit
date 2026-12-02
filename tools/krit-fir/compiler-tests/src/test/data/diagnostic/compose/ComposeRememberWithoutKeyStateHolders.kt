// RENDER_DIAGNOSTICS_FULL_TEXT
// go-lines: none
// State holders built from an initial value, like mutableStateOf(param): a key
// would reset the holder or restart its animation, so a keyless remember that
// seeds one from a parameter is intended and not reported.
package test

import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember

class MutableTransitionState<T>(initialState: T)

class Animatable<T>(initialValue: T)

class SnapshotStateList<T> {
    fun addAll(items: List<T>) {}
}

@Composable
fun TransitionSeed(startVisible: Boolean): MutableTransitionState<Boolean> {
    val visibility = remember { MutableTransitionState(startVisible) }
    return visibility
}

@Composable
fun AnimatableSeed(start: Float): Animatable<Float> {
    val value = remember { Animatable(start) }
    return value
}

@Composable
fun ListSeed(firstItems: List<String>): SnapshotStateList<String> {
    val items = remember { SnapshotStateList<String>().apply { addAll(firstItems) } }
    return items
}
