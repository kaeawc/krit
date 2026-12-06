### Fixed
- The daemon's cross-file findings cache now follows a marked project root that moves between nested markers for the
  same scan paths, so it no longer replays cross-file findings filtered under the earlier root (#2238). Its key folds in
  the marked root relative to the daemon's repository when the two differ, as the daemon's Android findings cache and
  findings bundle already do (#1855). The one-shot CLI's cross-file findings cache, and the daemon's when the marked
  root is its repository, keep their keys.
