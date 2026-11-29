package pipeline

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/diag"
	"github.com/kaeawc/krit/internal/perf"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// writeKt is a small helper that writes a .kt file at path with content
// and fails the test on I/O error.
func writeKt(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}

func writeJavaSource(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}

func TestParsePhase_Name(t *testing.T) {
	if got := (ParsePhase{}).Name(); got != "parse" {
		t.Errorf("Name() = %q, want %q", got, "parse")
	}
}

func TestUnionNeedsOptionalResolver(t *testing.T) {
	for _, optional := range []bool{false, true} {
		caps := unionNeeds([]*api.Rule{nil, {OptionalResolver: optional}})
		if caps.Has(api.NeedsResolver) != optional {
			t.Fatalf("OptionalResolver=%v: got capabilities %v", optional, caps)
		}
	}
}

func TestParsePhase_Run_SingleFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Foo.kt")
	writeKt(t, path, "class Foo {}\n")

	in := ParseInput{
		Paths: []string{dir},
	}
	out, err := (ParsePhase{}).Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(out.KotlinFiles) != 1 {
		t.Fatalf("KotlinFiles = %d, want 1", len(out.KotlinFiles))
	}
	if len(out.ParseErrors) != 0 {
		t.Errorf("ParseErrors = %v, want empty", out.ParseErrors)
	}
	if !strings.HasSuffix(out.KotlinFiles[0].Path, "Foo.kt") {
		t.Errorf("KotlinFiles[0].Path = %q, want suffix Foo.kt", out.KotlinFiles[0].Path)
	}
}

func TestParsePhase_Run_CollectsJavaForJavaSourceRule(t *testing.T) {
	dir := t.TempDir()
	writeKt(t, filepath.Join(dir, "Foo.kt"), "class Foo {}\n")
	writeJavaSource(t, filepath.Join(dir, "Bar.java"), "class Bar {}\n")

	rule := api.FakeRule("ParsePhaseJavaSourceRule", api.WithNodeTypes("class_declaration"))
	rule.Languages = []scanner.Language{scanner.LangJava}

	out, err := (ParsePhase{}).Run(context.Background(), ParseInput{
		Paths:       []string{dir},
		ActiveRules: []*api.Rule{rule},
	})
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(out.JavaFiles) != 1 {
		t.Fatalf("JavaFiles = %d, want 1", len(out.JavaFiles))
	}
}

func TestParsePhase_Run_JavaFilesHonorExcludes(t *testing.T) {
	dir := t.TempDir()
	writeJavaSource(t, filepath.Join(dir, "src", "main", "java", "Keep.java"), "class Keep {}\n")
	writeJavaSource(t, filepath.Join(dir, "src", "excluded", "java", "Skip.java"), "class Skip {}\n")

	rule := api.FakeRule("ParsePhaseJavaExcludeRule", api.WithNodeTypes("class_declaration"))
	rule.Languages = []scanner.Language{scanner.LangJava}

	out, err := (ParsePhase{}).Run(context.Background(), ParseInput{
		Paths:       []string{dir},
		Excludes:    []string{"**/excluded/**"},
		ActiveRules: []*api.Rule{rule},
	})
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(out.JavaFiles) != 1 {
		t.Fatalf("JavaFiles = %d, want 1", len(out.JavaFiles))
	}
	if !strings.HasSuffix(out.JavaFiles[0].Path, "Keep.java") {
		t.Fatalf("JavaFiles[0] = %q, want Keep.java", out.JavaFiles[0].Path)
	}
}

func TestParsePhase_Run_GeneratedFilesSkipped(t *testing.T) {
	dir := t.TempDir()
	genPath := filepath.Join(dir, "generated", "Foo.kt")
	realPath := filepath.Join(dir, "Bar.kt")
	writeKt(t, genPath, "class Foo {}\n")
	writeKt(t, realPath, "class Bar {}\n")

	in := ParseInput{
		Paths:            []string{dir},
		IncludeGenerated: false,
	}
	out, err := (ParsePhase{}).Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(out.KotlinFiles) != 1 {
		t.Fatalf("KotlinFiles = %d, want 1 (generated must be dropped)", len(out.KotlinFiles))
	}
	if !strings.HasSuffix(out.KotlinFiles[0].Path, "Bar.kt") {
		t.Errorf("kept file = %q, want the non-generated Bar.kt", out.KotlinFiles[0].Path)
	}
}

func TestParsePhase_Run_GeneratedAllowlist_KeepsAndTagsMatchingFiles(t *testing.T) {
	dir := t.TempDir()
	// Use paths that are not under build/ (file collector prunes build/
	// at walk time). A typical case: a path the user explicitly passes
	// that points inside the generated tree, or a project that mirrors
	// generated output into a non-build dir.
	hiltPath := filepath.Join(dir, "src", "generated", "hilt", "App_HiltModules.kt")
	kspPath := filepath.Join(dir, "src", "generated", "ksp", "main", "kotlin", "Foo_Factory.kt")
	otherGenPath := filepath.Join(dir, "src", "generated", "snapshot", "Snap.kt")
	realPath := filepath.Join(dir, "src", "main", "kotlin", "Bar.kt")
	writeKt(t, hiltPath, "class App_HiltModules {}\n")
	writeKt(t, kspPath, "class Foo_Factory {}\n")
	writeKt(t, otherGenPath, "class Snap {}\n")
	writeKt(t, realPath, "class Bar {}\n")

	allowlist := []string{
		"src/generated/hilt/",
		"src/generated/ksp/",
	}
	in := ParseInput{
		Paths:                     []string{dir},
		IncludeGenerated:          false,
		IncludeGeneratedAllowlist: allowlist,
	}
	out, err := (ParsePhase{}).Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	got := map[string]bool{}
	for _, f := range out.KotlinFiles {
		got[filepath.Base(f.Path)] = f.Generated
	}
	if _, ok := got["Bar.kt"]; !ok {
		t.Errorf("hand-written Bar.kt was dropped")
	} else if got["Bar.kt"] {
		t.Errorf("Bar.kt unexpectedly tagged Generated")
	}
	if !got["App_HiltModules.kt"] {
		t.Errorf("expected Hilt-generated App_HiltModules.kt to be kept and tagged Generated; got=%v", got)
	}
	if !got["Foo_Factory.kt"] {
		t.Errorf("expected KSP-generated Foo_Factory.kt to be kept and tagged Generated; got=%v", got)
	}
	if _, kept := got["Snap.kt"]; kept {
		t.Errorf("expected non-allowlisted generated Snap.kt to be dropped; got=%v", got)
	}
}

func TestDefaultKnownSafeGenerators_NonEmpty(t *testing.T) {
	if got := DefaultKnownSafeGenerators(); len(got) == 0 {
		t.Fatal("DefaultKnownSafeGenerators() returned empty slice")
	}
}

func TestParsePhase_Run_GeneratedFilesKept_WhenFlagSet(t *testing.T) {
	dir := t.TempDir()
	genPath := filepath.Join(dir, "generated", "Foo.kt")
	realPath := filepath.Join(dir, "Bar.kt")
	writeKt(t, genPath, "class Foo {}\n")
	writeKt(t, realPath, "class Bar {}\n")

	in := ParseInput{
		Paths:            []string{dir},
		IncludeGenerated: true,
	}
	out, err := (ParsePhase{}).Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(out.KotlinFiles) != 2 {
		t.Fatalf("KotlinFiles = %d, want 2 (generated must be kept with flag set)", len(out.KotlinFiles))
	}
}

func TestParsePhase_Run_GeneratedJavaFilesSkipped(t *testing.T) {
	dir := t.TempDir()
	writeJavaSource(t, filepath.Join(dir, "generated", "Gen.java"), "class Gen {}\n")
	writeJavaSource(t, filepath.Join(dir, "Real.java"), "class Real {}\n")

	rule := api.FakeRule("ParsePhaseGeneratedJavaRule", api.WithNodeTypes("class_declaration"))
	rule.Languages = []scanner.Language{scanner.LangJava}

	out, err := (ParsePhase{}).Run(context.Background(), ParseInput{
		Paths:            []string{dir},
		ActiveRules:      []*api.Rule{rule},
		IncludeGenerated: false,
	})
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(out.JavaFiles) != 1 {
		t.Fatalf("JavaFiles = %d, want 1", len(out.JavaFiles))
	}
	if !strings.HasSuffix(out.JavaFiles[0].Path, "Real.java") {
		t.Fatalf("kept Java file = %q, want Real.java", out.JavaFiles[0].Path)
	}
}

func TestParsePhase_Run_LPTSortDescending(t *testing.T) {
	dir := t.TempDir()
	// Build three files with clearly distinct content sizes.
	short := "class A {}\n"                                // ~11 bytes
	medium := strings.Repeat("class B { val x = 1 }\n", 3) // ~66 bytes
	long := strings.Repeat("class C { val x = 1 }\n", 10)  // ~220 bytes
	writeKt(t, filepath.Join(dir, "A.kt"), short)
	writeKt(t, filepath.Join(dir, "B.kt"), medium)
	writeKt(t, filepath.Join(dir, "C.kt"), long)

	in := ParseInput{
		Paths: []string{dir},
	}
	out, err := (ParsePhase{}).Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(out.KotlinFiles) != 3 {
		t.Fatalf("KotlinFiles = %d, want 3", len(out.KotlinFiles))
	}
	for i := 0; i < len(out.KotlinFiles)-1; i++ {
		if len(out.KotlinFiles[i].Content) < len(out.KotlinFiles[i+1].Content) {
			t.Errorf("LPT order broken at %d: len(%d)=%d < len(%d)=%d",
				i,
				i, len(out.KotlinFiles[i].Content),
				i+1, len(out.KotlinFiles[i+1].Content))
		}
	}
	// Sanity check: first is the "long" file, last is the "short" file.
	if !strings.HasSuffix(out.KotlinFiles[0].Path, "C.kt") {
		t.Errorf("KotlinFiles[0] = %q, want suffix C.kt (largest)", out.KotlinFiles[0].Path)
	}
	if !strings.HasSuffix(out.KotlinFiles[len(out.KotlinFiles)-1].Path, "A.kt") {
		t.Errorf("KotlinFiles[last] = %q, want suffix A.kt (smallest)", out.KotlinFiles[len(out.KotlinFiles)-1].Path)
	}
}

func TestParsePhase_Run_BuildsSuppressionIndex(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Foo.kt")
	content := "@Suppress(\"FooRule\")\nclass X {\n    val y = 1\n}\n"
	writeKt(t, path, content)

	in := ParseInput{
		Paths: []string{dir},
	}
	out, err := (ParsePhase{}).Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(out.KotlinFiles) != 1 {
		t.Fatalf("KotlinFiles = %d, want 1", len(out.KotlinFiles))
	}
	f := out.KotlinFiles[0]
	if f.SuppressionIdx == nil {
		t.Fatal("SuppressionIdx must not be nil after Parse runs")
	}
	// Pick a byte offset inside the class body. "val y = 1" lives after the
	// "class X {\n    " prefix; binding to the literal "val y" offset makes
	// the assertion robust against minor whitespace changes.
	valOffset := bytes.Index([]byte(content), []byte("val y"))
	if valOffset < 0 {
		t.Fatal("fixture missing expected substring")
	}
	if !f.SuppressionIdx.IsSuppressed(valOffset, "FooRule", "") {
		t.Errorf("IsSuppressed(%d, FooRule) = false, want true", valOffset)
	}
}

func TestParsePhase_Run_BuildsJavaSuppressionIndex(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Foo.java")
	writeJavaSource(t, path, "@SuppressWarnings(\"JavaRule\")\nclass Foo {}\n")

	rule := api.FakeRule("ParsePhaseJavaSuppressionRule", api.WithNodeTypes("class_declaration"))
	rule.Languages = []scanner.Language{scanner.LangJava}

	out, err := (ParsePhase{}).Run(context.Background(), ParseInput{
		Paths:       []string{dir},
		ActiveRules: []*api.Rule{rule},
	})
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(out.JavaFiles) != 1 {
		t.Fatalf("JavaFiles = %d, want 1", len(out.JavaFiles))
	}
	f := out.JavaFiles[0]
	if f.Suppression == nil || f.SuppressionIdx == nil {
		t.Fatal("Java suppression filters must be populated by Parse")
	}
	if !f.Suppression.IsSuppressed("JavaRule", "", 2) {
		t.Fatal("Java @SuppressWarnings did not suppress JavaRule on the class body")
	}
}

// crossFileRule is a minimal api.Rule that declares NeedsCrossFile. Used by
// the Java-collection tests to exercise the conditional Java parse path.
func crossFileRule() *api.Rule {
	return &api.Rule{
		ID:          "X",
		Description: "t",
		NodeTypes:   nil,
		Needs:       api.NeedsCrossFile,
		Check:       func(*api.Context) {},
	}
}

func TestParsePhase_Run_CollectsJavaFiles_WhenNeedsCrossFile(t *testing.T) {
	dir := t.TempDir()
	writeKt(t, filepath.Join(dir, "Foo.kt"), "class Foo {}\n")
	javaPath := filepath.Join(dir, "Bar.java")
	if err := os.WriteFile(javaPath, []byte("class Bar {}\n"), 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", javaPath, err)
	}

	in := ParseInput{
		Paths:       []string{dir},
		ActiveRules: []*api.Rule{crossFileRule()},
	}
	out, err := (ParsePhase{}).Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if len(out.JavaFiles) != 1 {
		t.Fatalf("JavaFiles = %d, want 1", len(out.JavaFiles))
	}
	if !strings.HasSuffix(out.JavaFiles[0].Path, "Bar.java") {
		t.Errorf("JavaFiles[0].Path = %q, want suffix Bar.java", out.JavaFiles[0].Path)
	}
}

func TestParsePhase_Run_SkipsJavaFiles_WhenNoCrossFileRule(t *testing.T) {
	dir := t.TempDir()
	writeKt(t, filepath.Join(dir, "Foo.kt"), "class Foo {}\n")
	javaPath := filepath.Join(dir, "Bar.java")
	if err := os.WriteFile(javaPath, []byte("class Bar {}\n"), 0o644); err != nil {
		t.Fatalf("WriteFile %s: %v", javaPath, err)
	}

	in := ParseInput{
		Paths:       []string{dir},
		ActiveRules: nil,
	}
	out, err := (ParsePhase{}).Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: unexpected error: %v", err)
	}
	if out.JavaFiles != nil {
		t.Errorf("JavaFiles = %v, want nil when no rule needs cross-file data", out.JavaFiles)
	}
}

func TestParsePhase_Run_LoggerReceivesVerboseLine(t *testing.T) {
	dir := t.TempDir()
	writeKt(t, filepath.Join(dir, "Foo.kt"), "class Foo {}\n")

	var buf bytes.Buffer
	in := ParseInput{
		Paths:    []string{dir},
		Reporter: &diag.Reporter{Verbose: &buf},
	}
	if _, err := (ParsePhase{}).Run(context.Background(), in); err != nil {
		t.Fatalf("Run: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "verbose: Parsed") || !strings.Contains(out, "files in") {
		t.Fatalf("Reporter never received the Parsed-files line. Got: %q", out)
	}
}

func TestParsePhase_Run_NilLoggerIsNoOp(t *testing.T) {
	dir := t.TempDir()
	writeKt(t, filepath.Join(dir, "Foo.kt"), "class Foo {}\n")

	in := ParseInput{
		Paths:    []string{dir},
		Reporter: nil,
	}
	// Must not panic when Reporter is nil.
	if _, err := (ParsePhase{}).Run(context.Background(), in); err != nil {
		t.Fatalf("Run with nil Reporter: %v", err)
	}
}

func TestParsePhase_Run_TrackerRecordsParseSubPhase(t *testing.T) {
	dir := t.TempDir()
	writeKt(t, filepath.Join(dir, "Foo.kt"), "class Foo {}\n")

	tracker := perf.New(true)
	in := ParseInput{
		Paths:   []string{dir},
		Tracker: tracker,
	}
	if _, err := (ParsePhase{}).Run(context.Background(), in); err != nil {
		t.Fatalf("Run: %v", err)
	}
	entries := tracker.GetTimings()
	found := false
	for _, e := range entries {
		if e.Name == "parse" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Tracker missing 'parse' sub-phase. Got: %+v", entries)
	}
}

func TestParsePhase_Run_NilTrackerIsNoOp(t *testing.T) {
	dir := t.TempDir()
	writeKt(t, filepath.Join(dir, "Foo.kt"), "class Foo {}\n")

	in := ParseInput{
		Paths:   []string{dir},
		Tracker: nil,
	}
	// Must not panic with a nil Tracker interface value.
	if _, err := (ParsePhase{}).Run(context.Background(), in); err != nil {
		t.Fatalf("Run with nil Tracker: %v", err)
	}
}

func TestParsePhase_Run_ContextCancel(t *testing.T) {
	dir := t.TempDir()
	writeKt(t, filepath.Join(dir, "Foo.kt"), "class Foo {}\n")

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel before invocation

	in := ParseInput{
		Paths: []string{dir},
	}
	_, err := runPhase[ParseInput, ParseResult](ctx, ParsePhase{}, in)
	if err == nil {
		t.Fatal("expected error from pre-cancelled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	var pe *PhaseError
	if !errors.As(err, &pe) {
		t.Fatalf("want *PhaseError, got %T", err)
	}
	if pe.Phase != "parse" {
		t.Errorf("Phase = %q, want parse", pe.Phase)
	}
}

// TestParsePhase_Run_ResidentCache verifies the ResidentFileCache fast
// path is consulted before any disk read. A counting fake returns
// pre-baked *scanner.File pointers on hit; the test asserts the
// returned files include the cached pointers and that ParsePhase did
// not re-read the cached paths from disk.
func TestParsePhase_Run_ResidentCache(t *testing.T) {
	dir := t.TempDir()
	hotPath := filepath.Join(dir, "Hot.kt")
	coldPath := filepath.Join(dir, "Cold.kt")
	writeKt(t, hotPath, "class Hot {}\n")
	writeKt(t, coldPath, "class Cold {}\n")

	// Pre-parse Hot.kt so we can hand a real *scanner.File to the cache.
	hotFile, err := scanner.ParseFile(context.Background(), hotPath)
	if err != nil {
		t.Fatalf("pre-parse Hot.kt: %v", err)
	}

	cache := &fakeResidentCache{
		entries: map[string]*scanner.File{hotPath: hotFile},
	}

	in := ParseInput{
		Paths:         []string{dir},
		KotlinPaths:   []string{hotPath, coldPath},
		ResidentFiles: cache,
	}
	res, err := (ParsePhase{}).Run(context.Background(), in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if cache.lookups != 2 {
		t.Errorf("LookupParsedByPath calls = %d, want 2", cache.lookups)
	}
	// Cold.kt was a miss — must have been stored back into the cache.
	if cache.stores != 1 {
		t.Errorf("StoreParsed calls = %d, want 1 (Cold.kt miss)", cache.stores)
	}
	// Hot.kt must be returned by identity (same pointer the cache held).
	var foundHotByIdentity bool
	for _, f := range res.KotlinFiles {
		if f == hotFile {
			foundHotByIdentity = true
			break
		}
	}
	if !foundHotByIdentity {
		t.Errorf("ResidentFileCache hit was not returned by pointer identity")
	}
}

type fakeResidentCache struct {
	entries map[string]*scanner.File
	lookups int
	stores  int
}

func (f *fakeResidentCache) LookupParsedByPath(path string) (*scanner.File, bool) {
	f.lookups++
	file, ok := f.entries[path]
	return file, ok
}

func (f *fakeResidentCache) StoreParsed(path string, _ []byte, file *scanner.File) {
	f.stores++
	if f.entries == nil {
		f.entries = map[string]*scanner.File{}
	}
	f.entries[path] = file
}

// TestParsePhase_Run_ReportsBodyRepairs: --perf shows how often the Kotlin
// same-line-body repair re-parsed a file (#1916); a run with only clean
// files adds no entry.
func TestParsePhase_Run_ReportsBodyRepairs(t *testing.T) {
	run := func(files map[string]string) []perf.TimingEntry {
		t.Helper()
		dir := t.TempDir()
		for name, src := range files {
			writeKt(t, filepath.Join(dir, name), src)
		}
		tracker := perf.New(true)
		if _, err := (ParsePhase{}).Run(context.Background(), ParseInput{Paths: []string{dir}, Tracker: tracker}); err != nil {
			t.Fatalf("Run: %v", err)
		}
		return tracker.GetTimings()
	}
	find := func(entries []perf.TimingEntry) *perf.TimingEntry {
		for i := range entries {
			if entries[i].Name == "kotlinBodyRepair" {
				return &entries[i]
			}
		}
		return nil
	}
	clean := "class Clean {\n    fun f() = 1\n}\n"
	if e := find(run(map[string]string{"Clean.kt": clean})); e != nil {
		t.Fatalf("clean files reported a body repair: %+v", *e)
	}
	e := find(run(map[string]string{"Clean.kt": clean, "Repair.kt": "class H { companion object { val X = 1 } }\n"}))
	if e == nil {
		t.Fatal("a file needing the same-line-body repair added no kotlinBodyRepair entry")
	}
	m := e.Metrics
	if m["files"] != 1 || m["rounds"] < 1 || m["kept"] < 1 || m["kept"]+m["discarded"] != m["rounds"] {
		t.Errorf("kotlinBodyRepair metrics = %v; want files=1, rounds>=1, kept>=1, kept+discarded=rounds", m)
	}
}
