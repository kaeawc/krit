package com.example.ongoing

import android.app.PendingIntent
import android.content.Context
import androidx.core.app.NotificationCompat
import androidx.wear.ongoing.OngoingActivity

class Workout(private val context: Context) {
    fun start(builder: NotificationCompat.Builder, intent: PendingIntent) {
        OngoingActivity.Builder(context, 1, builder)
            .setTouchIntent(intent)
            .setStaticIcon(R.drawable.ic_ongoing_vector)
            .build()
        val ongoing = OngoingActivity.Builder(context, 2, builder)
        ongoing.setAnimatedIcon(R.drawable.ic_ongoing_bitmap)
        OngoingActivity.Builder(context, 3, builder).apply {
            setStaticIcon(R.drawable.ic_ongoing_stroke)
        }
    }
}
