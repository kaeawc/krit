### Fixed

- The Gradle plugin's model export now includes every source set of a variant with two or more flavor dimensions (`src/full`, `src/demo` and `src/fullDemo` for `fullDemoDebug`, and their `test`/`androidTest` sets), reading the variant's flavors from AGP's Variant API or splitting its name with the declared flavors. A flavor whose name ends in a known build type no longer excludes its variant from the requested build type (#2340).
