### Fixed
- `krit-fir` can load the Compose compiler plugin, which its embeddable build never did. `kritExportModel` resolves the
  plain twin (`org.jetbrains.kotlin:<name>:<version>`) of each embeddable compiler plugin JetBrains also publishes as a
  plain build, from the project's own repositories, and exports it as `compilerPluginClasspathPlain`; a twin that does
  not resolve is skipped with an info log and never fails the build. With `gradle/verification-metadata.xml`, strict
  dependency verification never resolves twins, and lenient verification resolves them only with
  `krit { resolvePlainPluginTwins = true }` or `-Pkrit.resolvePlainPluginTwins=true`. When an embeddable jar fails its load probe, `krit-fir` probes the twin and
  uses it in the jar's place, but only a twin whose Kotlin major.minor matches its embedded compiler. Twins are
  appended to cache and daemon keys; without a twin, keys and requests are unchanged, and `krit-fir` never downloads
  anything (#1725).
