package com.example.ongoing

import android.annotation.SuppressLint
import android.content.Context
import androidx.core.app.NotificationCompat
import androidx.wear.ongoing.OngoingActivity

// A local lookalike: not androidx.wear.ongoing.OngoingActivity.Builder.
class Builder {
    fun setStaticIcon(id: Int): Builder = this
}

class Workout(private val context: Context) {
    fun start(builder: NotificationCompat.Builder) {
        OngoingActivity.Builder(context, 1, builder)
            .setStaticIcon(R.drawable.ic_ongoing_white_vector)
            .setAnimatedIcon(R.drawable.ic_ongoing_white)
            .build()
        Builder().setStaticIcon(R.drawable.ic_lookalike)
        builder.setSmallIcon(R.drawable.ic_lookalike)
    }

    @SuppressLint("ActivityIconColor")
    fun suppressed(builder: NotificationCompat.Builder) {
        OngoingActivity.Builder(context, 2, builder).setStaticIcon(R.drawable.ic_suppressed)
    }

    fun ignoredInXml(builder: NotificationCompat.Builder) {
        OngoingActivity.Builder(context, 3, builder).setStaticIcon(R.drawable.ic_ignored_vector)
    }
}
