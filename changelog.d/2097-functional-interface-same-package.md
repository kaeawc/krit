### Fixed
- `ComposeParameterOrder` no longer takes a bare `@FunctionalInterface` for java.lang's when the annotated class's
  package, or a package it star-imports, declares its own `FunctionalInterface`: the class is then a plain type and
  a last parameter of it is reported, as Lint does (#2097).
