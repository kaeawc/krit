package filefacts

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/scanner"
)

const sampleKotlin = `package com.example

import android.util.Log
import kotlinx.coroutines.flow.* as F
import org.slf4j.LoggerFactory

class Greeter(private val name: String) {
    fun greet() {
        Log.d("tag", "hello ${'$'}name")
        val logger = LoggerFactory.getLogger(Greeter::class.java)
        logger.info("hi")
    }
}
`

func parseSample(t *testing.T) *scanner.File {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "Sample.kt")
	if err := os.WriteFile(path, []byte(sampleKotlin), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	file, err := scanner.ParseFile(context.Background(), path)
	if err != nil {
		t.Fatalf("ParseFile: %v", err)
	}
	return file
}

func TestImports_PopulatesFQNsWildcardsAliases(t *testing.T) {
	file := parseSample(t)
	c := NewCache()
	facts := c.Imports(file)

	if _, ok := facts.FQNs["android.util.Log"]; !ok {
		t.Fatalf("expected android.util.Log in FQNs, got %v", facts.FQNs)
	}
	if _, ok := facts.FQNs["org.slf4j.LoggerFactory"]; !ok {
		t.Fatalf("expected org.slf4j.LoggerFactory in FQNs, got %v", facts.FQNs)
	}
	if _, ok := facts.Wildcards["kotlinx.coroutines.flow.*"]; !ok {
		t.Fatalf("expected kotlinx.coroutines.flow.* in Wildcards, got %v", facts.Wildcards)
	}
	if facts.Aliases["Log"] != "android.util.Log" {
		t.Fatalf("expected alias Log -> android.util.Log, got %q", facts.Aliases["Log"])
	}
	if facts.Aliases["LoggerFactory"] != "org.slf4j.LoggerFactory" {
		t.Fatalf("expected alias LoggerFactory -> org.slf4j.LoggerFactory, got %q", facts.Aliases["LoggerFactory"])
	}
}

func TestImports_HasFQNHandlesWildcards(t *testing.T) {
	file := parseSample(t)
	facts := NewCache().Imports(file)

	if !facts.HasFQN("android.util.Log") {
		t.Fatal("expected HasFQN(android.util.Log) to be true")
	}
	if !facts.HasFQN("kotlinx.coroutines.flow.MutableStateFlow") {
		t.Fatal("expected wildcard import to cover kotlinx.coroutines.flow.MutableStateFlow")
	}
	if facts.HasFQN("kotlinx.coroutines.channels.Channel") {
		t.Fatal("did not expect wildcard import to cover kotlinx.coroutines.channels.Channel")
	}
}

func TestImports_HasAnyPrefix(t *testing.T) {
	file := parseSample(t)
	facts := NewCache().Imports(file)

	if !facts.HasAnyPrefix("org.slf4j.") {
		t.Fatal("expected org.slf4j. prefix to match")
	}
	if !facts.HasAnyPrefix("kotlinx.coroutines.flow.") {
		t.Fatal("expected wildcard to match prefix")
	}
	if facts.HasAnyPrefix("io.reactivex.") {
		t.Fatal("unrelated prefix should not match")
	}
}

func TestImports_NilCacheRecomputes(t *testing.T) {
	file := parseSample(t)
	var c *Cache
	first := c.Imports(file)
	second := c.Imports(file)
	if first == second {
		t.Fatal("nil-cache should recompute, not return same pointer")
	}
	if !first.HasFQN("android.util.Log") || !second.HasFQN("android.util.Log") {
		t.Fatal("nil-cache results should be valid")
	}
}

func TestImports_CachedReturnsSamePointer(t *testing.T) {
	file := parseSample(t)
	c := NewCache()
	a := c.Imports(file)
	b := c.Imports(file)
	if a != b {
		t.Fatal("expected cached call to return identical pointer")
	}
}

func TestReferences_IndexesIdentifiersOutsideHeaders(t *testing.T) {
	file := parseSample(t)
	c := NewCache()
	facts := c.References(file, func(file *scanner.File, idx uint32) string {
		switch file.FlatType(idx) {
		case "simple_identifier", "type_identifier":
			return file.FlatNodeText(idx)
		}
		return ""
	})

	if !facts.NameReferenced("logger") {
		t.Fatal("expected logger local variable to be referenced")
	}
	if !facts.NameReferenced("name") {
		t.Fatal("expected name parameter to be referenced")
	}
	if facts.NameReferenced("DoesNotExist") {
		t.Fatal("did not expect DoesNotExist to be referenced")
	}
}

func TestFileFact_GenericMemoization(t *testing.T) {
	file := parseSample(t)
	c := NewCache()
	calls := 0
	compute := func() int {
		calls++
		return 42
	}
	a := FileFact(c, file, "answer", compute)
	b := FileFact(c, file, "answer", compute)
	if a != 42 || b != 42 {
		t.Fatalf("want 42, got %d / %d", a, b)
	}
	if calls != 1 {
		t.Fatalf("expected one compute, got %d", calls)
	}

	other := FileFact(c, file, "different", func() string { return "x" })
	if other != "x" {
		t.Fatalf("slot independence: got %q", other)
	}

	var nilCache *Cache
	calls = 0
	_ = FileFact(nilCache, file, "answer", compute)
	_ = FileFact(nilCache, file, "answer", compute)
	if calls != 2 {
		t.Fatalf("nil cache should recompute, got %d", calls)
	}
}

func TestStringFact_KeyedByStringAndSlot(t *testing.T) {
	c := NewCache()
	calls := 0
	compute := func() int {
		calls++
		return 99
	}
	a := StringFact(c, "/path/to/dir", "gradle", compute)
	b := StringFact(c, "/path/to/dir", "gradle", compute)
	if a != 99 || b != 99 {
		t.Fatalf("want 99, got %d / %d", a, b)
	}
	if calls != 1 {
		t.Fatalf("expected one compute, got %d", calls)
	}
	_ = StringFact(c, "/other/dir", "gradle", compute)
	if calls != 2 {
		t.Fatalf("different key should miss, got %d", calls)
	}
	_ = StringFact(c, "/path/to/dir", "manifest", compute)
	if calls != 3 {
		t.Fatalf("different slot should miss, got %d", calls)
	}
	var nilCache *Cache
	calls = 0
	_ = StringFact(nilCache, "k", "s", compute)
	_ = StringFact(nilCache, "k", "s", compute)
	if calls != 2 {
		t.Fatalf("nil cache should recompute, got %d", calls)
	}
}

func TestNodeFact_KeyedByIdxAndSlot(t *testing.T) {
	file := parseSample(t)
	c := NewCache()
	calls := 0
	compute := func() int {
		calls++
		return 7
	}
	a := NodeFact(c, file, 5, "metric", compute)
	b := NodeFact(c, file, 5, "metric", compute)
	if a != 7 || b != 7 {
		t.Fatalf("want 7, got %d / %d", a, b)
	}
	if calls != 1 {
		t.Fatalf("expected one compute per (file, idx, slot), got %d", calls)
	}
	_ = NodeFact(c, file, 6, "metric", compute)
	if calls != 2 {
		t.Fatalf("different idx should miss, got %d compute calls", calls)
	}
	_ = NodeFact(c, file, 5, "other", compute)
	if calls != 3 {
		t.Fatalf("different slot should miss, got %d compute calls", calls)
	}
}

func TestFunctionDecl_CachesPerNode(t *testing.T) {
	file := parseSample(t)
	c := NewCache()

	// pick any node id; we just exercise the cache lookup path.
	const fakeIdx uint32 = 1
	calls := 0
	compute := func() *FunctionDeclFact {
		calls++
		return &FunctionDeclFact{Name: "greet", Annotations: map[string]struct{}{}}
	}
	a := c.FunctionDecl(file, fakeIdx, compute)
	b := c.FunctionDecl(file, fakeIdx, compute)
	if calls != 1 {
		t.Fatalf("expected compute to run once, got %d", calls)
	}
	if a != b {
		t.Fatal("expected cached pointer reuse")
	}

	var nilCache *Cache
	calls = 0
	x := nilCache.FunctionDecl(file, fakeIdx, compute)
	y := nilCache.FunctionDecl(file, fakeIdx, compute)
	if calls != 2 {
		t.Fatalf("nil cache should recompute on each call, got %d compute runs", calls)
	}
	if x == y {
		t.Fatal("nil cache should return distinct pointers")
	}
}

func TestMentions(t *testing.T) {
	file := parseSample(t)
	c := NewCache()
	for i := 0; i < 2; i++ {
		if !c.Mentions(file, "org.slf4j.LoggerFactory") {
			t.Fatal("expected a mention of org.slf4j.LoggerFactory")
		}
		if c.Mentions(file, "okhttp3.OkHttpClient") {
			t.Fatal("did not expect a mention of okhttp3.OkHttpClient")
		}
	}
	var nilCache *Cache
	if !nilCache.Mentions(file, "android.util.Log") {
		t.Fatal("nil cache should still search the source")
	}
}

func TestRequestFactLastsUntilForgetRequestFacts(t *testing.T) {
	c := NewCache()
	calls := 0
	compute := func() int { calls++; return calls }
	if got := RequestFact(c, "dir", "slot", compute); got != 1 {
		t.Fatalf("first RequestFact = %d, want 1", got)
	}
	if got := RequestFact(c, "dir", "slot", compute); got != 1 {
		t.Fatalf("memoized RequestFact = %d, want 1", got)
	}
	stringCalls := 0
	StringFact(c, "dir", "slot", func() int { stringCalls++; return stringCalls })
	ForgetRequestFacts(c)
	if got := RequestFact(c, "dir", "slot", compute); got != 2 {
		t.Fatalf("RequestFact after ForgetRequestFacts = %d, want a recompute (2)", got)
	}
	if got := StringFact(c, "dir", "slot", func() int { stringCalls++; return stringCalls }); got != 1 {
		t.Fatalf("StringFact after ForgetRequestFacts = %d, want the memoized 1", got)
	}
	ForgetRequestFacts(nil) // no-op
	if got := RequestFact(nil, "dir", "slot", func() int { return 7 }); got != 7 {
		t.Fatalf("nil cache RequestFact = %d, want 7", got)
	}
}

// ProjectPath memoizes per root: after SetProjectRoot moves the root, a path
// asked for under the old root is recomputed, not served from the memo.
func TestProjectPathFollowsRootChange(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	path := filepath.Join(repo, "module", "src", "Foo.kt")
	c := NewCache()
	if got := c.ProjectPath(path); got != path {
		t.Fatalf("with no root, ProjectPath(%q) = %q, want the path unchanged", path, got)
	}
	c.SetProjectRoot(repo)
	if got := c.ProjectPath(path); got != "/module/src/Foo.kt" {
		t.Fatalf("under %q, ProjectPath = %q", repo, got)
	}
	c.SetProjectRoot(filepath.Join(repo, "module"))
	if got := c.ProjectPath(path); got != "/src/Foo.kt" {
		t.Fatalf("after the root moved to module/, ProjectPath = %q", got)
	}
	var nilCache *Cache
	if got := nilCache.ProjectPath(path); got != path {
		t.Fatalf("a nil cache returned %q", got)
	}
}

// The LSP analyzes documents concurrently on one dispatcher. A RequestFact still
// computing for an earlier request must not put its pre-edit value into the
// generation a later request's ForgetRequestFacts started.
func TestRequestFactComputedAcrossForgetStaysInItsGeneration(t *testing.T) {
	c := NewCache()
	stale := RequestFact(c, "dir", "slot", func() string {
		ForgetRequestFacts(c) // a later request begins while this one reads the file
		return "before the edit"
	})
	if stale != "before the edit" {
		t.Fatalf("the earlier request got %q, want its own value", stale)
	}
	if got := RequestFact(c, "dir", "slot", func() string { return "after the edit" }); got != "after the edit" {
		t.Fatalf("the later request got %q, want a recompute", got)
	}
}

// IsProjectTestFile caches scanner.IsTestFileAt per file and recomputes it
// after the root or the test-path markers change (#2242).
func TestIsProjectTestFileMatchesScannerAndTracksInputs(t *testing.T) {
	root := filepath.Join(t.TempDir(), "test", "repo")
	t.Cleanup(func() { scanner.InitTestPaths(nil, nil) })
	c := NewCache()
	c.SetProjectRoot(root)
	files := map[string]*scanner.File{}
	for _, rel := range []string{"app/src/main/Foo.kt", "app/src/test/FooTest.kt", "spec/Bar.kt"} {
		files[rel] = &scanner.File{Path: filepath.Join(root, rel)}
	}
	check := func(stage string) {
		t.Helper()
		for rel, f := range files {
			want := scanner.IsTestFileIn(root, f.Path)
			for range 2 {
				if got := c.IsProjectTestFile(f); got != want {
					t.Errorf("%s: IsProjectTestFile(%s) = %t, want %t", stage, rel, got, want)
				}
			}
		}
	}
	check("defaults")
	if c.IsProjectTestFile(files["app/src/main/Foo.kt"]) {
		t.Error("a test folder above the root marked a main source")
	}
	scanner.InitTestPaths([]string{filepath.Join(root, "spec") + string(filepath.Separator)}, nil)
	check("configured marker")
	if !c.IsProjectTestFile(files["spec/Bar.kt"]) {
		t.Error("configured absolute marker inside the root did not match after InitTestPaths")
	}
	c.SetProjectRoot("")
	root = ""
	check("no root")
}
