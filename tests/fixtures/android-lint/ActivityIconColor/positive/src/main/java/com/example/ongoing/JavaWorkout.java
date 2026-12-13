package com.example.ongoing;

import android.content.Context;
import androidx.core.app.NotificationCompat;
import androidx.wear.ongoing.OngoingActivity;

class JavaWorkout {
    void start(Context context, NotificationCompat.Builder builder) {
        new OngoingActivity.Builder(context, 4, builder)
                .setAnimatedIcon(R.mipmap.ic_java_bitmap)
                .build();
    }
}
