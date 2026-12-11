### Fixed
- `SecretInSource` reports a Gemini API key passed to `GenerativeModel` from a constant declared in another source
  file (`Keys.KEY`, a statically imported `KEY`), as Lint does for files in the project's source folders. The type
  index records each class's string-literal constants (Kotlin `val`s and companion members, Java final and interface
  fields) with their suppressions, and a change to one re-analyzes the files that name the class (#1618).
