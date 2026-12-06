### Fixed
- A Bazel worker's custom-rule host no longer keeps serving when its classpath record cannot be written. A host found
  by a run is retired before it is sent that run's classpath, and a host started by a run stops when the run ends, so
  a classpath jar rewritten in place is never compiled against its old classes (#2264).
- The custom-rule host's classpath check and record share the content they read, so a classpath directory or a jar
  written in the last 2 s is hashed once per action instead of twice (#2264).
