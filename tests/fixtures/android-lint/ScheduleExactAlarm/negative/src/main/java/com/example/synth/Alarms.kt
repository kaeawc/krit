package com.example.synth

import android.annotation.SuppressLint
import android.app.AlarmManager
import android.app.PendingIntent
import android.content.Context

class Alarms(private val context: Context, private val operation: PendingIntent) {
    private val alarmManager = context.getSystemService(Context.ALARM_SERVICE) as AlarmManager

    fun schedule(triggerAt: Long) {
        alarmManager.setExact(AlarmManager.RTC_WAKEUP, triggerAt, operation)
        alarmManager.setExactAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, triggerAt, operation)
    }

    fun handled(triggerAt: Long) {
        try {
            alarmManager.setExact(AlarmManager.RTC_WAKEUP, triggerAt, operation)
        } catch (e: SecurityException) {
            alarmManager.set(AlarmManager.RTC_WAKEUP, triggerAt, operation)
        }
    }

    @SuppressLint("ScheduleExactAlarm")
    fun suppressed(triggerAt: Long) {
        alarmManager.setExact(AlarmManager.RTC_WAKEUP, triggerAt, operation)
    }
}
