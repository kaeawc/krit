package com.example

import android.util.Half
import androidx.annotation.HalfFloat

class KHalf {
    @HalfFloat
    val prop: Short = Half.toHalf(2f)

    @HalfFloat
    fun make(): Short = Half.toHalf(1.5f)

    fun id(@HalfFloat h: Short): Short = h
    fun toI(@HalfFloat h: Short): Int = h.toInt()
    fun take(@HalfFloat h: Short) {}

    fun arithmetic(@HalfFloat param: Short, plain: Short) {
        val a = Half.toHalf(1.5f) + 1
        val b = 1 + Half.toHalf(1f)
        val c = Half.toHalf(1f) / 2f
        val d = param + 1
        val e = param * plain
        val f = -param
        val g = "x" + param
        val h = "v=$param"
        val i = make() * 2
        val j = prop + prop
        val k = Half.MAX_VALUE + 1
        val l = "a" + Half.MAX_VALUE
        val m = id(param) + 1
    }

    fun conversions(@HalfFloat param: Short) {
        val a = param.toInt()
        val b = param.toLong()
        val c = param.toFloat()
        val d = param.toDouble()
        val e = param.toChar()
        val f = param.hashCode()
        val g = param.compareTo(1)
        val h = param.toString()
        val i = Half.toHalf(1f).toFloat()
    }

    fun calls(@HalfFloat param: Short, plain: Short) {
        val a = Half.toFloat(Half.toHalf(1.5f))
        val b = Half.compare(param, plain)
        val c = toI(param)
        take(plain)
        take(h = param)
        take(Half.MAX_VALUE)
        take((plain + 1).toShort())
        if (Half.isNaN(param)) take(param)
    }

    fun resources() {
        take(R.string.app_name)
        Half.toFloat(R.color.c)
    }

    @HalfFloat
    fun ret(@HalfFloat p: Short): Short {
        return p
    }

    fun retInt(@HalfFloat p: Short): Int {
        return p + 0
    }

    fun expr(@HalfFloat p: Short) = p + 1
}
