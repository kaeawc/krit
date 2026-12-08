### Fixed
- LSP rename of an `open`, `abstract`, `override` or interface member now refuses with an error instead of editing only part of the override family and reporting success. Members of final classes and top-level functions still rename across files (#2324).
