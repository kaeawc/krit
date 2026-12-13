package com.example.negative

import com.example.lifecycle.TrackedScreen

class TidyScreen : TrackedScreen() {
    override fun onDestroy() {}
}

// Declares onDestroy but extends nothing: not the rule's concern.
class Unrelated {
    fun onDestroy() {}
}
