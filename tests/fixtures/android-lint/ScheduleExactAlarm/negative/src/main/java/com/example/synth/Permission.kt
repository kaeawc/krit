package com.example.synth

import android.app.AlarmManager
import android.os.Build

fun mayScheduleExact(alarmManager: AlarmManager): Boolean =
    Build.VERSION.SDK_INT < Build.VERSION_CODES.S || alarmManager.canScheduleExactAlarms()
