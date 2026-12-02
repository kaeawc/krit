### Added
- `DuplicateIncludedIdsResource` takes an `includeIdReplacesRoot` option (off by default, so findings still match Lint). When on, an `<include>` that sets its own `android:id` hides the included layout's root id, as the inflater does, so two included layouts sharing a root id no longer collide; duplicates among their children are still reported (#2139).
