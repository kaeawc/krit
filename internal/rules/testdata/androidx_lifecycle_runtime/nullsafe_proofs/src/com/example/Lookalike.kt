package com.example

import androidx.lifecycle.MutableLiveData
import com.example.util.error

class Lookalike {
    private val live = MutableLiveData<String>()

    // The imported error() returns a String, so `x ?: error("m")` proves nothing.
    fun importedError(x: String?) {
        x ?: error("m")
        live.value = x
    }
}
