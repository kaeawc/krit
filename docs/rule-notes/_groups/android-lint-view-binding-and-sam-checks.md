---
title: "Android Lint View Binding and SAM Checks"
section: "Android Lint ports"
rules:
  - ViewBindingType
  - ImplicitSamInstance
---

Ports of Android Lint 32.4.1 checks with recorded Lint output under `tests/fixtures/android-lint/<RuleID>/`:

- `ViewBindingType` (error, layouts) reports a `tools:viewBindingType` attribute in a data binding layout or on an
  `<include>`, one naming a class that is not an `android.view.View` (`String`, `java.lang.String`), one on a tag
  without an `android:id`, one naming a view the tag does not extend (`ImageView` on a `<TextView>`), and an id whose
  binding types differ across the variants of a layout (`layout/`, `layout-land/`, ...), the tag counting where the
  attribute is missing. Classes are resolved as Lint resolves layout tags, through the SDK's view hierarchy
  (`lintViewSuperclass`, generated from `api-versions.xml`); a library or project view is not judged, and two
  spellings of one class (`TextView`, `android.widget.TextView`) are no conflict, though Lint reports one.
- `ImplicitSamInstance` (warning, Kotlin) reports a lambda, or a variable holding one, passed for the functional
  interface parameter of a removal method (`handler.removeCallbacks(r)`, `removeOnGlobalLayoutListener { }`), whose
  SAM conversion makes a new instance that matches nothing; a new instance such as `Listener { }` passed as a
  removal method's only argument; and a callable reference passed for the `Runnable` of a `Handler`, `View`,
  `ViewTreeObserver` or `Drawable.Callback` removal method. Removal methods are named `remove*`, `unregister*` or
  `stop*` and either end in `Listener` or have a paired add method in their class, as in Lint; the SDK's come from
  `lint_sam_tables_gen.go` (`tools/lintdata/regen-sam-tables.sh`) and those of classes and `fun interface`s declared
  in the same file count too. Removal methods of project classes declared in other files (Java or Kotlin) and of
  libraries other than the SDK, such as `LiveData.removeObserver`, are not seen, so their calls are not reported.
