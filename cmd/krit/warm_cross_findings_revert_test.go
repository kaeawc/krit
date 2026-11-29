package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A file returned to an earlier version is a hit in every per-file cache, so
// the warm cross-findings reuse used to see the same paths and serve the
// previous run's cross findings (#1820). B.kt removes, re-adds and removes
// again its call to A.kt's helper(), with an unrelated edit in between; each
// warm run must report what a fresh run does.
func TestWarmCrossFindingsFollowRevertedFile(t *testing.T) {
	const calls = "package p\n\nfun caller(): Int = helper()\n"
	const noCall = "package p\n\nfun caller(): Int = 0\n"
	files := map[string]string{
		"A.kt": "package p\n\nfun helper(): Int = 1\n",
		"B.kt": calls,
		"C.kt": "package p\n\nfun other(): Int = 2\n",
	}
	steps := []warmCrossStep{
		{"cold", "", ""},
		{"remove call", "B.kt", noCall},
		{"re-add call", "B.kt", calls},
		{"unrelated edit", "C.kt", "package p\n\nfun other(): Int = 3\n"},
		{"remove call again", "B.kt", noCall},
		{"re-add call again", "B.kt", calls},
	}
	t.Run("default rules", func(t *testing.T) { runWarmCrossSteps(t, "DeadCode", false, files, steps) })
	t.Run("DeadCode only", func(t *testing.T) { runWarmCrossSteps(t, "DeadCode", true, files, steps) })
}

// With only DeadCode active no rule needs Java before dispatch, so Java files
// sit outside the per-file cache and a Java edit leaves every Kotlin entry a
// hit. The warm cross-findings reuse must hash those Java files from disk
// (#1820). J.java's call is the only reference to A.kt's helper(); dropping
// it, adding it back and dropping it again must each match a fresh run.
func TestWarmCrossFindingsFollowJavaEdit(t *testing.T) {
	const calls = "package p;\n\npublic class J {\n    public int run() {\n        return AKt.helper();\n    }\n}\n"
	const noCall = "package p;\n\npublic class J {\n    public int run() {\n        return 0;\n    }\n}\n"
	runWarmCrossSteps(t, "DeadCode", true, map[string]string{
		"A.kt":   "package p\n\nfun helper(): Int = 1\n",
		"J.java": calls,
	}, []warmCrossStep{
		{"cold", "", ""},
		{"remove Java call", "J.java", noCall},
		{"re-add Java call", "J.java", calls},
		{"remove Java call again", "J.java", noCall},
	})
}

// With a per-file rule alone, a warm run parses only its cache misses, and
// hashing that result keyed the findings bundle on the misses only: once A.kt
// returned to an earlier content, the run loaded the bundle of that earlier
// state although B.kt had changed since (#1854 review).
func TestWarmFindingsFollowMissOnlyRevert(t *testing.T) {
	const plain = "package p\n\nfun %s() {\n    val x = 0\n}\n"
	const magic = "package p\n\nfun %s() {\n    val x = %d\n}\n"
	runWarmCrossSteps(t, "MagicNumber", true, map[string]string{
		"A.kt": fmt.Sprintf(plain, "a"),
		"B.kt": fmt.Sprintf(plain, "b"),
	}, []warmCrossStep{
		{"cold", "", ""},
		{"A to a2", "A.kt", fmt.Sprintf(magic, "a", 42)},
		{"B to b2", "B.kt", fmt.Sprintf(magic, "b", 42)},
		{"A to a3", "A.kt", fmt.Sprintf(plain, "a")},
		{"A back to a2", "A.kt", fmt.Sprintf(magic, "a", 42)},
	})
}

type warmCrossStep struct{ name, file, content string }

// runWarmCrossSteps writes files, then applies each step's edit and checks
// that two warm runs of rule report what a run with no caches does. With only,
// rule is the only active rule. The second warm run sees every file a
// per-file cache hit, which with only lets it skip parsing; it once loaded the
// findings bundle an earlier state saved, because without content the bundle
// key covered paths only.
func runWarmCrossSteps(t *testing.T, rule string, only bool, files map[string]string, steps []warmCrossStep) {
	t.Helper()
	runWarmCrossStepsWith(t, rule, nil, only, files, steps)
}

// runWarmCrossStepsWith is runWarmCrossSteps with also enabled alongside rule;
// only rule's findings are compared.
func runWarmCrossStepsWith(t *testing.T, rule string, also []string, only bool, files map[string]string, steps []warmCrossStep) {
	t.Helper()
	runWarmCrossStepsWant(t, rule, also, only, files, steps, nil)
}

// runWarmCrossStepsWant is runWarmCrossStepsWith that also checks the fresh
// findings after step i are want[i] ("File.kt:line" keys, space-separated), so
// the test fails when the rule ignores the edited input altogether, not only
// when the cache does. A nil want skips that check.
func runWarmCrossStepsWant(t *testing.T, rule string, also []string, only bool, files map[string]string, steps []warmCrossStep, want []string) {
	t.Helper()
	if want != nil && len(want) != len(steps) {
		t.Fatalf("want has %d entries for %d steps", len(want), len(steps))
	}
	dir := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	base := []string{"--no-fir", "--no-daemon", "--no-type-oracle", "--enable-rules", strings.Join(append([]string{rule}, also...), ","), "-f", "json", "-q"}
	if only {
		base = append(base, "--config", allCategoriesOffConfig(t))
	}
	scan := func(extra ...string) string {
		t.Helper()
		args := append(append([]string(nil), base...), extra...)
		stdout, stderr, code := runKrit(t, append(args, dir)...)
		if code > 1 {
			t.Fatalf("krit %v exited %d: %s", extra, code, stderr)
		}
		var report struct {
			Findings []scopeFinding `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("invalid JSON for %v: %v", extra, err)
		}
		var keys []string
		for _, f := range report.Findings {
			if f.Rule == rule {
				keys = append(keys, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
			}
		}
		sort.Strings(keys)
		return strings.Join(keys, " ")
	}
	for name, content := range files {
		write(name, content)
	}
	for i, s := range steps {
		if s.file != "" {
			write(s.file, s.content)
		}
		warm := scan()
		warmAgain := scan()
		fresh := scan("--no-cache", "--no-cross-file-cache")
		if want != nil && fresh != want[i] {
			t.Fatalf("%s: fresh %s findings [%s], want [%s]", s.name, rule, fresh, want[i])
		}
		if warm != fresh || warmAgain != fresh {
			t.Fatalf("%s: warm %s findings [%s], second warm [%s], fresh [%s]", s.name, rule, warm, warmAgain, fresh)
		}
	}
}

// allCategoriesOffConfig writes a config, outside the scanned tree, that turns
// off every rule category, so --enable-rules leaves only the rules it names
// active. The categories come from --list-rules so a new one stays off.
func allCategoriesOffConfig(t *testing.T) string {
	t.Helper()
	stdout, stderr, code := runKrit(t, "--list-rules", "-f", "json")
	if code != 0 {
		t.Fatalf("krit --list-rules exited %d: %s", code, stderr)
	}
	var listed struct {
		Rules []struct {
			Category string `json:"category"`
		} `json:"rules"`
	}
	if err := json.Unmarshal([]byte(stdout), &listed); err != nil {
		t.Fatalf("invalid --list-rules JSON: %v", err)
	}
	seen := map[string]bool{}
	var b strings.Builder
	for _, r := range listed.Rules {
		if r.Category != "" && !seen[r.Category] {
			seen[r.Category] = true
			fmt.Fprintf(&b, "%s:\n  active: false\n", r.Category)
		}
	}
	path := filepath.Join(t.TempDir(), "krit.yml")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A miss is reused without re-running the cross-file rules only when it is
// lexically irrelevant to them. Removing @VisibleForTesting leaves TestHooks.kt
// with nothing the rule looks for, but the content that produced the reused
// findings had it, so the reuse must still be refused (#1844).
func TestWarmCrossFindingsFollowLexicallyRelevantRemoval(t *testing.T) {
	const hooks = "app/src/main/java/com/example/TestHooks.kt"
	const annotated = "package com.example\n\nobject TestHooks {\n    @VisibleForTesting\n    fun resetForTests() = Unit\n}\n"
	const plain = "package com.example\n\nobject TestHooks {\n    fun resetForTests() = Unit\n}\n"
	runWarmCrossSteps(t, "VisibleForTestingCallerInNonTest", true, map[string]string{
		hooks: annotated,
		"app/src/main/java/com/example/Production.kt": "package com.example\n\nfun production() {\n    TestHooks.resetForTests()\n}\n",
	}, []warmCrossStep{
		{"cold", "", ""},
		{"remove @VisibleForTesting", hooks, plain},
		{"re-add @VisibleForTesting", hooks, annotated},
		{"remove @VisibleForTesting again", hooks, plain},
	})
}

// VisibleForTestingCallerInNonTest reports on the caller, which need not
// mention @VisibleForTesting, so an edit to the caller alone must re-run it:
// removing the call drops the finding and adding it back restores it (#1893).
func TestWarmCrossFindingsFollowCallerEdits(t *testing.T) {
	const production = "app/src/main/java/com/example/Production.kt"
	const calls = "package com.example\n\nfun production() {\n    TestHooks.reset()\n}\n"
	const noCall = "package com.example\n\nfun production() {\n    println(\"x\")\n}\n"
	runWarmCrossSteps(t, "VisibleForTestingCallerInNonTest", true, map[string]string{
		"app/src/main/java/com/example/TestHooks.kt": "package com.example\n\nobject TestHooks {\n    @VisibleForTesting\n    fun reset() = Unit\n}\n",
		production: calls,
	}, []warmCrossStep{
		{"cold", "", ""},
		{"caller drops the call", production, noCall},
		{"caller adds the call back", production, calls},
	})
}

// RoomLoadsAllWhereFirstUsed reports on the caller that takes one element of
// a load-all DAO query, with any of the terminals and load-all names its
// library facts list. The lexical reuse once judged such a caller by
// `.first(` and getAll only, so `findAll().last()` edited to `.size` kept
// the finding (#1906 review). AnvilMergeComponentEmptyScope, also judgeable,
// makes the run build the code index the cross findings are saved with.
func TestWarmCrossFindingsFollowRoomCallerEdits(t *testing.T) {
	const repo = "app/src/main/java/com/example/Repo.kt"
	const takesOne = "package com.example\n\nfun latest(userDao: UserDao) = userDao.findAll().last()\n"
	const takesAll = "package com.example\n\nfun latest(userDao: UserDao) = userDao.findAll().size\n"
	runWarmCrossStepsWith(t, "RoomLoadsAllWhereFirstUsed", []string{"AnvilMergeComponentEmptyScope"}, true, map[string]string{
		"app/src/main/java/com/example/UserDao.kt": "package com.example\n\nimport androidx.room.Dao\nimport androidx.room.Query\n\n@Dao\ninterface UserDao {\n    @Query(\"SELECT * FROM users\")\n    fun findAll(): List<User>\n}\n\nclass User\n",
		repo: takesOne,
	}, []warmCrossStep{
		{"cold", "", ""},
		{"caller stops taking one element", repo, takesAll},
		{"caller takes one element again", repo, takesOne},
	})
}

// AnvilMergeComponentEmptyScope counts any Contributes* annotation, from
// Anvil or metro, toward a merge scope. The lexical reuse once looked for
// Anvil spellings only, so adding or removing a metro @ContributesBinding to
// a scope not named *Scope left the empty-scope finding as it was (#1906
// review).
func TestWarmCrossFindingsFollowMetroContributionEdits(t *testing.T) {
	const impl = "app/src/main/java/com/example/Impl.kt"
	const plain = "package com.example\n\ninterface Api\n\nclass Impl : Api\n"
	const contributes = "package com.example\n\nimport dev.zacsweers.metro.ContributesBinding\n\ninterface Api\n\n@ContributesBinding(AppGraph::class)\nclass Impl : Api\n"
	runWarmCrossSteps(t, "AnvilMergeComponentEmptyScope", true, map[string]string{
		"app/src/main/java/com/example/AppComponent.kt": "package com.example\n\nimport com.squareup.anvil.annotations.MergeComponent\n\nabstract class AppGraph\n\n@MergeComponent(AppGraph::class)\ninterface AppComponent\n",
		impl: plain,
	}, []warmCrossStep{
		{"cold", "", ""},
		{"contribution added", impl, contributes},
		{"contribution removed", impl, plain},
	})
}

// RoomConflictStrategyReplaceOnFk reads a DAO whose @Insert names REPLACE,
// whatever spells it: here a same-package typealias Insert and const val
// REPLACE, with no Room import in the DAO. Adding or removing the conflict
// strategy there must re-run the rule (#1925).
func TestWarmCrossFindingsFollowAliasedRoomInsertEdits(t *testing.T) {
	const dao = "app/src/main/java/com/example/PetDao.kt"
	const replaces = "package com.example\n\ninterface PetDao {\n    @Insert(onConflict = REPLACE)\n    fun insert(pet: Pet)\n}\n"
	const plain = "package com.example\n\ninterface PetDao {\n    @Insert\n    fun insert(pet: Pet)\n}\n"
	runWarmCrossSteps(t, "RoomConflictStrategyReplaceOnFk", true, map[string]string{
		"app/src/main/java/com/example/Aliases.kt": "package com.example\n\nimport androidx.room.OnConflictStrategy\n\ntypealias Insert = androidx.room.Insert\n\nconst val REPLACE = OnConflictStrategy.REPLACE\n",
		"app/src/main/java/com/example/Pet.kt":     "package com.example\n\nimport androidx.room.Entity\nimport androidx.room.ForeignKey\n\n@Entity(foreignKeys = [ForeignKey(entity = Owner::class, parentColumns = [\"id\"], childColumns = [\"ownerId\"])])\nclass Pet(val ownerId: Long)\n\nclass Owner\n",
		dao:                                        replaces,
	}, []warmCrossStep{
		{"cold", "", ""},
		{"conflict strategy removed", dao, plain},
		{"conflict strategy added back", dao, replaces},
	})
}

// ComposeParameterOrder reads same-package Java classes that shadow a default-imported functional type (#1821), and
// whether they are annotated @FunctionalInterface, so a Java-only edit that adds or drops the shadow or its
// annotation must change its warm findings as a fresh run does; so must adding or dropping, in another file, a
// same-package FunctionalInterface that the bare annotation then names instead of java.lang's (#2097).
func TestWarmComposeParameterOrderFollowsJavaShadow(t *testing.T) {
	const shadow = "package demo.shadow;\n\npublic class Function0<T> {}\n"
	const functional = "package demo.shadow;\n\n@FunctionalInterface\npublic interface Function0<T> {\n    T invoke();\n}\n"
	const unrelated = "package demo.shadow;\n\npublic class Unrelated {}\n"
	const annotation = "src/demo/shadow/Annotations.kt"
	const noAnnotation = "package demo.shadow\n"
	const ownAnnotation = "package demo.shadow\n\nannotation class FunctionalInterface\n"
	files := map[string]string{
		annotation: noAnnotation,
		"src/demo/shadow/Shadow.kt": "package demo.shadow\n\nimport androidx.compose.runtime.Composable\n" +
			"import androidx.compose.ui.Modifier\n\n@Composable\n" +
			"fun ShadowedLast(text: String, modifier: Modifier = Modifier, block: Function0<Unit>) {\n" +
			"    println(text + modifier + block)\n}\n",
		"src/demo/shadow/Function0.java": shadow,
	}
	steps := []warmCrossStep{
		{"cold", "", ""},
		{"drop Java shadow", "src/demo/shadow/Function0.java", unrelated},
		{"restore Java shadow", "src/demo/shadow/Function0.java", shadow},
		{"drop Java shadow again", "src/demo/shadow/Function0.java", unrelated},
		{"restore Java shadow", "src/demo/shadow/Function0.java", shadow},
		{"annotate Java shadow", "src/demo/shadow/Function0.java", functional},
		{"unannotate Java shadow", "src/demo/shadow/Function0.java", shadow},
		{"annotate Java shadow again", "src/demo/shadow/Function0.java", functional},
		{"add same-package FunctionalInterface", annotation, ownAnnotation},
		{"drop same-package FunctionalInterface", annotation, noAnnotation},
	}
	// With a plain shadow, Function0<Unit> is a plain class, so the trailing
	// parameter is out of order; without the shadow, or with a
	// @FunctionalInterface one, it is a trailing function, unless that annotation
	// is the package's own.
	want := []string{"Shadow.kt:7", "", "Shadow.kt:7", "", "Shadow.kt:7", "", "Shadow.kt:7", "", "Shadow.kt:7", ""}
	t.Run("default rules", func(t *testing.T) {
		runWarmCrossStepsWant(t, "ComposeParameterOrder", nil, false, files, steps, want)
	})
	t.Run("ComposeParameterOrder only", func(t *testing.T) {
		runWarmCrossStepsWant(t, "ComposeParameterOrder", nil, true, files, steps, want)
	})
}

// ComposeRedundantComposable resolves a parameter's type through the nested classifiers of the enclosing class's
// superclass, declared in another file (#2087), so adding or dropping that nested class must change the warm
// findings as a fresh run does.
func TestWarmComposeRedundantComposableFollowsInheritedNestedClass(t *testing.T) {
	const base = "src/demo/Base.kt"
	const nested = "package demo\n\nimport androidx.compose.runtime.Composable\n\n" +
		"open class Base {\n    class B(val content: @Composable () -> Unit)\n}\n"
	const plain = "package demo\n\nopen class Base\n"
	files := map[string]string{
		"src/demo/Types.kt": "package demo\n\nclass B(val content: () -> Unit)\n",
		"src/demo/Sub.kt": "package demo\n\nimport androidx.compose.runtime.Composable\n\n" +
			"class Sub : Base() {\n    @Composable\n    fun InheritedNested(b: B) {\n        b.content()\n    }\n}\n",
		base: nested,
	}
	steps := []warmCrossStep{
		{"cold", "", ""},
		{"drop nested B", base, plain},
		{"restore nested B", base, nested},
		{"drop nested B again", base, plain},
	}
	// With Base.B, b.content() may be a composable call; without it, B is the top-level class whose content is not.
	want := []string{"", "Sub.kt:6", "", "Sub.kt:6"}
	t.Run("default rules", func(t *testing.T) {
		runWarmCrossStepsWant(t, "ComposeRedundantComposable", nil, false, files, steps, want)
	})
	t.Run("ComposeRedundantComposable only", func(t *testing.T) {
		runWarmCrossStepsWant(t, "ComposeRedundantComposable", nil, true, files, steps, want)
	})
}
