### Added
- An androidTest source set that a FIR scan compiles and whose R jar is missing gets an R class in its test namespace
  (the model's, else `<namespace>.test`), synthesized from its own and the module's `res/`. When the module's own R jar
  is missing too, the set also gets the module's R stub. FIR then checks instrumented tests that use R on a checkout
  that never ran `process<Variant>AndroidTestResources` (#2131).
