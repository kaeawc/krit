// Descriptor metadata for the Android Lint Security ports in android_lint_security_javascript.go and
// android_lint_security_filename.go.

package rules

import api "github.com/kaeawc/krit/internal/rules/api"

func (r *JavascriptInterfaceRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "JavascriptInterface", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"A bridge class from another source file is read from the resolver's index, with its superclass chain; a " +
				"class krit cannot see (a library class outside android.*, java.* and kotlin.*), or one whose annotation " +
				"only a star import could name, leaves the call unreported.",
		}}
}

func (r *UnsanitizedFilenameFromContentProviderRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "UnsanitizedFilenameFromContentProvider", RuleSet: "android-lint", DefaultActive: true}
}
