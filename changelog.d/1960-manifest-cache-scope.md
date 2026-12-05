### Fixed
- The Android findings cache keys each manifest on its own module: its build script and the version catalogs that
  script's aliases resolve through, its res directories and its main manifest. Before, every manifest key held every
  manifest, every module's res and every build script, so editing one module's build script, res or manifest
  re-ran the manifest rules for every module. On a generated 300-module project, a res-only edit now re-runs one
  manifest instead of 301. A catalog edit, or a settings edit that changes which catalogs are imported, still re-runs
  every manifest whose script reads them. With RtlEnabledManifest or ObsoleteSdkIntManifest active, a key also
  covers the enclosing build scripts that the SDK-level lookup reaches. With ExportedPreferenceActivityManifest active (the default), every key
  still covers the whole parsed source set, build scripts included, because that rule reads classes from every
  source file (#1960).
