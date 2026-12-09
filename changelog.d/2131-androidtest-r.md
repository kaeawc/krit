### Added
- An unbuilt Android module's androidTest source set gets an R class in its test namespace (the model's, else
  `<namespace>.test`) synthesized from its own and the module's `res/`. It also gets the module's R stub, so FIR checks
  instrumented tests that use R on a checkout that never ran `process<Variant>AndroidTestResources` (#2131).
