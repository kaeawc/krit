### Added
- FIR on an unbuilt Android checkout: when a module's main R jar (the one the Gradle model lists for its main
  source set) is missing, a FIR scan synthesizes the module's `R` class from its `res/` directories (non-final `int`
  fields, `styleable` arrays and indices) as a Java source root under `~/.krit/rstubs` (`$KRIT_HOME/rstubs` when
  `KRIT_HOME` is set), so files that reference `R` are FIR-checked instead of gated with `Unresolved reference`. A
  module whose main R jar exists gets no stub, even when its unit-test R jar is missing, so a built checkout keeps
  its real R. Only the scanned modules and their project dependencies are stubbed. androidTest source sets get no
  stub. R classes are non-transitive by default, as in AGP 8: a stub holds only its module's resources, and a
  dependency's resolve through the dependency's own `R`. With `android.nonTransitiveRClass=false` in
  `gradle.properties`, a stub also holds its project dependencies' resources. The namespace comes from the module's
  build script or manifest. When stubs are used, the scan prints one line without `-v`,
  `krit: R jar missing for N projects; using R classes synthesized from res/ (build the project for exact R)`, where
  N counts the stubbed modules, and their R jars no longer count as missing classpath entries. Each module keeps one
  stub directory; a superseded one is deleted once it is an hour old, and a module's directory once it is
  unused for 30 days (#2131).
