### Fixed
- MCP: the `analyze` tool's impact mode and the `fix` tool's suggest operation now read paths relative to the
  request's marked project root, instead of the root an earlier `analyze` request left on the shared analyzer. Each
  marked root gets its own analyzer, and no request changes another's root (#2246).
