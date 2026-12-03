### Fixed

- The Java import reader behind the slack-lints hierarchy checks ignores `import` lines inside comments and string literals, so a commented-out import no longer resolves a supertype (#2153).
