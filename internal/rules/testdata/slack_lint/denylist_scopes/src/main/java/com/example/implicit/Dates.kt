package com.example.implicit

import java.util.Date

// A property read through an extension function's receiver: `time` is Date.getTime().
fun Date.millis(): Long = time

class Holder(val time: Long)

// A nested class is not the extension receiver's body; a lookalike receiver's property is not listed.
fun Date.lookalike(h: Holder): Long = h.run { time }
