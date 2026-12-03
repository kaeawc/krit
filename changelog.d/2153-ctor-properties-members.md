### Changed

- The resolver records the `val`/`var` parameters of a primary constructor as property members of their class, so rules that read a member's type through the resolver (DenyListedApi on `binding.root.setOnClickListener(null)`) see constructor properties of classes in other files (#2153).
