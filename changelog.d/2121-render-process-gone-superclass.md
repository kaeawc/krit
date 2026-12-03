### Fixed

- `MissingOnRenderProcessGone` now reads a `WebViewClient` subclass's superclass chain through the resolver, so a project superclass in another file that lacks a two-parameter `onRenderProcessGone` no longer hides the finding; a chain through a library class krit cannot see still abstains (#2121).
