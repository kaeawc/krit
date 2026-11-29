### Added
- `ViewBindingType` and `ImplicitSamInstance`, ports of Android Lint 32.4.1's `ViewBindingTypeDetector` (layouts) and
  `SamDetector` (Kotlin), with the SDK's view hierarchy and its single-abstract-method interfaces and removal methods
  generated from android-37.0 by `tools/lintdata/regen-api-tables.sh` and `tools/lintdata/regen-sam-tables.sh`.
  Findings match Lint on 7 recorded project fixtures, apart from the calls of a project Java class that
  ImplicitSamInstance/project_java's divergences.txt records and ViewBindingType's "conflict" between two spellings of
  one class, which Lint reports (#1289, #1257).
