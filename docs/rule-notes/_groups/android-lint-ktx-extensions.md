---
title: "Android Lint KTX Extensions"
section: "Android Lint ports"
rules:
  - UseKtx
---

A port of an Android Lint 32.4.1 check with recorded Lint output under `tests/fixtures/android-lint/UseKtx/`:

- `UseKtx` (warning, Kotlin) reports a call that an Android KTX extension replaces, with the extension Lint names:
  `Uri.parse(s)` (`String.toUri`), `Color.parseColor(s)` (`String.toColorInt`), the `TextUtils`, `HtmlCompat` and
  `Bitmap` utilities, `BitmapDrawable(res, bitmap)` and `ColorDrawable(color)` (`toDrawable`), `Color.red(long)` and
  the other components, `Navigation.findNavController`, `menu.size() == 0` (`Menu.isEmpty`) and a bare `size()`
  (`Menu.size`) on menus and the `android.util` sparse arrays, `group.childCount == 0` (`ViewGroup.isEmpty`),
  `indexOfChild(v) != -1` (`ViewGroup.contains`), `view.visibility == View.VISIBLE` (`View.isVisible`),
  `Range.intersect`, `Menu.getItem` and `Bitmap.getPixel` / `setPixel`. As in Lint, the call must resolve to the
  extension's overload, the argument that becomes the receiver must be definitely non-null, the file must not declare
  or import another symbol of the extension's name, and the extension's library must be available. krit reads that
  from the dependencies declared anywhere in the project (`androidx.core:core-ktx`, or activity, fragment, appcompat,
  material, lifecycle-viewmodel-savedstate or navigation, which bring it onto the compile classpath). With a Gradle
  model stamped by `krit gradle-model key --write` for the current build, a module whose resolved compile classpath certainly lacks the library is not reported. Only a classpath path
  that proves the coordinate counts as present, and Android exports list AARs as extracted jars that name no group,
  so on Android presence still comes from the declared dependencies (#2108). Non-null proof
  is from
  source: literals, `!!`, elvis, casts, null checks and declared types, but not Java nullability annotations. Lint's
  block extensions (`SharedPreferences.edit { }`, `withStyledAttributes`, `transaction`, `withSave`) are not ported
  yet.
