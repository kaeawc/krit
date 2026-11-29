### Fixed
- The source resolver qualifies a Java class's unqualified supertype closer to javac's rules (#1983):
  - A member type of an enclosing class wins over a single-type import.
  - A java.lang type, such as `Runnable` or `Exception`, is java.lang's: not another on-demand-imported package's, and
    not a source class of that simple name in another package.
  - With several on-demand imports, the one naming a library class krit knows (`android.widget.ImageView`) is used
    instead of the file's own package.
  - In the default package, a name that no default-package class declares no longer matches a source class of that
    simple name in another package.

  Kotlin rules that walk a hierarchy through a Java class, such as `CanvasSize`, stop missing or misreporting those
  shapes.
