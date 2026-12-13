---
title: "Android Lint Source and Gradle Checks (adapters, views, handlers)"
section: "Android Lint ports"
rules:
  - RecyclerView
  - FindViewByIdCast
  - RemoteViewLayout
  - DefaultUncaughtExceptionDelegation
  - WrongGradleMethod
---

Ports of Android Lint 32.4.1 checks with recorded Lint output under `tests/fixtures/android-lint/<RuleID>/`:

- `RecyclerView` (error, Kotlin and Java) reports the `position` parameter of an adapter's `onBindViewHolder` when it
  is assigned to a field (directly or through a local, and in Java through `holder.field`) or read inside an anonymous
  or inner class. A compound assignment (`+=`, `-=`, ...) counts as an assignment. Lambdas do not count, as in Lint,
  and neither does a read of a name the inner class declares again (a parameter, destructured ones and Kotlin `catch`
  parameters included, an earlier local, or a Java field).
- `FindViewByIdCast` (warning, Java, autofix) reports an unqualified `findViewById`/`requireViewById` passed to a
  generic method `<T> T m(T)` whose result is dereferenced, which needs a `(View)` cast on Java 8. Known library
  identities (`Objects.requireNonNull`, Guava/AndroidX `checkNotNull`, `Verify.verifyNotNull`) and same-file generic
  methods qualify.
- `RemoteViewLayout` (error, Kotlin and Java) reports `RemoteViews(pkg, R.layout.x)` when any configuration of the
  layout contains views RemoteViews cannot inflate (CheckBox, Switch, RadioButton and RadioGroup are allowed from
  API 31, by the folder's `-vNN` qualifier or the minSdk). The calling module's own layout overrides a library's of
  the same name; another module's layout is read only when the calling module has none, and, as with Lint's
  `LOCAL_DEPENDENCIES` scope, only from a module it depends on through local, non-test project dependencies,
  transitively. Modules and their edges come from the Gradle settings and build scripts, so a caller in a custom
  source directory belongs to the module whose directory holds it. A dependency declared outside the module's build
  script, such as one a convention plugin or `buildSrc` adds, is not followed, so that module's layouts are not read. Without a Gradle module graph, the module is
  guessed from the `src/<set>/` path and every other module's layout counts. Resource directories other than
  `src/main/res` are not indexed, so layouts in custom `res.srcDirs` are not read.
- `DefaultUncaughtExceptionDelegation` (warning, Kotlin and Java) reports `Thread.setDefaultUncaughtExceptionHandler`
  in a module (the directory of the nearest build script) that never calls `getDefaultUncaughtExceptionHandler`.
- `WrongGradleMethod` (error, Groovy and Kotlin DSL) reports a `dependencies` block inside a build type or product
  flavor, naming the `<name>Implementation` configuration to use, and `firebaseAppDistribution` in a `.kts` script
  without its import. These are the patterns Lint checks without a resolved build classpath.
