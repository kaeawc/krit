### Added
- `ScheduleExactAlarm` ports Android Lint's check of the same ID: an app targeting API 31 or later that declares
  `SCHEDULE_EXACT_ALARM` (and not `USE_EXACT_ALARM`) and schedules an exact alarm on a proven `AlarmManager` without
  calling `canScheduleExactAlarms` anywhere or handling `SecurityException` (#1126).
