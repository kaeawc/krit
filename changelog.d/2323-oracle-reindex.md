### Fixed
- LSP rename works again after an edit without restarting the language server. When a source file is saved, or the
  editor reports it changed on disk, the server asks the krit-fir daemon to analyze that file again and installs its
  fresh declaration and call records, which clears the file's dropped mark. Events for one file are debounced and
  coalesced, one analysis runs at a time per file, and a result older than the latest change is discarded. Unsaved
  edits still remove the file's records until it is saved, since the daemon analyzes files on disk (#2323).
- The refresh hook the oracle daemon installs on connect is now set atomically, so it no longer races with requests
  that read it (#2321).
