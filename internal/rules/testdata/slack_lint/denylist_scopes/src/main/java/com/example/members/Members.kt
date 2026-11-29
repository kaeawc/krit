package com.example.members

import android.content.Context
import android.view.View
import java.util.Calendar

// An enclosing class's member ranks below a closer implicit receiver.
class Foo {
    fun set(a: Int, b: Int) {}

    fun f(cal: Calendar) {
        cal.apply { set(1, 2) }
    }

    fun g() {
        set(1, 2)
    }
}

class Outer {
    fun setOnClickListener(x: Any?) {}

    inner class In(c: Context) : View(c) {
        init {
            setOnClickListener(null)
        }
    }
}

// An extension function's receiver is an implicit receiver too.
fun View.clear() {
    setOnClickListener(null)
}
