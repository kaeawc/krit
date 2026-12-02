### Fixed
- The krit-fir jar identity in the oracle and FIR daemon registry keys follows the jar's content (the cross-process content-hash memo) instead of its size and mtime, so rebuilding the jar to the same bytes no longer retires the running daemon and pays a JVM warm-up on the next run (#1773).
