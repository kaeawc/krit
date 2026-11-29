### Fixed
- Receiver-typed checks that read a variable's declared type from source, such as `WebViewApiAvailability`, now see
  the type of a Kotlin `for` loop variable declared without one, and of a Java `for (var x : xs)` variable: the
  element type of the iterable when it is a local, parameter or property declared as a collection (`List<T>`,
  `Set<T>`, `Iterable<T>`, `Sequence<T>`, `Array<out T>`, ...), a Java array, or a Kotlin map's `keys` or `values`.
  `webView.getWebViewClient()` in `for (webView in views)` was missed though Lint reports it (#2034).
