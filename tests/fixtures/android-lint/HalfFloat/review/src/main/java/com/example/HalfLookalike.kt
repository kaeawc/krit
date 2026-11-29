package com.example

// The project's own HalfFloat, not androidx.annotation's.
annotation class HalfFloat

class HalfLookalike {
    fun take(@HalfFloat h: Short): Int = h + 1

    fun widen(@HalfFloat p: Short) = p + 1
}
