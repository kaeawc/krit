### Added
- `UnclosedTrace`, a port of Android Lint 32.4.1's `TraceSectionDetector` (Kotlin and Java): a trace section begun
  and not closed on every path, with Lint's reason (return early, throw, suspend). krit builds the method's control
  flow graph as Lint's `ControlFlowGraph` does and runs the same search. Findings match Lint on 3 recorded project
  fixtures, apart from Java calls that throw only through a library method's throws clause, which
  UnclosedTrace/shapes's divergences.txt records (#1278).
