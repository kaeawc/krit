### Fixed

- `JavascriptInterface` reads a bridge class declared in another Kotlin or Java source file from the resolver, with its superclass chain, so an unannotated bridge object there is reported. The resolver records each class's annotations and those on its members (`get:`/`set:` use-site targets included), and Java classes' methods (#1620).
