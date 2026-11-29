package rules

import "github.com/kaeawc/krit/internal/rules/api"

func (r *ViewBindingTypeRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "ViewBindingType", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"Classes are judged through the SDK's view hierarchy (generated from api-versions.xml): an android.widget, android.view or android.webkit view, or a qualified SDK class. A library or project view, used as the type or as the tag, is not judged, so neither `must refer to a class that inherits from android.view.View` nor `is not compatible` is reported for it.",
			"Variants that bind an id to two spellings of one class (`TextView` and `android.widget.TextView`) are consistent; Lint compares the written names and reports a conflict naming one type.",
		}}
}

func (r *ImplicitSamInstanceRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "ImplicitSamInstance", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"Removal methods are the SDK's (generated from android.jar) and those of classes declared in the same Kotlin file; the receiver's type must be visible in source. Lint also checks the removal methods of project classes declared in other files (Java or Kotlin) and of libraries other than the SDK, such as `LiveData.removeObserver`; krit does not see those, so their calls are not reported.",
			"As in Lint, a lambda stored in a variable and then passed to an SDK removal method is reported only through the removal check (the implicit SAM conversion message), not as an implicit Runnable instance.",
		}}
}
