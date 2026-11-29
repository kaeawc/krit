package rules

import "github.com/kaeawc/krit/internal/rules/api"

func (r *UnclosedTraceRule) Meta() api.RuleDescriptor {
	return api.RuleDescriptor{ID: "UnclosedTrace", RuleSet: "android-lint", DefaultActive: true,
		KnownLimitations: []string{
			"The control flow graph follows Lint's non-strict builder from source: in Kotlin, every call can throw but the trace calls, isEmpty / listOf / emptyList / equals, the scope functions and same-file functions with simple bodies, as can division, `!`, unary minus, indexing, `in`, string concatenation and reads of delegated properties; in Java, only calls of same-file methods that declare `throws`, which throw their declared types. A library Java method's throws clause (Thread.sleep, Integer.parseInt) is not visible, so code that throws only through one is not reported.",
			"Like Lint, the message comes from the first path its depth-first search meets, normal flow before exceptions: a missing endSection() reads as `may return early`; a Kotlin break or continue leaves the method (UAST does not resolve its target); a return through a try with only a finally block reads as `may throw`, and one through a try with catch clauses and a finally block is not followed. A Java `break label;` or `continue label;` leaves the labeled statement. Like Lint, a throw inside a catch clause is followed only through a finally block: `catch (e: Exception) { throw e }` with no finally is not reported. Suspend calls are same-file suspend functions and kotlinx.coroutines' delay, withContext and the like (imported by name or `kotlinx.coroutines.*`), in a suspend function; a same-named function from another package is an ordinary call.",
		}}
}
