### Fixed

- Resource rules now scan the res directories a module build script names with `res.srcDirs` (`=`, `+=`, call and `srcDir` forms, in `sourceSets` blocks, `getByName`/`named` blocks or on `sourceSets.<name>`), and the `res/` beside a flat (Eclipse ADT) `AndroidManifest.xml`; they were skipped before (#2099).
