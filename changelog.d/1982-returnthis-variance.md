### Fixed
- `ReturnThis` matches an override of a generic `@ReturnThis` method whose parameter uses use-site variance or a
  wildcard bound (`List<out T>`, `Comparator<in T>`, Java `List<? extends T>`), which normalizing the type text had
  fused into one word (#1982).
