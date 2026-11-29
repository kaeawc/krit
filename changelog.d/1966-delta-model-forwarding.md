### Fixed
- `--delta` forwards the build model to its base-ref scan when one model file is not valid JSON, copying that file
  as it is so both sides skip it and read the rest; before, the base scan ran with no model at all. A
  `.krit/bazel-model` whose recorded root moved is copied as written, as the current scan reads it (#1966).
