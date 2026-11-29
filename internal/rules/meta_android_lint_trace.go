package rules

import "github.com/kaeawc/krit/internal/rules/api"

func (r *UnclosedTraceRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "UnclosedTrace", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"The control flow graph follows Lint's non-strict builder from source: in Kotlin, every call can throw but the trace calls, isEmpty / listOf / emptyList / equals, the scope functions and same-file functions with simple bodies, as can division, `!`, unary minus, indexing, `in`, string concatenation and reads of delegated properties; in Java, only calls of same-file methods that declare `throws`. A library Java method's throws clause (Thread.sleep, Integer.parseInt) is not visible, so code that throws only through one is not reported.",
			"Like Lint, the message comes from the first path its depth-first search meets, normal flow before exceptions: a missing endSection() reads as `may return early`; a Kotlin break or continue leaves the method (UAST does not resolve its target); a return through a try with only a finally block reads as `may throw`, and one through a try with catch clauses and a finally block is not followed. Suspend calls are same-file suspend functions and kotlinx.coroutines' delay, withContext and the like, in a suspend function.",
		}}
}
