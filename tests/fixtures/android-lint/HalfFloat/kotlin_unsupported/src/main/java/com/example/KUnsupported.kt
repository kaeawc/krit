package com.example

import android.util.Half
import androidx.annotation.HalfFloat

// Lint reports these through Kotlin UAST types that krit does not model from source.
class KUnsupported {
    fun take(@HalfFloat h: Short) {}

    fun shapes(@HalfFloat param: Short, plain: Short, flag: Boolean) {
        var c: Short = 0
        c = Half.toHalf(1f)
        val e = if (flag) param else plain
        val l = listOf(param)
        println(param)
        run { param }
    }
}
