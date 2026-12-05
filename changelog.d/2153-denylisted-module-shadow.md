### Fixed
- `DenyListedApi` no longer lets a same-package top-level function or extension that a call cannot see hide a
  deny-listed call: one in a test source set (`src/test`, `src/androidTest`, ...) does not shadow a call in a main
  source set, and, when the rule context names the caller's module and its dependencies, one in a module the caller
  does not depend on does not shadow either. A declaration in the same module, in a module the caller depends on, or
  in a test source set for a test call still shadows (#2153).
