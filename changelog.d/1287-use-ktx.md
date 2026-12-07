### Added
- `UseKtx`, a port of Android Lint 32.4.1's `UseKtxDetector` method extensions (Kotlin): a call that an Android KTX
  extension replaces, such as `Uri.parse(s)` (`String.toUri`), `menu.size() == 0` (`Menu.isEmpty`) and
  `view.visibility == View.VISIBLE` (`View.isVisible`), when the extension's library is declared anywhere in the
  project and the new receiver is provably non-null. With a Gradle model stamped for the current build, a module whose resolved compile classpath
  certainly lacks the library is not reported (#2108). Findings match Lint on 3 recorded project fixtures, apart from arguments only Java
  nullability annotations prove non-null, which UseKtx/shapes's divergences.txt records. Lint's block extensions
  (`SharedPreferences.edit { }` and the like) are not ported yet (#1287).
