### Fixed
- `SerializableUsage` no longer reports a class whose `Serializable` supertype is a type nested in a supertype of an
  enclosing class, such as `Inner` in `class Sub : Base() { class Inner : Serializable }` when `Base` declares
  `interface Serializable`. As in the compiler, that inherited nested type wins over the `java.io.Serializable`
  import, whether the supertype is in the same file or another source file (#2052).
