### Added
- The FIR coverage workflow scans `playground/fir-coverage-android` again after deleting every R jar and requires the
  same findings and coverage as with the jars, so the R class stubs of unbuilt checkouts are tested end to end. The
  sample's instrumented tests now use an Android library's R (`com.google.android.material.R`) (#2131).
