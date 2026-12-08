### Fixed
- LSP rename of an `open`, `abstract`, `override` or interface member now refuses with an error instead of editing only part of the override family and reporting success. A top-level function, whose declaration the index does not record, refuses too, since its other files cannot be found safely. Final members of classes, objects and companions still rename across files (#2324).
