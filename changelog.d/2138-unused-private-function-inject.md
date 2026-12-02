### Fixed
- `UnusedPrivateFunction` (Go rule and FIR checker) no longer reports a private `@Inject` method; the DI framework's generated members injector calls it, as `UnusedPrivateProperty` already assumed for `@Inject` properties (#2138).
