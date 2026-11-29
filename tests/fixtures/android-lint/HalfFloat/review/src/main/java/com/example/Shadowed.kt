package com.example.shadowed

import androidx.annotation.HalfFloat

class Shadowed {
    fun shadowed(@HalfFloat param: Short) {
        val param: Short = 1
        val a = param + 1
    }

    fun lambda(@HalfFloat param: Short) {
        run {
            val param: Short = 2
            val b = param + 1
        }
    }
}
