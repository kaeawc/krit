package firchecks

import (
	"slices"

	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/oracle"
)

// CompileTarget is the part of a krit-fir compile context beyond its source
// roots and classpath: the JVM target, the project's effective Kotlin compiler
// settings and which roots are generated. The first two change what the
// compiler reports, so both belong in every daemon registry key, request and
// cache fingerprint; the generated roots are a subset of the source roots the
// registry already keys on, so they are in the request and fingerprint only.
// The zero value means "the embedded compiler's defaults", which is also what
// a missing Gradle model produces.
type CompileTarget struct {
	JvmTarget string
	Kotlin    gradlemodel.KotlinSettings
	// IncrementalDir is where krit-fir may persist its incremental-checking
	// bundle ({repo}/.krit/fir-incremental), so a new daemon or a one-shot run
	// starts warm. Empty disables both reading and writing (--no-cache, no
	// repo). It does not change what the compiler reports, so it is not part
	// of sameCompileTarget, the daemon registry key or any fingerprint.
	IncrementalDir string
	// GeneratedSourceDirs are the source roots the Gradle model lists as
	// generated (under each project's build directory). krit-fir compiles a
	// generated root of a common source set as common only when it is one of
	// these (#1998), so they change verdicts and are part of sameCompileTarget
	// and the check fingerprint. Nil when unknown (no Gradle model): krit-fir
	// then judges each root by its path below the project. Empty, not nil, when
	// the model lists none, so no root is a generated common root.
	GeneratedSourceDirs []string
}

// generatedRoots is GeneratedSourceDirs absolute, sorted and without
// duplicates; nil exactly when GeneratedSourceDirs is.
func (t CompileTarget) generatedRoots() []string {
	roots := oracle.AbsolutePaths(t.GeneratedSourceDirs)
	slices.Sort(roots)
	return slices.Compact(roots)
}

// firstTarget returns the optional trailing CompileTarget argument.
func firstTarget(targets []CompileTarget) CompileTarget {
	if len(targets) == 0 {
		return CompileTarget{}
	}
	return targets[0]
}

// kotlinArgs is the settings in the compiler-argument wire form.
func (t CompileTarget) kotlinArgs() []string { return t.Kotlin.CompilerArgs() }

// sameCompileTarget reports whether two targets compile identically: the same
// JVM target, the same semantic Kotlin settings and the same generated roots.
func sameCompileTarget(a, b CompileTarget) bool {
	return a.JvmTarget == b.JvmTarget && a.Kotlin.Identity() == b.Kotlin.Identity() &&
		(a.GeneratedSourceDirs == nil) == (b.GeneratedSourceDirs == nil) &&
		oracle.SamePaths(a.generatedRoots(), b.generatedRoots())
}

// registrySuffix is the daemon registry key component for the target.
func (t CompileTarget) registrySuffix() string {
	key := ""
	if t.JvmTarget != "" {
		key += "-jvm" + t.JvmTarget
	}
	if hash := t.Kotlin.IdentityHash(); hash != "" {
		key += "-kt" + hash
	}
	return key
}
