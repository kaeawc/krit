### Fixed

- Groovy slashy (`/.../`) and dollar-slashy (`$/.../$`) strings in settings scripts are lexed as strings, so a `library(...)` or `plugin(...)` call inside one no longer declares a catalog entry (#1937).
