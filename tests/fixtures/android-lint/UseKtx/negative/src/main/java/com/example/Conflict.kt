package com.example

import android.graphics.Color
import android.net.Uri

private fun toUri(s: String): Uri = Uri.parse(s)

class Conflict {
    fun parse(s: String) = Uri.parse(s)
    fun color() = Color.parseColor("#000000")
}
