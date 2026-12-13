---
title: "AndroidX opt-in markers"
section: "AndroidX Lint ports"
rules:
  - ExperimentalAnnotationRetention
  - WrongRequiresOptIn
  - UnsafeOptInUsageError
  - UnsafeOptInUsageWarning
---

`androidx.annotation:annotation-experimental` 1.6.0, on annotation declarations in production sources:

- `ExperimentalAnnotationRetention` (Kotlin and Java) reports an opt-in marker (an annotation class meta-annotated
  with `kotlin.RequiresOptIn`, `kotlin.Experimental`, `androidx.annotation.RequiresOptIn` or
  `androidx.annotation.experimental.Experimental`) whose retention is not the expected one, at its name: Kotlin
  markers need an explicit `kotlin.annotation.Retention(AnnotationRetention.BINARY)` (the default is `RUNTIME`), Java
  markers the default `CLASS`. As in Lint, a Kotlin `java.lang.annotation.Retention` does not count, and the message
  calls a retention equal to the default "default (`…`)".
- `WrongRequiresOptIn` (Kotlin) reports a Kotlin annotation class marked with `androidx.annotation.RequiresOptIn`,
  whose opt-in policy the Kotlin compiler does not enforce; use `kotlin.RequiresOptIn`.

Annotation names resolve through imports (aliases and star imports), the file's package and Kotlin's default
`kotlin.*` / `kotlin.annotation.*` imports.

- `UnsafeOptInUsageError` and `UnsafeOptInUsageWarning` (Kotlin and Java) report a use of an API marked with an
  opt-in marker declared in the project, by the marker's level, without opting in: a call, constructor call or member
  call (including through a Kotlin file facade such as `ApiKt.fn()` from Java) whose target carries the marker,
  directly or through its class. A member call's receiver type comes from a same-file declaration (a Kotlin or Java
  local, parameter or field) or a class name. An unqualified Kotlin call that binds to a local function, a lambda or
  function parameter, a local or class property, or an enclosing class's companion object is not the marked top-level
  function. A Java type reference to a marked class (a field, local or parameter type, a type argument, a cast) is
  reported too, as Lint does; the class of a construction is reported with the construction, and a qualified type name
  is not checked. A marked top-level function a Kotlin star import brings in (`import com.ex.api.*`, then `marked()`)
  is resolved, unless the file's own package declares a function of that name in any file (#1826).
  The use is accepted when an enclosing declaration (or the file, `@file:OptIn`) is
  annotated with the marker itself or opts in with an annotation the marker accepts: androidx markers need
  `androidx.annotation.OptIn` (a `kotlin.OptIn` does not count, as in Lint), Kotlin markers accept either. As in Lint,
  Kotlin code is only checked against androidx markers, since the Kotlin compiler enforces `kotlin.RequiresOptIn`
  itself; Java code is checked against both. The message is the marker's `message`, or Lint's default. Both run
  once per scan over every source file (markers, marked APIs and uses live in different files). Markers declared in
  libraries (CameraX, Media3, …) are not known, because their class files are not read, and the lint.xml `opt-in`
  option is not read either.
