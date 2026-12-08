### Fixed
- LSP: shutdown no longer waits for the oracle daemon while a re-index or index build uses it; it waits at most two
  seconds for the connection to close (#2321).
- LSP: closing the tab of a file deleted on disk re-indexes it, so rename no longer refuses it until the server
  restarts; an edit hook for buffer text that a later edit replaced no longer removes the records a save installed
  (#2321).
- LSP: watched-file events and re-indexes look up index keys in a cache instead of scanning every key per event, and
  find-references names each file by one URI (#2321).
- LSP: rename says why it refuses a Java-declared member or an expect or actual declaration (#2321).
