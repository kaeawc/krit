### Fixed
- `ViewModelConstructorInComposable` and `RepeatOnLifecycleWrongUsage` follow ViewModel and Fragment/Activity
  ancestry into other project files again, through the type resolver: a ViewModel or base Fragment declared in its
  own file is reported, as Lint does. Each supertype is resolved through its declaring file's imports, so a class
  extending an imported lookalike (`com.mycorp.mvvm.ViewModel`) still is not. The per-file cache re-analyzes the
  file when such a declaration changes (#1778). The AndroidX parity harness now gives resolver-reading rules a
  resolver over the case's files, and the lifecycle case drops its `OtherFile.kt` divergence (#1781).
