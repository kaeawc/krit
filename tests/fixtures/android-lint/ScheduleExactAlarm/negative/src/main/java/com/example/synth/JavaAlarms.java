package com.example.synth;

import android.app.AlarmManager;
import android.app.PendingIntent;

class JavaAlarms {
    void clock(AlarmManager alarmManager, AlarmManager.AlarmClockInfo info, PendingIntent operation) {
        alarmManager.setAlarmClock(info, operation);
    }

    void declared(AlarmManager alarmManager, PendingIntent operation) throws SecurityException {
        alarmManager.setExact(AlarmManager.RTC_WAKEUP, 0L, operation);
    }
}
