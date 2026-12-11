---
title: "AndroidX Activity Compose"
section: "AndroidX Lint ports"
rules:
  - LaunchDuringComposition
  - NoCollectCallFound
  - ContextCastToActivity
---

`androidx.activity:activity-compose` 1.13.0 (Kotlin). Callees resolve through import aliases as in Lint:

- `LaunchDuringComposition` reports `launcher.launch(input, options)` within composition (see the Compose runtime
  ports in [AndroidX Library Lint Checks](androidx-library-lint-checks.md) for what counts), where `launcher` is proven to be a
  `ManagedActivityResultLauncher`: declared as one or initialized by `rememberLauncherForActivityResult`. As in Lint,
  only the two-argument `launch` is `ManagedActivityResultLauncher`'s own method; `launch(input)` resolves to
  `ActivityResultLauncher` in `androidx.activity.result` and is not reported.
- `NoCollectCallFound` reports a `PredictiveBackHandler` `onBack` lambda (trailing, named or the second positional
  argument) whose progress parameter is unused (at the
  parameter, or at the lambda for an unused `it`), or in which no name is `collect`, `collectLatest` or
  `collectIndexed`. Like Lint, the second case is reported at the lambda's first name reference with the message
  "You must call collect() on Flow null".
- `ContextCastToActivity` reports `LocalContext.current as Activity` (or `as?`), with `LocalContext` from
  `androidx.compose.ui.platform`, at the cast. The type counts as an Activity when it is `android.app.Activity`,
  `ComponentActivity`, `FragmentActivity`, `AppCompatActivity`, a same-file subclass of one, or any other class whose
  name ends in `Activity`. As in Lint, `(LocalContext.current) as Activity` and a variable holding
  `LocalContext.current` are not reported.
