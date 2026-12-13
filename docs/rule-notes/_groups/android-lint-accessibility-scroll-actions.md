---
title: "Android Lint Accessibility Scroll Actions"
section: "Android Lint ports"
rules:
  - AccessibilityScrollActions
---

A port of an Android Lint 32.4.1 check, with project fixtures under
`tests/fixtures/android-lint/AccessibilityScrollActions/` and unit tests built from the cases of Lint's own
`AccessibilityViewScrollActionsDetectorTest`:

- `AccessibilityScrollActions` (warning, Kotlin and Java) reports an `onInitializeAccessibilityNodeInfo` override of a
  `View` subclass that is not a `ScrollView`, when the method adds `ACTION_SCROLL_FORWARD` or `ACTION_SCROLL_BACKWARD`
  (the `AccessibilityAction` fields or the deprecated int constants) and none of `ACTION_SCROLL_{UP,DOWN,LEFT,RIGHT}`,
  and the view behaves like a scroll view: the method sets non-literal collection info, sets a class name that
  contains "ScrollView" or `ScrollView`'s class literal, or the class's `getAccessibilityClassName` override only
  returns such a name. As in Lint, a literal argument to `setClassName` or `setCollectionInfo` is taken for `null`,
  which in Java includes string literals, and passing the node info to the super method does not count as an
  escape. Lint follows the parameter through aliases and scope functions; krit reports nothing when the parameter
  is used other than as a call receiver or the super call's argument, or a declaration shadows it, and a class name
  built from constants declared in other files is not evaluated.
