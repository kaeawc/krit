package rules

// Row types of lint_annotation_tables_gen.go (tools/lintdata/regen-annotation-tables.sh).

// lintFeatureAPI is one androidx.webkit API annotated @RequiresFeature.
type lintFeatureAPI struct {
	Class       string // qualified class name, nested classes joined with '.'
	Params      int    // parameter count; -1 for a class-level annotation
	Static      bool
	Feature     string // the annotation's name: the feature's value, not its constant
	Enforcement string // the check, as Javadoc `pkg.Class#method(params)` text
}

// lintWindowSdkAPI is one androidx.window API annotated @RequiresWindowSdkExtension.
type lintWindowSdkAPI struct {
	Class   string // qualified class name, nested classes joined with '.'
	Params  int    // parameter count; -1 for a class-level annotation
	Static  bool
	Version int
}

// lintHalfAPI is one @HalfFloat position of an android.util.Half method.
type lintHalfAPI struct {
	Params int
	Param  int // index of the half-float parameter, or -1 for a half-float return value
}
