### Fixed
- Custom-rule `Resolver.expressionType` returned the qualified expression's type for its receiver (`profile` in
  `profile.id`). The lookup now matches the node's end offset as well as its start (#2303).
