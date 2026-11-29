package com.example

import android.widget.TextView
import androidx.fragment.app.Fragment
import androidx.lifecycle.whenStarted
import kotlinx.coroutines.delay

class Worker

suspend fun Worker.first(): Int = 1

class LabelledFragment : Fragment() {
    lateinit var label: TextView

    suspend fun pause() = delay(1)

    // this@LabelledFragment.pause() is the fragment's suspend pause.
    suspend fun labelledThis() {
        lifecycle.whenStarted {
            try {
                this@LabelledFragment.pause()
            } finally {
                label.text = "paused"
            }
        }
    }

    // items.first() is List.first, not the Worker extension.
    suspend fun listFirst(items: List<String>) {
        lifecycle.whenStarted {
            try {
                items.first()
            } finally {
                label.text = "list"
            }
        }
    }

    // worker.first() is the suspend Worker extension.
    suspend fun workerFirst(worker: Worker) {
        lifecycle.whenStarted {
            try {
                worker.first()
            } finally {
                label.text = "worker"
            }
        }
    }
}
