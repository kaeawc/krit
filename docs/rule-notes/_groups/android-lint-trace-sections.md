---
title: "Android Lint Trace Sections"
section: "Android Lint ports"
rules:
  - UnclosedTrace
---

A port of an Android Lint 32.4.1 check with recorded Lint output under `tests/fixtures/android-lint/UnclosedTrace/`:

- `UnclosedTrace` (warning, Kotlin and Java) reports an `android.os.Trace.beginSection()` (or `traceBegin()`, or
  `androidx.tracing.Trace.beginSection()`) that some path leaves the method from before its matching `endSection()`,
  with the reason Lint gives: the code in between may return early, throw an exception or suspend. krit builds the
  method's control flow graph from source as Lint's `ControlFlowGraph` does (exception edges for calls that can throw,
  `finally` routing, `Trace.isEnabled()` guards taking only their then branch, lambdas passed to calls run in place)
  and runs Lint's depth-first search, normal flow first, so the first problem it meets decides the message. In Kotlin
  every call can throw but a few known-safe ones and same-file functions with simple bodies; in Java only calls of
  same-file methods that declare `throws`, since a library method's throws clause is not visible from source. As in
  Lint, a throw inside a catch clause is followed only through a `finally` block, so `catch (e: Exception) { throw e }`
  with no `finally` is not reported, and a `delay` or `withContext` suspends only when imported from
  `kotlinx.coroutines`.
