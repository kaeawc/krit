### Fixed
- `kritCheck` and `kritBaseline` no longer schedule a non-krit project's `default` artifact while they wait for
  upstream models. A project with only `base` and `artifacts { add("default", zipTask) }` had that task scheduled
  by a dry run of a dependent's check; the wait now takes only model files (#2299).
- The `kritDependencyModels` docs said no upstream compile task is added. An upstream export still builds its
  task-built file dependencies, such as a listed jar, and with `exportGenerated = true` it runs its generators
  (#2299).
