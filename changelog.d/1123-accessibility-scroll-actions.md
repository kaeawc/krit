### Added
- `AccessibilityScrollActions`, a port of Android Lint 32.4.1's `AccessibilityViewScrollActionsDetector` (Kotlin and
  Java): a View subclass, not a `ScrollView`, whose `onInitializeAccessibilityNodeInfo` override adds
  `ACTION_SCROLL_FORWARD` or `ACTION_SCROLL_BACKWARD` but none of `ACTION_SCROLL_{UP,DOWN,LEFT,RIGHT}` while it presents
  itself as a scroll view (collection info, a `ScrollView` class name, or a `getAccessibilityClassName` that returns
  one). Findings match the cases of Lint's own detector tests; when krit cannot follow the node info parameter (it
  is passed to a helper, handed to a scope function or shadowed) it reports nothing (#1123).
