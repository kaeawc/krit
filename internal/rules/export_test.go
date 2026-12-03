package rules

// FileFactsInstalled reports whether the process-wide file-facts cache that rule helpers memoize through exists.
func FileFactsInstalled() bool { return fileFactsCache() != nil }

// ClearFileFactsForTest removes the process-wide file-facts cache, as in a process that has built no dispatcher.
func ClearFileFactsForTest() { sharedFileFacts.Store(nil) }
