// Descriptor metadata for the Android Lint Security ports that join sources with the manifests.

package rules

import api "github.com/kaeawc/krit/internal/rules/api"

func (r *ProviderReadPermissionOnlyRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "ProviderReadPermissionOnly", RuleSet: "android-lint", DefaultActive: true}
}

func (r *UnsafeImplicitIntentLaunchRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "UnsafeImplicitIntentLaunch", RuleSet: "android-lint", DefaultActive: true}
}

func (r *UnsafeIntentLaunchRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "UnsafeIntentLaunch", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"A receiver registered at runtime is protected by a filter only when krit sees every action of it: an " +
				"inline filter, a local whose uses before the registration are readable addAction calls, or a private " +
				"read-only property or field whose every use in its class is (#1835). Other property, field and " +
				"passed-in filters are taken as unprotected.",
			"An action constant declared in another file (`Actions.OFF = Intent.ACTION_SCREEN_OFF`) is not evaluated, " +
				"so its filter is not known to be protected, while Lint evaluates it and stays silent; addAction calls " +
				"after the registration (a later loop iteration) are not read.",
		}}
}
