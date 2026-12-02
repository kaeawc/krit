### Fixed
- `ComposeRememberWithoutKey` (Go rule and FIR checker) treats `MutableTransitionState`, `Animatable`, `SnapshotStateList` and `SnapshotStateMap` as state seeds, like `mutableStateOf`: a key would reset the holder or restart its animation (#2137).
