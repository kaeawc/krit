---
title: "Android Lint Performance Checks (Gradle)"
section: "Android Lint ports"
rules:
  - ProguardAndroidTxtUsage
  - NotShrinkingResources
  - KaptUsageInsteadOfKsp
  - KaptUsage
  - LifecycleAnnotationProcessorWithJava8
  - NotificationTrampoline
  - LaunchActivityFromNotification
---

Ports of Android Lint 32.4.1's Gradle-scope Performance detectors, under their Lint IDs. Lint reads these from its
Gradle model; krit reads the build script, the version catalog, and the project's AGP version.

- `ProguardAndroidTxtUsage` reports `getDefaultProguardFile(...)` whose argument names `proguard-android.txt`, in an
  app module. It is a warning before AGP 9 and an error from AGP 9 (or when the AGP version is unknown), as the
  Lint command line reports it. The fix switches to `proguard-android-optimize.txt`.
- `NotShrinkingResources` reports, in an app module, `shrinkResources false` (`isShrinkResources = false` in Kotlin
  scripts) in a block whose name matches a block with `minifyEnabled true`. When the script never sets
  `shrinkResources`, it also reports the last `minifyEnabled true`, until AGP 10. Like Lint, blocks are matched by name, so
  `getByName("debug")` and `getByName("release")` count as one block. The fixes set the value to `true` or add the
  missing line.
- `KaptUsageInsteadOfKsp` reports `kapt` dependencies (the `kapt` configuration only, not `kaptTest`) on the
  processors Lint lists as having a KSP version: Glide, Room, Moshi codegen, RxHttp, Kotshi, LINE savedstate,
  EasyAdapter, DeepLinkDispatch, Epoxy and Paris. Version catalog references are resolved. krit's broader `KaptUsage`
  rule stays separate: it also reports the kapt plugin and every other processor.
- `LifecycleAnnotationProcessorWithJava8` reports a dependency on `androidx.lifecycle:lifecycle-compiler` (or
  `android.arch.lifecycle:compiler`) in any configuration when the module compiles Java 8 or later. That comes from
  `sourceCompatibility`, `jvmToolchain`/`JavaLanguageVersion`, or else AGP 4.2 or later, whose default is Java 8. With
  no declaration and no known AGP version, krit does not report, because Lint treats an unknown level as Java 7.

- `NotificationTrampoline` (error) and `LaunchActivityFromNotification` (warning), Kotlin and Java, run once over all
  parsed files. A `setContentIntent`/`setFullScreenIntent`/`addAction` call on a proven
  `androidx.core.app.NotificationCompat.Builder` is followed to its `PendingIntent.getBroadcast`/`getService`. That
  can be direct, the last assignment of a local, or the return of a same-class Java helper. The trace then goes to
  the `Intent(context, X::class.java)` assigned to the local passed in. When `X` is a Java source class whose own
  `onReceive`/`onStartCommand` calls `startActivity`/`startActivities` (lambdas included), the notification call is a
  trampoline. When `X` cannot be found, and the call is not `addAction`, it is `LaunchActivityFromNotification`. Lint's class
  lookup does not find Kotlin classes, so a Kotlin receiver gets `LaunchActivityFromNotification`. Kotlin helper
  functions and qualified calls into other classes are not followed, as in Lint. `android.app.Notification.Builder`
  and the support-library `NotificationCompat` are not checked.
