package rules_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

// checkComposeLintsFileWants runs a node-dispatched rule over one Kotlin file and requires its findings to sit exactly
// on the lines marked `// want <RuleID>`.
func checkComposeLintsFileWants(t *testing.T, name, src, ruleID string) {
	t.Helper()
	var want, got []string
	for i, line := range strings.Split(src, "\n") {
		if strings.Contains(line, "// want "+ruleID) {
			want = append(want, fmt.Sprint(i+1))
		}
	}
	for _, f := range runRuleByNameOnFile(t, ruleID, parseInlineWithName(t, name, src)) {
		got = append(got, fmt.Sprint(f.Line))
	}
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("%s: got findings on lines %v, want %v", ruleID, got, want)
	}
}

// TestComposeModifierComposedReceiverShapes checks receivers krit can prove are a Modifier through `!!` and
// parentheses, and lambda, anonymous-function, for-loop, catch and when-subject bindings, which shadow outer
// declarations (#1821).
func TestComposeModifierComposedReceiverShapes(t *testing.T) {
	checkComposeLintsFileWants(t, "Composed.kt", `package demo

import androidx.compose.ui.Modifier
import androidx.compose.ui.composed

class Other {
    fun composed(block: () -> Unit) = block()
}

fun notNull(modifier: Modifier?) = modifier!!.composed { this } // want ComposeModifierComposed

fun parenthesized(modifier: Modifier) = (modifier).composed { this } // want ComposeModifierComposed

fun notNullChain(modifier: Modifier?) = modifier!!.then(Modifier).composed { this } // want ComposeModifierComposed

fun parenthesizedNotNull(modifier: Modifier?) = (modifier!!).composed { this } // want ComposeModifierComposed

fun typedLambda(mods: List<Modifier>) = mods.map { m: Modifier -> m.composed { this } } // want ComposeModifierComposed

fun destructured(pairs: List<Pair<Modifier, Int>>) = pairs.map { (m: Modifier, _) -> m.composed { this } } // want ComposeModifierComposed

fun typedLoop(mods: List<Modifier>) {
    for (m: Modifier in mods) m.composed { this } // want ComposeModifierComposed
}

fun anonymous(mods: List<Modifier>) = mods.map(fun(m: Modifier) = m.composed { this }) // want ComposeModifierComposed

fun lookalikeNotNull(x: Other?) = x!!.composed { }

fun shadowedByLambda(m: Modifier, others: List<Other>) = others.map { m: Other -> m.composed { } }

fun shadowedByUntypedLambda(m: Modifier, others: List<Other>) = others.forEach { m -> m.composed { } }

fun shadowedIt(it: Modifier, others: List<Other>) = others.forEach { it.composed { } }

fun shadowedByAnonymous(m: Modifier, others: List<Other>) = others.map(fun(m: Other) = m.composed { })

fun shadowedByLoop(m: Modifier, others: List<Other>) {
    for (m in others) m.composed { }
}

fun shadowedByDestructuring(m: Modifier, pairs: List<Pair<Other, Int>>) = pairs.map { (m, _) -> m.composed { } }

fun Throwable.composed(block: () -> Unit) = block()

fun shadowedInCatch(m: Modifier) {
    try {
        println()
    } catch (m: Exception) {
        m.composed { }
    }
}

fun shadowedByWhenSubject(m: Modifier, other: Other) = when (val m = other) {
    else -> m.composed { }
}

fun typedWhenSubject(x: Any) = when (val m: Modifier = x as Modifier) {
    else -> m.composed { this } // want ComposeModifierComposed
}

fun whenSubjectInitializer(m: Modifier) = when (val m = m.composed { this }) { // want ComposeModifierComposed
    else -> m
}

fun emptyParameterList(it: Modifier) = run { -> it.composed { this } } // want ComposeModifierComposed

fun loopIterable(m: Modifier) {
    for (m in listOf(m.composed { this })) println(m) // want ComposeModifierComposed
}

class Holder(val m: Modifier) {
    fun shadowedMember(others: List<Other>) = others.map { m: Other -> m.composed { } }

    fun member() = m.composed { this } // want ComposeModifierComposed

    fun outerThroughLambda(others: List<Other>) = others.map { o -> m.composed { this } } // want ComposeModifierComposed
}

val text = "modifier!!.composed { this }"
`, "ComposeModifierComposed")
}

// TestComposeParameterOrderJavaShadows checks that a same-package Java class named like a default-imported
// functional type shadows it, so a last parameter of that type is no trailing function, while a Java class in
// another package or with another name does not (#1821).
func TestComposeParameterOrderJavaShadows(t *testing.T) {
	checkComposeLintsWants(t, map[string]string{
		"Function0.java":  "package demo.shadow;\n\npublic class Function0<T> {}\n",
		"Comparator.java": "package demo.shadow;\n\npublic interface Comparator<T> {}\n",
		"Function1.java":  "package demo.other;\n\npublic class Function1<T, R> {}\n",
		"FunctionX.java":  "package demo.plain;\n\npublic class FunctionX {}\n",
		"Shadow.kt": `package demo.shadow

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun ShadowedFunctionLast(text: String, modifier: Modifier = Modifier, block: Function0<Unit>) { // want ComposeParameterOrder
    println(text + modifier + block)
}

@Composable
fun ShadowedComparatorLast(text: String, modifier: Modifier = Modifier, cmp: Comparator<String>) { // want ComposeParameterOrder
    println(text + modifier + cmp)
}

@Composable
fun KotlinFunctionLast(text: String, modifier: Modifier = Modifier, block: () -> Unit) {
    println(text + modifier + block)
}
`,
		"Plain.kt": `package demo.plain

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun OtherPackageShadowLast(text: String, modifier: Modifier = Modifier, block: Function1<String, Unit>) {
    println(text + modifier + block)
}

@Composable
fun DefaultFunctionLast(text: String, modifier: Modifier = Modifier, block: Function0<Unit>) {
    println(text + modifier + block)
}
`,
		// A shadow annotated java.lang.FunctionalInterface is still a function type to Lint; one annotated with a
		// project FunctionalInterface is not.
		"FiFunction0.java":   "package demo.fi;\n\n@FunctionalInterface\npublic interface Function0<R> {\n    R invoke();\n}\n",
		"FiRunnable.java":    "package demo.fi;\n\nimport demo.ann.FunctionalInterface;\n\n@FunctionalInterface\npublic interface Runnable {\n    void run();\n}\n",
		"FiFunction2.kt":     "package demo.fi\n\n@java.lang.FunctionalInterface\ninterface Function2<A, R> {\n    fun invoke(a: A): R\n}\n",
		"AnnFunctional.java": "package demo.ann;\n\npublic @interface FunctionalInterface {}\n",
		// A bare @FunctionalInterface under a star import of a package with its own FunctionalInterface names
		// that one in Kotlin (#2097).
		"StarFunction1.kt": "package demo.star\n\nimport demo.ann.*\n\n@FunctionalInterface\ninterface Function1<A, R> {\n    fun invoke(a: A): R\n}\n",
		"Star.kt": `package demo.star

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun StarAnnotationShadowLast(text: String, modifier: Modifier = Modifier, block: Function1<String, Unit>) { // want ComposeParameterOrder
    println(text + modifier + block)
}
`,
		"Functional.kt": `package demo.fi

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier

@Composable
fun FunctionalShadowLast(text: String, modifier: Modifier = Modifier, block: Function0<Unit>) {
    println(text + modifier + block)
}

@Composable
fun KotlinFunctionalShadowLast(text: String, modifier: Modifier = Modifier, block: Function2<String, Unit>) {
    println(text + modifier + block)
}

@Composable
fun OtherAnnotationShadowLast(text: String, modifier: Modifier = Modifier, task: Runnable) { // want ComposeParameterOrder
    println(text + modifier + task)
}
`,
	}, "ComposeParameterOrder")
}
