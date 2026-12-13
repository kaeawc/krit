package com.example.auto

import android.annotation.SuppressLint
import android.os.Bundle
import android.support.v4.media.session.MediaSessionCompat

class SessionCallback : MediaSessionCompat.Callback() {
    override fun onPlayFromSearch(query: String?, extras: Bundle?) {
    }
}

// Abstract callbacks are skipped; their subclass implements voice search.
abstract class BaseCallback : MediaSessionCompat.Callback()

class QueueCallback : BaseCallback() {
    override fun onPlayFromSearch(query: String, extras: android.os.Bundle) {
    }
}

sealed class SealedCallback : MediaSessionCompat.Callback()

@SuppressLint("MissingOnPlayFromSearch")
class SuppressedCallback : MediaSessionCompat.Callback()

// A local class that only shares the name.
open class Callback

class LookalikeCallback : Callback()
