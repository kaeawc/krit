---
title: "Android Lint Performance Checks (AnimatorKeep)"
section: "Android Lint ports"
rules:
  - AnimatorKeep
  - UseRequireInsteadOfGet
  - UseGetLayoutInflater
  - DialogFragmentCallbacksDetector
  - DetachAndAttachSameFragment
  - IdleBatteryChargingConstraints
  - InvalidPeriodicWorkRequestInterval
  - PeriodicWorkRequestLessThan15Min
  - BadPeriodicWorkRequestEnqueue
  - UseRxSetProgress2
  - BadConfigurationProvider
  - SpecifyJobSchedulerIdRange
  - WorkerHasAPublicModifier
  - RemoveWorkManagerInitializer
  - SpecifyForegroundServiceType
---

`AnimatorKeep` (opt-in) follows an `ObjectAnimator` factory call to the property setter it reaches by reflection:

- **Target class:** the first argument's class, from `this`, a constructor call, or a variable declared or
  constructed as a class of the project.
- **Property name:** a string literal or constant.
- **Expected type:** the factory's value type (`ofInt`/`ofArgb` int, `ofFloat` float, `ofMultiInt`/`ofMultiFloat`
  arrays, `ofObject` by its evaluator).
- **`ofPropertyValuesHolder`:** each `PropertyValuesHolder.ofX` holder is followed the same way.

The setter is `setX` with one parameter of the expected type, in the class or a source superclass. A Kotlin `var x`
compiles to that setter.

It reports the setter's name once when the setter:

- is in the project's sources (library setters such as `View.setAlpha` are kept);
- is not static;
- has no `@Keep` (androidx or support) on itself or an enclosing class.

As in Lint, a Kotlin property needs `@set:Keep`: a plain `@Keep` annotates the property, not its setter.

Lint checks only modules that shrink, so krit stays quiet in a Gradle project whose build scripts never set
`minifyEnabled true`. ProGuard/R8 keep rules, which Lint also accepts, and the MotionLayout `CustomAttribute` half of
the detector (it needs source and resources together) are not covered.

`androidx.fragment` 1.9.1 API misuse checks (Kotlin and Java):

- `UseRequireInsteadOfGet` reports a Fragment's `arguments`, `context`, `activity`, `fragmentManager`, `host`,
  `parentFragment` or `view` (or the `getX()` call) asserted with `!!`, or passed alone to `checkNotNull` or
  `requireNonNull`, and names the `requireX()` rewrite as Lint does (`this.context!!` becomes
  `this.requireContext()`). Kotlin's `requireNotNull` is not one of Lint's null checks, and a check with a message is
  not rewritten. A local variable that shadows the getter is skipped, as in Lint; krit also skips a shadowing
  parameter, which Lint reports.
- `UseGetLayoutInflater` reports `LayoutInflater.from(x)` in a class whose direct superclass is `DialogFragment`. Lint's
  Kotlin path also asks whether the class extends the unqualified name `DialogFragment`, which never matches, so
  subclasses such as `AppCompatDialogFragment` are not reported in either language.
- `DialogFragmentCallbacksDetector` reports `setOnCancelListener` and `setOnDismissListener` calls inside
  `onCreateDialog` of a class whose first supertype is named `DialogFragment`, matching names as Lint does.
- `DetachAndAttachSameFragment` reports a `beginTransaction()` on a FragmentManager whose transaction, followed through
  call chains and local variables of the function, ends with `detach(f)` and `attach(f)` of the same fragment, at the
  `beginTransaction` name. Fragments are compared by their argument text; Lint compares the resolved declaration.
`androidx.work:work-runtime` 2.12.0 call-site checks (Kotlin and Java), checked against the Lint CLI running that
release's `lint.jar` (`internal/rules/testdata/androidx_work/`):

- `IdleBatteryChargingConstraints` reports `setRequiresCharging(true)` in the same block as `setRequiresDeviceIdle(true)`
  on a `Constraints.Builder` reached from the same variable (or both from a bare constructor chain), once per idle call.
  As in Lint, the walk does not enter call arguments or lambdas passed to calls, and an expression-bodied function has
  no block, so a one-expression builder chain there is not reported.
- `InvalidPeriodicWorkRequestInterval` reports a `PeriodicWorkRequest.Builder` constructor whose repeat interval folds
  below 15 minutes (`TimeUnit` constants convert with truncation; `Duration.ofX`). It follows the detector source: the
  Lint CLI reported no finding at all for this ID against the compiled 2.12.0 classes. As in the detector, a Java
  `int` argument is not evaluated. `PeriodicWorkRequestBuilder<W>(...)` is covered by `PeriodicWorkRequestLessThan15Min`.
- `BadPeriodicWorkRequestEnqueue` reports `WorkManager.enqueue(...)` with a proven `PeriodicWorkRequest` argument or a
  Kotlin `List<out PeriodicWorkRequest>`, at the call. Lint reports the location of `WorkManager.enqueue` in the
  library jar, and its `List<? extends WorkRequest>` match also reports lists of one-time requests; krit does not.
- `UseRxSetProgress2` reports `setProgress(...)` resolved to `androidx.work.RxWorker` (RxJava 2), not the RxJava 3
  `androidx.work.rxjava3.RxWorker` or `CoroutineWorker.setProgress`. When the call is a statement of its own, the fix
  renames it to `setCompletableProgress` (Lint's quick fix); a call whose `Single` result is used is not rewritten.

`androidx.work:work-runtime` 2.12.0 project checks (Kotlin and Java), which, like Lint's `afterCheckRootProject`,
look at every main-source file of the scan:

- `BadConfigurationProvider` reports when a concrete class implements `androidx.work.Configuration.Provider` but no
  concrete `Application` subclass does. Lint reports the whole file of the last `Application` it visited; krit anchors
  that finding at the file's first line.
- `SpecifyJobSchedulerIdRange` reports the first `android.app.job.JobService` subclass (other than WorkManager's
  `SystemJobService`) when nothing calls `setJobSchedulerJobIdRange`. A JobService alone does not mean the project uses
  WorkManager, so krit also needs an `androidx.work` dependency or import, where Lint needs the work `lint.jar` on the
  classpath.
- `WorkerHasAPublicModifier` reports each concrete `ListenableWorker` subclass that does not compile to a public class
  (Kotlin `private` or `protected`, Java without `public`; Kotlin `internal` is public in bytecode, as Lint sees it),
  unless the project calls `setWorkerFactory`.

Class hierarchies are followed through the project's own classes in any file and the androidx.work worker classes
(`Worker`, `CoroutineWorker`, `RxWorker`, `RemoteListenableWorker`), `MultiDexApplication` and `SystemJobService`.
Krit counts any `setJobSchedulerJobIdRange` / `setWorkerFactory` call without proving that its receiver is a
`Configuration.Builder`, so a builder it cannot trace never leads to a report.

`androidx.work:work-runtime` 2.12.0 source-and-manifest checks (Kotlin and Java), run once per scan with every parsed
manifest and source file:

- `RemoveWorkManagerInitializer` reports when a concrete `Application` implements `Configuration.Provider` (on-demand
  initialization) and no manifest removes `androidx.startup.InitializationProvider` or the
  `androidx.work.WorkManagerInitializer` meta-data with `tools:node="remove"`. As in Lint, it reports at the
  `WorkManagerInitializer` meta-data, else the `InitializationProvider`, else `<application>`, here in the
  Application's own module, and `@SuppressLint` on the Application class or `tools:ignore` in the manifest silences it.
- `SpecifyForegroundServiceType` reports a `ForegroundInfo(id, notification, type)` constructor once for each of
  `dataSync`, `mediaPlayback`, `phoneCall`, `location`, `connectedDevice` and `mediaProjection` in the folded `type`
  that no `SystemForegroundService` `<service>` lists in `android:foregroundServiceType`. Types are collected from every
  manifest of the scan.
