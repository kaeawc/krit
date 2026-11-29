### Added
- `RecyclerView`, `FindViewByIdCast`, `RemoteViewLayout`, `DefaultUncaughtExceptionDelegation` and
  `WrongGradleMethod`, ports of Android Lint 32.4.1's `RecyclerViewDetector`, `ViewTypeDetector` (FindViewByIdCast,
  with Lint's cast fix), `RemoteViewDetector`, `UncaughtExceptionHandlerDetector` and `WrongGradleMethodDetector`
  (command-line patterns). Findings match Lint on 18 recorded project fixtures; `scripts/lint-parity-record.sh` now
  records Groovy build scripts and flavored modules too (#1248, #1290, #1250, #1282, #1300).

### Fixed
- `RecyclerView` treats a compound assignment (`total += position`, `-=`, ...) as an assignment, as Lint does: into a
  field it reports, into a local it carries the position on, and `p += 1` stops carrying it. A Kotlin `catch`
  parameter and destructured lambda and `for` parameters named like the position now shadow it (#1913).
- `RecyclerView` scopes a for-loop variable, plain or destructured, to the loop body: a read in the iterated
  expression, such as an anonymous object there, is the bind parameter (#1913).
