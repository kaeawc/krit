package com.example.lookalike

// Not android.util.Half: its members carry no @HalfFloat.
class Half {
    companion object {
        fun toHalf(f: Float): Short = 0
        const val MAX_VALUE: Short = 0
    }
}

fun use() {
    val a = Half.toHalf(1f) + 1
    val b = Half.MAX_VALUE + 1
}
