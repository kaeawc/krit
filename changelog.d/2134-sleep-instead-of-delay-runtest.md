### Fixed
- `SleepInsteadOfDelay` (Go rule and FIR checker) no longer reports `Thread.sleep` in the `runTest` body or in a function or lambda with a `kotlinx.coroutines.test.TestScope` receiver, where `delay()` runs on virtual time and would not replace a wall-clock wait. A real dispatcher inside the body (`withContext(Dispatchers.IO)`) is still reported (#2134).
