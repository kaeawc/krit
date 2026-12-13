package com.example.auto

import android.support.v4.media.session.MediaSessionCompat

class SessionCallback : MediaSessionCompat.Callback() {
    override fun onPlay() {
    }
}

// Extends the callback through a project class.
class QueueCallback : BaseCallback() {
    override fun onPause() {
    }
}

abstract class BaseCallback : MediaSessionCompat.Callback()

object SharedCallback : MediaSessionCompat.Callback() {
    // Wrong parameter types: not the voice search callback.
    fun onPlayFromSearch(query: String) {
    }
}
