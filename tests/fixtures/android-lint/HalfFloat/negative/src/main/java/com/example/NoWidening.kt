package com.example

import android.util.Half
import androidx.annotation.HalfFloat

class NoWidening {
    @HalfFloat
    val top: Short = Half.toHalf(1f)

    fun take(@HalfFloat h: Short): Boolean = true

    fun idK(h: Short): Short = h

    fun uses(@HalfFloat param: Short, plain: Short) {
        Half.toHalf(1f)
        val a = Half.isNaN(param)
        val b = Half.valueOf(param)
        val c = Half(param)
        val d = param == plain
        val e = param > plain
        val f = param as Short
        val g = param.toByte()
        val h = Half.toHalf(1f) == plain
        val i = take(param)
        val j = idK(plain) + 1
        val k = plain + 1
    }

    // A lambda parameter hides the annotated one.
    fun shadowed(@HalfFloat param: Short, values: List<Short>) {
        values.forEach { param -> println(param + 1) }
    }
}
