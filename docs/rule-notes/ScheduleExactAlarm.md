`ScheduleExactAlarm` ports Android Lint 32.4.1's check of the same ID (`AlarmDetector`), so `@SuppressLint`,
`tools:ignore`, `lint.xml` severities and Lint baseline entries carry over. It runs once per scan with every manifest
and Kotlin or Java source file, and reports a call of `AlarmManager.setExact`, `setExactAndAllowWhileIdle` or
`setAlarmClock` (the public methods the platform annotates with `@RequiresPermission(SCHEDULE_EXACT_ALARM)`) when all
of these hold:

- The call is in the main sources of an application module whose manifest declares
  `android.permission.SCHEDULE_EXACT_ALARM` as a top-level `<uses-permission>`, and the module's build script proves a
  literal `targetSdk` of 31 or higher. Library modules are skipped: Lint judges them by the app that includes them.
- No manifest of the scan declares `android.permission.USE_EXACT_ALARM`, and no manifest of the module removes
  `SCHEDULE_EXACT_ALARM` with `tools:node="remove"`.
- No Kotlin or Java file of the scan, test sources included, references a member named `canScheduleExactAlarms`.
  Like Lint, any such reference (`AlarmManagerCompat.canScheduleExactAlarms` or a project helper of that name)
  silences every call.
- No enclosing `try` catches `SecurityException`, and no enclosing function declares it with Java `throws` or Kotlin
  `@Throws`. As in Lint, a catch of a wider type such as `Exception` or `RuntimeException` does not count, while a type
  Lint might fail to resolve does.

The receiver must be proven an `android.app.AlarmManager`: a name declared with that type or initialized from one, a
cast to it, or a `getSystemService` call naming the class. A receiver krit cannot type, a call inside
`with(alarmManager) { ... }`, a method reference, `AlarmManagerCompat.setExact` and a call in a library module are
known false negatives.
