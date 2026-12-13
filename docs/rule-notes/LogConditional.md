The opt-in Go and FIR checkers report only `android.util.Log.v/d/i/println` when the message
performs work; `w/e/wtf` are silent. FIR follows Android Lint 32.4.1 message semantics. Go uses a
deliberately narrower structural rule: after unwrapping parentheses, the message itself must be a
`call_expression`, or be a string template or `+` concatenation with a direct entry/operand that
unwraps to a `call_expression`. Elvis messages also report when the left operand, after unwrapping
parentheses, is a call or a navigation whose final selector is a call. For example,
`"x" + compute()`, `"${user.name()}"`, `obj.toString()`, and
`prefs.getString("key", null) ?: ""` report. Calls on the right side of Elvis
or nested below another expression do not count: property reads such as
`getPackageInfo(...).versionName`, other Elvis/conditional expressions, and `${compute().length}`
are silent in Go. It does not resolve message bindings, property declarations, or constness. For a
`Log.x` receiver, Go reports only when every `Log` identifier token in the file is part of the
canonical `import android.util.Log` header or is the receiver of a `Log.<name>` navigation. This
purely lexical, file-wide check ignores comments and literal string content, but counts identifiers
inside string-template interpolations. It does not distinguish declaration kinds, scopes, or order;
any other `Log` occurrence makes the whole file silent, including aliases and qualified non-Android
receivers. Because it only sees one file's tokens, it can report a call shadowed by an implicit
receiver member declared in another file (for example, a base-class `Log` or a `Log` member visible
inside a scope function). FIR continues to use resolved call targets.

FIR follows Android Lint 32.4.1's resolved `LogDetector` message semantics: non-constant
concatenations/templates, calls, Kotlin qualified property accesses, and other expressions
perform work. Literals, simple references, and constant concatenations/templates are silent.
For example, with a non-const `val name`, `"load $name"` reports in FIR but is silent in Go;
resolved const references in templates/concatenations stay silent in FIR.
`println` uses argument index 2; the other methods use index 1. Go also checks positional values
inside named argument wrappers, but Kotlin rejects named arguments to the real Java `Log` methods;
the receiver-shape compile test records that boundary rather than using invalid code as FIR proof.

The nearest `if` decides guarding, regardless of flag spelling; only literal `true` does not guard.
A `when` entry guards if any of its case values is not literal `true`; `else` does not guard.
Enclosing source calls, classes/objects, member/top-level functions and properties, constructors,
accessors, and initializers stop the search. Local functions, standalone lambdas/anonymous functions,
declarations local to init blocks and secondary constructors, loops, and try/catch continue it.
A log used as a receiver, such as `if (flag) Log.d("T", compute()).also { }`, is guarded:
the selector call is not an enclosing call. A call taking that expression as an argument still
stops the search. Thus `if (flag) { run { Log.d("T", compute()) } }` reports,
but `if (flag) { val callback = { Log.d("T", compute()) } }` does not.

All Go verdicts are pinned by `// go-lines:` headers in the `LogConditional*.kt` goldens. Remaining
Go differences are documented inline: alias/static/star-import resolution and the conservative
file-wide lexical check for `Log` can cause missed log calls, while unavailable cross-file implicit
receiver facts can cause false positives; call-free
non-constant templates/concatenations, qualified Kotlin properties and Java getters, Elvis
expressions without a direct call on the left, not-null assertions, and conditional expressions
that FIR treats as work are silent in Go. Calls nested in those latter expressions are also silent
unless they are the message itself, a direct template/concatenation entry, or a direct call on the
left side of Elvis. FIR treats Java field reads
such as `getPackageInfo(...).versionName` as no work; Go also
stays silent because the outer message is not a call. FIR/Lint can fold literal local `val`s in
concatenations, but not templates; Go does not resolve constness in either case.
The historical corpus row in `docs/fir-validation.md` predates this semantic change and is not a fresh qualification.

Follow-ups, not implemented here: Java-source coverage and the scanner's `/benchmark/` test-path
substring classification. The existing Go-provided test-file skip remains unchanged in FIR.
