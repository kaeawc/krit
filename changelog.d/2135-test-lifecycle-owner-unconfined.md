### Fixed
- `TestLifecycleOwnerInCoroutine` no longer reports a `currentState` assignment on an owner declared in the same file as `TestLifecycleOwner(..., coroutineDispatcher = UnconfinedTestDispatcher(...))` or `Dispatchers.Unconfined`: its setter runs inline and cannot hang (#2135).
