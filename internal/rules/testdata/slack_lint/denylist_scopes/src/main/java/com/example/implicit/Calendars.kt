package com.example.implicit

import java.util.Calendar

// A lambda that binds no receiver (forEach's `it`) does not stop the outer apply's implicit receiver.
fun write(cal: Calendar, xs: List<Long>) {
    cal.apply { xs.forEach { timeInMillis = it } }
}

fun read(cal: Calendar): Long = cal.run { timeInMillis }

class B

// The inner with's receiver has no set, so set resolves to the outer receiver's Calendar.set.
fun outer(cal: Calendar, b: B) {
    with(cal) { with(b) { set(1, 2) } }
}
