### Changed
- LSP go-to-definition, hover, references and rename that match a symbol by its simple name, such as a member call the oracle did not type,
  now keep only the declarations the open file's source set can see through the build model's module graph (its own
  source set, its project dependencies and their test fixtures, and a test source set's main), under both
  `.krit/gradle-model` and `.krit/bazel-model`. A same-named declaration in a module the file does not depend on no
  longer makes the symbol ambiguous. References and rename edits of the kept declaration are every use the oracle tied
  to its FQN, unfiltered. A symbol the oracle resolved by FQN, a file outside every source set, and a symbol with no
  visible candidate are not narrowed (#2313).
