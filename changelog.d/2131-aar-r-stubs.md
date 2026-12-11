### Added
- A FIR scan of an unbuilt Android checkout now resolves the `R` classes of Android libraries (AARs) such as
  `com.google.android.material.R`. For each source set whose R jar is missing, krit renders each library's `R` class
  from the `R.txt` of the AAR Gradle extracted, and the preflight notice counts those libraries (#2131).
