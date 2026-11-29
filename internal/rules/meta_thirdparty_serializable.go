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
				"project class, interface, object or companion object that names `java.io.Serializable` or " +
				"`java.io.Externalizable` without being an `android.os.Parcelable`. It keeps the Lint ID, so " +
				"`@SuppressLint` and `tools:ignore` apply; a `lint.xml` entry does not turn it off while it is " +
				"experimental, because every way of enabling it takes precedence.",
			"Only the declaration that names the interface is reported. Subclasses and implementations that inherit " +
				"Serializable from a project type are not, nor are enums, annotation classes, anonymous objects and " +
				"classes, or exceptions that are Serializable only through Throwable.",
			"Abstains when another supertype might be Parcelable: a library class other than a `java.`, `javax.` or " +
				"`kotlin.` type, a typealias, or a name the source resolver cannot place.",
			"A `Serializable` nested in a supertype of an enclosing class shadows the import, as in the compiler, when " +
				"that supertype is in the project; a library supertype, including a name no source class of the package " +
				"or a wildcard-imported package declares, is taken to declare no nested `Serializable`.",
			"In a project without Kotlin files there is no source index, so a Java source class cannot be told from a " +
				"library one: the rule then reports only declarations whose other supertypes are JDK or Kotlin types, and " +
				"abstains on nested classes inside a class with a project supertype.",
		},
		Options: []api.ConfigOption{
			api.StringListOption(api.StringListOptionSpec[SerializableUsageRule]{
				Name: "packages",
				Description: "Package prefixes to check, matched against the file's package declaration: `com.example` " +
					"matches `com.example` and `com.example.feature`, not `com.examples`. Blank entries are ignored; empty, the " +
					"default, checks every package.",
				Apply: func(r *SerializableUsageRule, v []string) { r.Packages = v },
			}),
		},
	}
}
