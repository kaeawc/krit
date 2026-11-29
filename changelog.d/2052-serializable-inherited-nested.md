### Fixed
- `SerializableUsage` no longer reports a class whose `Serializable` supertype is a type nested in a supertype of an
  enclosing class, such as `Inner` in `class Sub : Base() { class Inner : Serializable }` when `Base` declares
  `interface Serializable`. As in the compiler, that inherited nested type wins over the `java.io.Serializable`
  import, whether the supertype is in the same file or another source file (#2052).
- `SerializableUsage` takes a supertype that no source class of the package or a wildcard-imported package declares
  for a library class when checking for an inherited nested `Serializable`, so nested classes inside a `Fragment`
  (through `import androidx.fragment.app.*`), `AbstractList` or `HashMap` subclass are reported again. In a project
  without Kotlin files, which gets no source index, it abstains instead of taking Java source classes for library
  ones (#2052).
