package com.example

import android.widget.TextView
import androidx.fragment.app.Fragment
import androidx.lifecycle.whenStarted
import kotlinx.coroutines.delay

class Other {
    suspend fun first(): String = ""

    fun delay() {}
}

class ReceiverFragment : Fragment() {
    lateinit var label: TextView

    // items.first() is List.first, not Other.first: the try clause makes no suspend call.
    suspend fun listFirst(items: List<String>) {
        lifecycle.whenStarted {
            try {
                items.first()
            } finally {
                label.text = "list"
            }
        }
    }

    // delay(1) is kotlinx.coroutines.delay; Other.delay is another class's member.
    suspend fun realDelay() {
        lifecycle.whenStarted {
            try {
                delay(1)
            } finally {
                label.text = "delay"
            }
        }
    }

    // other.first() is Other's suspend first.
    suspend fun otherFirst(other: Other) {
        lifecycle.whenStarted {
            try {
                other.first()
            } finally {
                label.text = "other"
            }
        }
    }
}
