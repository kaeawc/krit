// Descriptor metadata for internal/rules/thirdparty_serializable.go.

package rules

import api "github.com/kaeawc/krit/internal/rules/api"

func (r *SerializableUsageRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{
		ID:            slackSerializableUsage,
		RuleSet:       moshiRuleSet,
		DefaultActive: false,
		OptInReason:   api.OptInReasonDomainSpecific,
		RelatedRules:  []string{"SerialVersionUIDInSerializableClass"},
		KnownLimitations: []string{
			"A generalization of slack-lints 0.11.1 `SerializableUsage`, not a port with parity: that detector only " +
				"follows supertypes of classes in `slack` packages and reports nothing elsewhere. krit reports any " +
				"project class or object that names `java.io.Serializable` or `java.io.Externalizable` without being " +
				"an `android.os.Parcelable`; it keeps the Lint ID so `@SuppressLint`, `tools:ignore` and `lint.xml` apply.",
			"Only the declaration that names the interface is reported. Subclasses that inherit Serializable from a " +
				"project class are not, nor are interfaces, enums, or exceptions that are Serializable through Throwable.",
			"Abstains when another supertype might be Parcelable: a library class other than a `java.`, `javax.` or " +
				"`kotlin.` type, a typealias, or a name the source resolver cannot place.",
		},
		Options: []api.ConfigOption{
			api.StringListOption(api.StringListOptionSpec[SerializableUsageRule]{
				Name: "packages",
				Description: "Package prefixes to check, matched against the file's package declaration: `com.example` " +
					"matches `com.example` and `com.example.feature`, not `com.examples`. Empty, the default, checks every package.",
				Apply: func(r *SerializableUsageRule, v []string) { r.Packages = v },
			}),
		},
	}
}
