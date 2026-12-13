---
title: "AndroidX Compose animation"
section: "AndroidX Lint ports"
rules:
  - UnusedCrossfadeTargetStateParameter
  - UnusedContentLambdaTargetStateParameter
  - UnusedTargetStateInContentKeyLambda
  - UnusedTransitionTargetStateParameter
  - UnusedSharedTransitionModifierParameter
  - ConstantContentStateKeyInItemsCall
  - DisallowLookaheadAnimationVisualDebug
  - ArcAnimationSpecTypeIssue
---

`androidx.compose.animation:animation-android` and `animation-core-android` 1.13.0 (Kotlin). The unused-parameter
checks share the reference and shadowing rules of the
[Scaffold checks](androidx-compose-material-and-material3.md), and resolve import aliases
(`import androidx.compose.animation.Crossfade as Fade`) as Lint does.

- `UnusedCrossfadeTargetStateParameter` reports an unused parameter of the first lambda passed to `Crossfade`, as
  Lint does: the content lambda, or the `contentKey` lambda of `Transition.Crossfade` when it comes first.
- `UnusedContentLambdaTargetStateParameter` and `UnusedTargetStateInContentKeyLambda` report an unused parameter of
  `AnimatedContent`'s `content` lambda (trailing or `content = { }`) and of its `contentKey = { }` lambda.
- `UnusedTransitionTargetStateParameter` reports an unused state parameter of a `Transition.animate*` call
  (`animateFloat`, `animateDp`, `animateColor`, `animateValue` and the other library extensions) in the trailing or
  `targetValueByState = { }` lambda, and of any one-parameter lambda of a same-file `animate*` extension. The
  receiver must be proven to be an `androidx.compose.animation.core.Transition`: a variable declared as one or
  initialized by `updateTransition`/`rememberTransition`, the receiver of a `Transition` extension (unless a
  `with`/`apply`/`run` lambda in between brings a closer implicit receiver), or
  `AnimatedVisibilityScope.transition` inside an `AnimatedVisibility` or `AnimatedContent` lambda. Lint checks
  every `animate*` call on a resolved `Transition`.
- `UnusedSharedTransitionModifierParameter` reports an unused `Modifier` parameter of a `SharedTransitionScope { }`
  content lambda (trailing, `content = { }`, or the positional `SharedTransitionScope({ })`). Lint's quick fix, which moves the Modifier onto the single top-level layout composable, is not
  ported.
- `ConstantContentStateKeyInItemsCall` reports `rememberSharedContentState(key)` with a constant key (literals, `+`,
  same-file constants and local `val`s, as UAST's `evaluate()` folds them; a `var` or a string template with a
  variable is not constant) passed to `sharedElement` or
  `sharedBounds`, inside a composable call, inside a LazyList `items` or `itemsIndexed` call from an androidx
  foundation package (Compose, TV or Wear). As in Lint, each step is the nearest call that has the previous one in
  its arguments or lambda, so a call further along the Modifier chain (`Modifier.sharedElement(…).then(…)`) is not
  a step, and `Box(Modifier.sharedElement(…)) { }` counts as one `Box` call with or without its trailing lambda. The
  standalone Lint CLI reports no call of material's `Card`, which krit treats as the composable it is. The composable must be a same-file `@Composable` function or an upper-case function imported from
  `androidx.compose`.
- `DisallowLookaheadAnimationVisualDebug` reports `LookaheadAnimationVisualDebugging { }` and
  `CustomizedLookaheadAnimationVisualDebugging { }` in production sources (not tests, as in Lint). The quick fix that
  unwraps the content is not ported.
- `ArcAnimationSpecTypeIssue` reports `ArcAnimationSpec<T>()` with an explicit type argument other than `Offset`,
  `IntOffset` or `DpOffset`, at the constructor name, in production sources. A same-file `typealias` is expanded, as
  Lint's `canonicalText` does (`typealias Pos = Offset` is not reported). An inferred type argument is not
  checked, as in Lint.
