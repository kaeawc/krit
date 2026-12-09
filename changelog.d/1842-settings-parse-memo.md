### Changed
- Module discovery memoizes a `settings.gradle.kts` parse by the build directory and the file's content, in process
  and in `.krit/cache/settings-memo.gob`. A warm scan whose build-graph cache key discovers a 1,000-module build
  spends about half as long on it (#1842). A settings file that includes the directories a `listFiles()` or `walk()`
  call finds is still parsed on every run.
