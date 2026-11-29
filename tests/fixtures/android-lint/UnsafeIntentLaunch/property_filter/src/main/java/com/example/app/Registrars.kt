package com.example.app

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter

class ProtectedPropertyReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        context.startActivity(intent.getParcelableExtra<Intent>("next"))
    }
}

class CustomPropertyReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        context.startActivity(intent.getParcelableExtra<Intent>("next"))
    }
}

class PassedPropertyReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        context.startActivity(intent.getParcelableExtra<Intent>("next"))
    }
}

// Every use of the private filter is visible, and it holds only protected broadcasts.
class ProtectedRegistrar(private val context: Context) {
    private val filter = IntentFilter(Intent.ACTION_SCREEN_OFF)

    init {
        filter.addAction(Intent.ACTION_SCREEN_ON)
    }

    fun register() {
        context.registerReceiver(ProtectedPropertyReceiver(), filter)
    }
}

// Another member adds an action any app can send.
class CustomRegistrar(private val context: Context) {
    private val filter = IntentFilter(Intent.ACTION_SCREEN_OFF)

    init {
        filter.addAction("com.example.CUSTOM")
    }

    fun register() {
        context.registerReceiver(CustomPropertyReceiver(), filter)
    }
}

// The filter is handed to a function that may add any action.
class PassedRegistrar(private val context: Context) {
    private val filter = IntentFilter(Intent.ACTION_SCREEN_OFF)

    fun register() {
        configure(filter)
        context.registerReceiver(PassedPropertyReceiver(), filter)
    }

    private fun configure(f: IntentFilter) {
        f.addAction("com.example.OTHER")
    }
}
