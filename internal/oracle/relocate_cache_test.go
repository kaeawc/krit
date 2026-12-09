package oracle

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/buildid"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/gradlemodel"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/store"
)

// relocationRepo is a checkout at root whose dependency jar and krit-fir jar
// live under home, the two locations a CI agent can change between builds.
// A depends on B, B on C; D depends on nothing. classes is a class-output
// directory on the classpath, inside the checkout.
type relocationRepo struct {
	root, home, src, classes, jar, fir string
	a, b, c, d                         string
}

func newRelocationRepo(t *testing.T, root, home string) relocationRepo {
	t.Helper()
	r := relocationRepo{root: root, home: home, src: filepath.Join(root, "app", "src")}
	r.classes = filepath.Join(root, "lib", "build", "classes")
	r.jar, r.fir = filepath.Join(home, "caches", "dep.jar"), filepath.Join(home, "krit-fir.jar")
	r.a, r.b, r.c, r.d = filepath.Join(r.src, "A.kt"), filepath.Join(r.src, "B.kt"), filepath.Join(r.src, "C.kt"), filepath.Join(r.src, "D.kt")
	for path, content := range map[string]string{
		r.a: "package demo\nfun a() = b()\n", r.b: "package demo\nfun b() = c()\n",
		r.c: "package demo\nfun c() = 1\n", r.d: "package demo\nfun d() = 2\n",
		filepath.Join(r.classes, "demo", "Lib.class"): "class bytes",
		r.jar: "dependency jar bytes", r.fir: "fir jar bytes",
	} {
		if _, err := os.Stat(path); err == nil {
			continue // restored from another checkout
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (r relocationRepo) classpath() []string { return []string{r.jar, r.classes} }

// facts are what the fake krit-fir reports for path in this checkout: A's
// verdicts rest on a smart cast of a property declared in B.
func (r relocationRepo) facts(path string) *File {
	f := &File{Package: "demo"}
	if path == r.a {
		f.Diagnostics = []*Diagnostic{{FactoryName: "USELESS_CAST", Severity: "WARNING", Line: 2, Col: 9, SmartCastDecls: []string{r.b}}}
		f.Expressions = map[string]*ExpressionType{
			"2:9":  {Type: "kotlin.Int", SmartCastDecls: []string{r.b, UnknownSmartCastDeclaration}},
			"2:13": {Type: "kotlin.Int"},
		}
	}
	return f
}

func (r relocationRepo) deps(path string) []string {
	switch path {
	case r.a:
		return []string{r.b}
	case r.b:
		return []string{r.c}
	}
	return nil
}

// fakeAnalyzer stands in for krit-fir: it records every miss list it is given
// and answers with r's facts and direct dependency edges.
func (r relocationRepo) fakeAnalyzer(requests *[][]string) func(string, []string, []string, string, string, string, bool, perf.Tracker, InvocationOptions) (*Data, *CacheDepsFile, bool, error) {
	return func(_ string, _ []string, misses []string, _, _, _ string, _ bool, _ perf.Tracker, _ InvocationOptions) (*Data, *CacheDepsFile, bool, error) {
		*requests = append(*requests, slices.Sorted(slices.Values(misses)))
		fresh := &Data{Version: 1, Files: map[string]*File{}, Dependencies: map[string]*Class{}}
		deps := &CacheDepsFile{Version: 1, Files: map[string]*CacheDepsEntry{}}
		for _, p := range misses {
			fresh.Files[p] = r.facts(p)
			deps.Files[p] = &CacheDepsEntry{DepPaths: r.deps(p)}
		}
		return fresh, deps, false, nil
	}
}

// invoke runs the cached oracle over r the way the pipeline does: the store
// scope is bound under the repository root, then InvokeCachedWithOptions.
// relocationMode is how a run stores its entries: the legacy per-file layout, the store written in line,
// or the store written by the async CacheWriter, as the CLI writes it.
type relocationMode struct{ store, async bool }

func (r relocationRepo) invoke(t *testing.T, mode relocationMode, out string) *Data {
	t.Helper()
	useStore := mode.store
	opts := InvocationOptions{Backend: BackendFIR, Classpath: r.classpath()}
	if mode.async {
		writer := NewCacheWriter(2)
		opts.CacheWriter = writer
		defer func() {
			if err := writer.Flush(context.Background()); err != nil {
				t.Fatal(err)
			}
			_ = writer.Close()
		}()
	}
	var s *store.FileStore
	if useStore {
		s = store.New(filepath.Join(r.root, ".krit", "store"))
		release := BindStoreScope(s, NewStoreScopeWithSettingsAt(r.root, BackendFIR, r.fir, r.classpath(), "", gradlemodel.KotlinSettings{}))
		defer release()
	}
	if _, err := InvokeCachedWithOptions(r.fir, []string{r.src}, r.root, out, "", false, s, opts); err != nil {
		t.Fatal(err)
	}
	data, err := readOracleJSON(out)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// uncached is the oracle an uncached run of the fake gives for r.
func (r relocationRepo) uncached() *Data {
	out := &Data{Version: 1, Files: map[string]*File{}, Dependencies: map[string]*Class{}}
	for _, p := range []string{r.a, r.b, r.c, r.d} {
		out.Files[p] = r.facts(p)
	}
	return out
}

// copyCheckout copies src to dst, .krit/ included, like a CI cache restore
// into a fresh checkout.
func copyCheckout(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func useFakeAnalyzer(t *testing.T, analyzer func(string, []string, []string, string, string, string, bool, perf.Tracker, InvocationOptions) (*Data, *CacheDepsFile, bool, error)) {
	t.Helper()
	prior := missAnalyzer
	missAnalyzer = analyzer
	t.Cleanup(func() { missAnalyzer = prior })
}

func assertOracleEqual(t *testing.T, what string, got, want *Data) {
	t.Helper()
	g, _ := json.Marshal(got.Files)
	w, _ := json.Marshal(want.Files)
	if string(g) != string(w) {
		t.Fatalf("%s differs from the uncached oracle:\n got %s\nwant %s", what, g, w)
	}
}

// #1662: a .krit/ written by one CI agent and restored into a checkout at
// another absolute path, with the jars under another GRADLE_USER_HOME, serves
// every unchanged file's oracle facts from the cache, spelled for the new
// checkout; an edit there still invalidates the files that depend on it.
func TestOracleCacheHitsAfterRelocatingCheckoutAndJars(t *testing.T) {
	for name, mode := range map[string]relocationMode{
		"legacy": {}, "store": {store: true}, "store-async-writer": {store: true, async: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(fsutil.StateDirEnv, "")
			base := t.TempDir()
			first := newRelocationRepo(t, filepath.Join(base, "agent-1", "repo"), filepath.Join(base, "home-1"))
			var requests [][]string
			useFakeAnalyzer(t, first.fakeAnalyzer(&requests))
			cold := first.invoke(t, mode, filepath.Join(base, "out-1.json"))
			if len(requests) != 1 {
				t.Fatalf("seed run: analyzer runs = %d, want 1", len(requests))
			}
			assertOracleEqual(t, "seed run", cold, first.uncached())
			// Unchanged, in place: everything hits.
			first.invoke(t, mode, filepath.Join(base, "out-1b.json"))
			if len(requests) != 1 {
				t.Fatalf("warm run in place re-ran the analyzer: %v", requests[1:])
			}

			copyCheckout(t, first.root, filepath.Join(base, "agent-2", "repo"))
			copyCheckout(t, first.home, filepath.Join(base, "home-2"))
			second := newRelocationRepo(t, filepath.Join(base, "agent-2", "repo"), filepath.Join(base, "home-2"))
			if err := os.RemoveAll(first.root); err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(first.home); err != nil {
				t.Fatal(err)
			}
			useFakeAnalyzer(t, second.fakeAnalyzer(&requests))
			warm := second.invoke(t, mode, filepath.Join(base, "out-2.json"))
			if len(requests) != 1 {
				t.Fatalf("relocated run re-ran the analyzer for %v: the restored cache missed", requests[1:])
			}
			assertOracleEqual(t, "relocated warm run", warm, second.uncached())
			for path, f := range warm.Files {
				if strings.HasPrefix(path, first.root) {
					t.Fatalf("a relocated hit is keyed by the old checkout: %s", path)
				}
				for _, d := range f.Diagnostics {
					for _, decl := range d.SmartCastDecls {
						if strings.HasPrefix(decl, first.root) {
							t.Fatalf("a relocated diagnostic names the old checkout: %s", decl)
						}
					}
				}
			}

			// Editing C, which B and (through B) A depend on, invalidates
			// exactly those three; D stays a hit.
			if err := os.WriteFile(second.c, []byte("package demo\nfun c() = 3\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			second.invoke(t, mode, filepath.Join(base, "out-3.json"))
			if len(requests) != 2 {
				t.Fatalf("an edited dependency after relocation was served from the cache (runs %v)", requests)
			}
			if want := []string{second.a, second.b, second.c}; !reflect.DeepEqual(requests[1], want) {
				t.Fatalf("misses after editing C = %v, want %v", requests[1], want)
			}
		})
	}
}

// A dependency jar with other bytes under the new GRADLE_USER_HOME is a
// different input: every file misses.
func TestOracleCacheMissesAfterRelocatingWithChangedJar(t *testing.T) {
	t.Setenv(fsutil.StateDirEnv, "")
	base := t.TempDir()
	first := newRelocationRepo(t, filepath.Join(base, "agent-1", "repo"), filepath.Join(base, "home-1"))
	var requests [][]string
	useFakeAnalyzer(t, first.fakeAnalyzer(&requests))
	first.invoke(t, relocationMode{store: true}, filepath.Join(base, "out-1.json"))
	copyCheckout(t, first.root, filepath.Join(base, "agent-2", "repo"))
	if err := os.MkdirAll(filepath.Join(base, "home-2", "caches"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "home-2", "caches", "dep.jar"), []byte("another dependency"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := newRelocationRepo(t, filepath.Join(base, "agent-2", "repo"), filepath.Join(base, "home-2"))
	useFakeAnalyzer(t, second.fakeAnalyzer(&requests))
	second.invoke(t, relocationMode{store: true}, filepath.Join(base, "out-2.json"))
	if len(requests) != 2 || len(requests[1]) != 4 {
		t.Fatalf("a different dependency jar was served from the cache (runs %v)", requests)
	}
}

// The freshness gate reads the closures the run wrote: after relocation a
// changed file still pulls in its dependents, spelled for the new checkout.
func TestExpandStaleOraclePathsAfterRelocation(t *testing.T) {
	t.Setenv(fsutil.StateDirEnv, "")
	base := t.TempDir()
	first := newRelocationRepo(t, filepath.Join(base, "agent-1", "repo"), filepath.Join(base, "home-1"))
	var requests [][]string
	useFakeAnalyzer(t, first.fakeAnalyzer(&requests))
	first.invoke(t, relocationMode{store: true}, filepath.Join(base, "out-1.json"))
	copyCheckout(t, first.root, filepath.Join(base, "agent-2", "repo"))
	copyCheckout(t, first.home, filepath.Join(base, "home-2"))
	second := newRelocationRepo(t, filepath.Join(base, "agent-2", "repo"), filepath.Join(base, "home-2"))
	if err := os.RemoveAll(first.root); err != nil {
		t.Fatal(err)
	}
	cacheDir, err := CacheDir(second.root)
	if err != nil {
		t.Fatal(err)
	}
	// The gate finds the jar the run was given, as an installed jar would be.
	t.Setenv(BackendFIR.JarEnvVar(), second.fir)
	s := store.New(filepath.Join(second.root, ".krit", "store"))
	all := []string{second.a, second.b, second.c, second.d}
	got := ExpandStaleOraclePaths(s, cacheDir, all, []string{second.c}, ExpansionScope{Classpath: second.classpath(), Root: second.root})
	if want := []string{second.a, second.b, second.c}; !reflect.DeepEqual(got, want) {
		t.Fatalf("stale paths after relocation = %v, want %v", got, want)
	}
}

// types.json keys files by absolute path. Restored into another checkout with
// its modification time kept (as a tar-based CI cache does), it must not
// satisfy a scan there now that the scope no longer changes with the paths.
func TestTypesJSONDoesNotFollowARelocatedCheckout(t *testing.T) {
	t.Setenv(fsutil.StateDirEnv, "")
	base := t.TempDir()
	first := newRelocationRepo(t, filepath.Join(base, "agent-1", "repo"), filepath.Join(base, "home-1"))
	scope := NewStoreScopeWithSettingsAt(first.root, BackendFIR, first.fir, first.classpath(), "", gradlemodel.KotlinSettings{})
	types := filepath.Join(first.root, ".krit", "types.json")
	if err := os.MkdirAll(filepath.Dir(types), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(types, []byte(`{"files":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RecordTypesFactsForPaths(types, []string{first.root}, scope); err != nil {
		t.Fatal(err)
	}
	if !TypesJSONSatisfiesForPaths(types, scope, buildid.Token(), []string{first.root}) {
		t.Fatal("types.json rejected in its own checkout")
	}
	info, err := os.Stat(types)
	if err != nil {
		t.Fatal(err)
	}
	copyCheckout(t, first.root, filepath.Join(base, "agent-2", "repo"))
	copyCheckout(t, first.home, filepath.Join(base, "home-2"))
	second := newRelocationRepo(t, filepath.Join(base, "agent-2", "repo"), filepath.Join(base, "home-2"))
	moved := filepath.Join(second.root, ".krit", "types.json")
	if err := os.Chtimes(moved, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	movedScope := NewStoreScopeWithSettingsAt(second.root, BackendFIR, second.fir, second.classpath(), "", gradlemodel.KotlinSettings{})
	if movedScope.versionHex() != scope.versionHex() {
		t.Fatal("the relocated checkout must share the oracle cache scope")
	}
	if TypesJSONSatisfiesForPaths(moved, movedScope, buildid.Token(), []string{second.root}) {
		t.Fatal("types.json keyed by the old checkout's paths satisfied a scan of the new one")
	}
}

func TestCacheEntryPathsRoundTripUnderRoot(t *testing.T) {
	root := filepath.Join(string(filepath.Separator)+"work", "repo")
	outside := filepath.Join(string(filepath.Separator)+"elsewhere", "Gen.kt")
	inside := filepath.Join(root, "src", "B.kt")
	diag := &Diagnostic{FactoryName: "USELESS_CAST", SmartCastDecls: []string{inside, outside, UnknownSmartCastDeclaration}}
	entry := &CacheEntry{
		FilePath:   filepath.Join(root, "src", "A.kt"),
		FileResult: &File{Diagnostics: []*Diagnostic{diag}},
		Closure:    CacheClosure{DepPaths: []string{inside, outside}},
	}
	stored := storedCacheEntry(root, entry)
	if want := []string{"src/B.kt", filepath.ToSlash(outside)}; !reflect.DeepEqual(stored.Closure.DepPaths, want) {
		t.Fatalf("stored closure = %v, want %v", stored.Closure.DepPaths, want)
	}
	if want := []string{"src/B.kt", filepath.ToSlash(outside), UnknownSmartCastDeclaration}; !reflect.DeepEqual(stored.FileResult.Diagnostics[0].SmartCastDecls, want) {
		t.Fatalf("stored smart-cast decls = %v, want %v", stored.FileResult.Diagnostics[0].SmartCastDecls, want)
	}
	if stored.FilePath != entry.FilePath {
		t.Fatalf("FilePath must stay as written, got %s", stored.FilePath)
	}
	if !reflect.DeepEqual(diag.SmartCastDecls, []string{inside, outside, UnknownSmartCastDeclaration}) || entry.Closure.DepPaths[0] != inside {
		t.Fatal("storing an entry rewrote the shared facts")
	}
	moved := filepath.Join(string(filepath.Separator)+"ci", "agent-2", "repo")
	resolved := resolvedCacheEntry(moved, stored)
	if want := []string{filepath.Join(moved, "src", "B.kt"), outside}; !reflect.DeepEqual(resolved.Closure.DepPaths, want) {
		t.Fatalf("resolved closure = %v, want %v", resolved.Closure.DepPaths, want)
	}
	if want := []string{filepath.Join(moved, "src", "B.kt"), outside, UnknownSmartCastDeclaration}; !reflect.DeepEqual(resolved.FileResult.Diagnostics[0].SmartCastDecls, want) {
		t.Fatalf("resolved smart-cast decls = %v, want %v", resolved.FileResult.Diagnostics[0].SmartCastDecls, want)
	}
	if stored.FileResult.Diagnostics[0].SmartCastDecls[0] != "src/B.kt" {
		t.Fatal("resolving an entry rewrote the stored one")
	}
	if storedCacheEntry("", entry) != entry || resolvedCacheEntry("", entry) != entry {
		t.Fatal("root \"\" must keep entries as written")
	}
}

// A class directory on the classpath is keyed by its path relative to the
// repository root, so the scope survives relocation; a jar by content alone.
func TestClasspathScopeTokenIsRootRelative(t *testing.T) {
	base := t.TempDir()
	a := newRelocationRepo(t, filepath.Join(base, "a", "repo"), filepath.Join(base, "home-a"))
	b := newRelocationRepo(t, filepath.Join(base, "b", "repo"), filepath.Join(base, "home-b"))
	if classpathScopeToken(a.root, a.classpath()) != classpathScopeToken(b.root, b.classpath()) {
		t.Fatal("the same classpath at another root changed the scope token")
	}
	if LegacyEntryDirAt(a.root, "c", gradlemodel.KotlinSettings{}, a.classpath()) != LegacyEntryDirAt(b.root, "c", gradlemodel.KotlinSettings{}, b.classpath()) {
		t.Fatal("the same classpath at another root moved the legacy entry directory")
	}
	if err := os.WriteFile(filepath.Join(b.classes, "demo", "Lib.class"), []byte("other class bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if classpathScopeToken(a.root, a.classpath()) == classpathScopeToken(b.root, b.classpath()) {
		t.Fatal("changed class directory contents kept the scope token")
	}
}
