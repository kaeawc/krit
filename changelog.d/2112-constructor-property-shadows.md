### Fixed
- `ConstantContentStateKeyInItemsCall` treats a primary-constructor property named like a same-file object as
  shadowing it in the class body, and a plain constructor parameter as shadowing it in property initializers and init
  blocks, so `Keys.K` there is not folded to the object's constant, as Lint does not (#2112 review).
