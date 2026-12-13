package rules

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const (
	seaAppGradle = `plugins {
    id("com.android.application")
}

android {
    namespace = "test.pkg"
    defaultConfig {
        targetSdk = 33
    }
}
`
	seaScheduleManifest = `<manifest xmlns:android="http://schemas.android.com/apk/res/android">
    <uses-permission android:name="android.permission.SCHEDULE_EXACT_ALARM" />
</manifest>
`
	// seaBasic is AlarmDetectorTest.testScheduleExactAlarmBasic: Lint 32.4.1 reports line 7 only.
	seaBasic = `package test.pkg;

import android.app.AlarmManager;
@SuppressWarnings("ClassNameDiffersFromFileName")
class AlarmTest {
    fun test(alarmManager: AlarmManager) {
      alarmManager.setExact(AlarmManager.ELAPSED_REALTIME, 5000, null)

      try {
        alarmManager.setExact(AlarmManager.ELAPSED_REALTIME, 5000, null)
      } catch (e: SecurityException) {}
    }
}
`
)

// seaFindings runs ScheduleExactAlarm over an app module with the given manifest, build script and sources (paths
// relative to app/src/main/java unless they start with "app/" or another module directory), returning
// "path:line:col" entries.
func seaFindings(t *testing.T, gradle, manifest string, sources map[string]string) []string {
	t.Helper()
	files := map[string]string{
		"app/build.gradle.kts":             gradle,
		"app/src/main/AndroidManifest.xml": manifest,
	}
	for rel, body := range sources {
		if !strings.Contains(rel, "/") {
			rel = "app/src/main/java/com/example/" + rel
		}
		files[rel] = body
	}
	var out []string
	for _, f := range workManifestSourceFindings(t, "ScheduleExactAlarm", files) {
		if f.Message != scheduleExactAlarmMessage {
			t.Errorf("message %q", f.Message)
		}
		out = append(out, fmt.Sprintf("%s:%d:%d", filepath.ToSlash(f.File), f.Line, f.Col))
	}
	sort.Strings(out)
	return out
}

func seaExpect(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("want %q, got %q", want, got)
	}
}

func TestScheduleExactAlarmMatchesLintBasic(t *testing.T) {
	got := seaFindings(t, seaAppGradle, seaScheduleManifest, map[string]string{"AlarmTest.kt": seaBasic})
	seaExpect(t, got, "app/src/main/java/com/example/AlarmTest.kt:7:7")
}

func TestScheduleExactAlarmSilencedByCanScheduleExactAlarmsAnywhere(t *testing.T) {
	// AlarmDetectorTest.testScheduleExactAlarmPermissionCheck and ...PermissionCheckCompat: any call of a method named
	// canScheduleExactAlarms, in any file, silences every call.
	checked := `package test.pkg

import android.app.AlarmManager

fun test(alarmManager: AlarmManager) {
    if (alarmManager.canScheduleExactAlarms()) {
        alarmManager.setExact(AlarmManager.ELAPSED_REALTIME, 5000, null)
    }
}
`
	seaExpect(t, seaFindings(t, seaAppGradle, seaScheduleManifest, map[string]string{"Checked.kt": checked}))
	compat := `package test.pkg;

import android.app.AlarmManager;
import androidx.core.app.AlarmManagerCompat;

class Elsewhere {
    boolean ok(AlarmManager am) { return AlarmManagerCompat.canScheduleExactAlarms(am); }
}
`
	seaExpect(t, seaFindings(t, seaAppGradle, seaScheduleManifest, map[string]string{
		"AlarmTest.kt": seaBasic, "Elsewhere.java": compat,
	}))
}

func TestScheduleExactAlarmManifestAndTargetGates(t *testing.T) {
	src := map[string]string{"AlarmTest.kt": seaBasic}
	// AlarmDetectorTest.testScheduleExactAlarmWrongManifest: USE_EXACT_ALARM only.
	useOnly := strings.Replace(seaScheduleManifest, "SCHEDULE_EXACT_ALARM", "USE_EXACT_ALARM", 1)
	seaExpect(t, seaFindings(t, seaAppGradle, useOnly, src))
	// Both permissions: USE_EXACT_ALARM is granted at install, so Lint reports nothing.
	both := strings.Replace(seaScheduleManifest, "</manifest>",
		`    <uses-permission android:name="android.permission.USE_EXACT_ALARM" />
</manifest>`, 1)
	seaExpect(t, seaFindings(t, seaAppGradle, both, src))
	// AlarmDetectorTest.testScheduleExactAlarmWrongVersion: targetSdk 30.
	seaExpect(t, seaFindings(t, strings.Replace(seaAppGradle, "33", "30", 1), seaScheduleManifest, src))
	// targetSdk 31 is the first version Lint checks.
	seaExpect(t, seaFindings(t, strings.Replace(seaAppGradle, "33", "31", 1), seaScheduleManifest, src),
		"app/src/main/java/com/example/AlarmTest.kt:7:7")
	// A library is judged by the app that includes it, which krit cannot see.
	library := strings.Replace(seaAppGradle, "com.android.application", "com.android.library", 1)
	seaExpect(t, seaFindings(t, library, seaScheduleManifest, src))
	// No permission at all.
	seaExpect(t, seaFindings(t, seaAppGradle, `<manifest xmlns:android="http://schemas.android.com/apk/res/android" />
`, src))
	// The permission nested below <application> is not a uses-permission of the manifest.
	nested := `<manifest xmlns:android="http://schemas.android.com/apk/res/android">
    <application>
        <uses-permission android:name="android.permission.SCHEDULE_EXACT_ALARM" />
    </application>
</manifest>
`
	seaExpect(t, seaFindings(t, seaAppGradle, nested, src))
}

func TestScheduleExactAlarmUseExactAlarmInAnyManifestSilences(t *testing.T) {
	lib := `<manifest xmlns:android="http://schemas.android.com/apk/res/android">
    <uses-permission android:name="android.permission.USE_EXACT_ALARM" />
</manifest>
`
	seaExpect(t, seaFindings(t, seaAppGradle, seaScheduleManifest, map[string]string{
		"AlarmTest.kt":                     seaBasic,
		"lib/build.gradle.kts":             `plugins { id("com.android.library") }` + "\n",
		"lib/src/main/AndroidManifest.xml": lib,
	}))
}

func TestScheduleExactAlarmRemovedPermissionSilencesModule(t *testing.T) {
	removed := `<manifest xmlns:android="http://schemas.android.com/apk/res/android"
    xmlns:tools="http://schemas.android.com/tools">
    <uses-permission android:name="android.permission.SCHEDULE_EXACT_ALARM" tools:node="remove" />
</manifest>
`
	seaExpect(t, seaFindings(t, seaAppGradle, seaScheduleManifest, map[string]string{
		"AlarmTest.kt":                        seaBasic,
		"app/src/release/AndroidManifest.xml": removed,
	}))
}

func TestScheduleExactAlarmReportsOnlyInTheAppModule(t *testing.T) {
	seaExpect(t, seaFindings(t, seaAppGradle, seaScheduleManifest, map[string]string{
		"AlarmTest.kt":                                seaBasic,
		"other/build.gradle.kts":                      seaAppGradle,
		"other/src/main/AndroidManifest.xml":          `<manifest xmlns:android="http://schemas.android.com/apk/res/android" />` + "\n",
		"other/src/main/java/com/example/Other.kt":    seaBasic,
		"app/src/test/java/com/example/AlarmTest2.kt": seaBasic,
	}), "app/src/main/java/com/example/AlarmTest.kt:7:7")
}

func TestScheduleExactAlarmKotlinForms(t *testing.T) {
	src := `package test.pkg

import android.annotation.SuppressLint
import android.app.AlarmManager
import android.content.Context

class Forms(private val context: Context, private val field: AlarmManager?) {
    fun all(info: AlarmManager.AlarmClockInfo) {
        field?.setExactAndAllowWhileIdle(AlarmManager.RTC_WAKEUP, 1L, null)
        val fromClass = context.getSystemService(AlarmManager::class.java)
        fromClass.setAlarmClock(info, null)
        val cast = context.getSystemService(Context.ALARM_SERVICE) as AlarmManager
        cast.setExact(AlarmManager.RTC, 1L, "tag", null, null)
        (context.getSystemService(Context.ALARM_SERVICE) as AlarmManager).setExact(AlarmManager.RTC, 1L, null)
        context.getSystemService<AlarmManager>().setExact(AlarmManager.RTC, 1L, null)
    }

    @Throws(SecurityException::class)
    fun declared() {
        field?.setExact(AlarmManager.RTC, 1L, null)
    }

    fun caughtWide() {
        try {
            field?.setExact(AlarmManager.RTC, 1L, null)
        } catch (e: Exception) {
        }
    }

    fun caughtUnknown() {
        try {
            field?.setExact(AlarmManager.RTC, 1L, null)
        } catch (e: com.example.Unresolved) {
        }
    }

    @SuppressLint("ScheduleExactAlarm")
    fun suppressed() {
        field?.setExact(AlarmManager.RTC, 1L, null)
    }

    fun inexact() {
        field?.set(AlarmManager.RTC, 1L, null)
        field?.setExact(AlarmManager.RTC, 1L)
    }
}
`
	got := seaFindings(t, seaAppGradle, seaScheduleManifest, map[string]string{"Forms.kt": src})
	p := "app/src/main/java/com/example/Forms.kt:"
	seaExpect(t, got, p+"11:9", p+"13:9", p+"14:9", p+"15:9", p+"25:13", p+"9:9")
}

func TestScheduleExactAlarmLocalLookalikes(t *testing.T) {
	src := `package test.pkg

import com.example.alarms.AlarmManager

class Scheduler {
    fun setExact(a: Int, b: Long, c: Any?) {}
}

fun test(scheduler: Scheduler, other: AlarmManager, unknown: Any) {
    scheduler.setExact(1, 2L, null)
    other.setExact(1, 2L, null)
    // alarmManager.setExact(AlarmManager.RTC, 1L, null)
    val text = "alarmManager.setExact(1, 2L, null)"
}
`
	seaExpect(t, seaFindings(t, seaAppGradle, seaScheduleManifest, map[string]string{"Lookalike.kt": src}))
}

func TestScheduleExactAlarmJava(t *testing.T) {
	src := `package test.pkg;

import android.app.AlarmManager;
import android.content.Context;

class JavaAlarms {
    void plain(AlarmManager am) {
        am.setExact(AlarmManager.RTC, 1L, null);
    }

    void cast(Context context) {
        ((AlarmManager) context.getSystemService(Context.ALARM_SERVICE)).setExactAndAllowWhileIdle(AlarmManager.RTC, 1L, null);
        AlarmManager fromClass = context.getSystemService(AlarmManager.class);
        fromClass.setAlarmClock(null, null);
    }

    void multiCatch(AlarmManager am) {
        try {
            am.setExact(AlarmManager.RTC, 1L, null);
        } catch (IllegalStateException | SecurityException e) {
        }
    }

    void qualifiedCatch(AlarmManager am) {
        try {
            am.setExact(AlarmManager.RTC, 1L, null);
        } catch (java.lang.SecurityException e) {
        }
    }

    void wideCatch(AlarmManager am) {
        try {
            am.setExact(AlarmManager.RTC, 1L, null);
        } catch (RuntimeException e) {
        }
    }

    void declared(AlarmManager am) throws SecurityException {
        am.setExact(AlarmManager.RTC, 1L, null);
    }

    void lookalike(Scheduler s) {
        s.setExact(AlarmManager.RTC, 1L, null);
    }

    static class Scheduler {
        void setExact(int a, long b, Object c) {}
    }
}
`
	got := seaFindings(t, seaAppGradle, seaScheduleManifest, map[string]string{"JavaAlarms.java": src})
	p := "app/src/main/java/com/example/JavaAlarms.java:"
	seaExpect(t, got, p+"12:9", p+"14:9", p+"33:13", p+"8:9")
}
