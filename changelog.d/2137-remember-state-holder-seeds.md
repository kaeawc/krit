### Fixed
- `ComposeRememberWithoutKey` (Go rule and FIR checker) treats `MutableTransitionState`, `Animatable`, `SnapshotStateList`, `SnapshotStateMap`, `TextFieldState` and `LazyListState` as state seeds, like `mutableStateOf`: a key would reset the holder or restart its animation (#2137).
