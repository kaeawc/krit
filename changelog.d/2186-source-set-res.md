### Fixed
- Resource rules check a module's other non-test source sets (`src/debug/res`, `src/<flavor>/res`) and its
  `res.srcDirs` directories together with `src/main/res`, over the module's merged resources as AGP merges them,
  instead of skipping the source sets or checking a declared directory on its own. A translation kept in a debug or
  declared directory, a nested one such as `src/main/res-screens/home` included, no longer reports `ExtraTranslation`,
  a resource used only from a debug override of a main layout is no longer reported by `UnusedResources`, and
  `UnusedIds` and `InconsistentLayout` see the ids of debug layouts. Where a resource is defined in main and in another
  source set, `UnusedResources` and `UnusedIds` report main's definition, as Lint 32.4.1 does. `InconsistentArrays`
  compares main's arrays with those of each other source set, as Lint does for a debug override, but never two flavors
  with each other, which no variant merges. A directory belongs to the module whose folder holds it, whichever module
  declares it. Cached resource findings key on every directory of the module and on what the rules read beside each:
  its manifest, its assets folder and the build files they read (#2186).
