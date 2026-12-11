package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/perf"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

var (
	parsedMissesRE   = regexp.MustCompile(`Parsing (\d+) cache-miss files`)
	resolverOnlyRE   = regexp.MustCompile(`Resolver indexes (\d+) cached files from the type-index cache; (\d+) without an entry are parsed`)
	fullParseBlockRE = regexp.MustCompile(`Parse miss-only unavailable`)
)

func logCount(t *testing.T, re *regexp.Regexp, log string, group int) int {
	t.Helper()
	m := re.FindStringSubmatch(log)
	if m == nil {
		t.Fatalf("log lacks %q:\n%s", re, log)
	}
	n, _ := strconv.Atoi(m[group])
	return n
}

// #1803: with only resolver rules active, a warm run parses its cache misses
// alone and indexes every cached file from the type-index cache, and still
// matches --no-cache, including when a declaration change re-analyzes cached
// dependents.
func TestResolverOnlyWarmRunParsesOnlyCacheMisses(t *testing.T) {
	h := newResolverHarness(t, false, map[string]string{
		"BaseView.kt": baseViewIsView, "MyView.kt": myView, "SubView.kt": subView, "Unrelated.kt": unrelated,
	})
	h.typeIndex = true
	h.run(true)

	h.wantWarmMatchesCold("unchanged")
	// wantWarmMatchesCold runs warm first, then cold; check the warm log.
	warm, _ := h.run(true)
	if fullParseBlockRE.MatchString(h.lastVerbose) {
		t.Fatalf("an unchanged warm run parsed every file:\n%s", h.lastVerbose)
	}
	if n := logCount(t, parsedMissesRE, h.lastVerbose, 1); n != 0 {
		t.Fatalf("an unchanged warm run parsed %d files, want 0", n)
	}
	if n := logCount(t, resolverOnlyRE, h.lastVerbose, 1); n != 4 {
		t.Fatalf("resolver indexed %d cached files from the type-index cache, want 4", n)
	}
	if len(warm) != 3 {
		t.Fatalf("warm findings = %v, want BaseView, MyView and SubView", warm)
	}

	h.write("BaseView.kt", strings.Replace(baseViewIsView, "= 1", "= 42", 1))
	h.run(true)
	if n := logCount(t, parsedMissesRE, h.lastVerbose, 1); n != 1 {
		t.Fatalf("a body-only edit parsed %d files, want 1", n)
	}
	h.wantWarmMatchesCold("body-only edit")

	h.write("BaseView.kt", baseViewNotView)
	if n := h.wantWarmMatchesCold("BaseView stops extending View"); n != 2 {
		t.Fatalf("re-analyzed %d cached files, want MyView and SubView", n)
	}
}

// A cached file whose type-index entry is gone is parsed with the misses, so
// the resolver still sees its declarations.
func TestResolverOnlyWarmRunParsesFilesWithoutATypeIndexEntry(t *testing.T) {
	h := newResolverHarness(t, false, map[string]string{
		"BaseView.kt": baseViewIsView, "MyView.kt": myView, "SubView.kt": subView, "Unrelated.kt": unrelated,
	})
	h.typeIndex = true
	h.run(true)
	if err := os.RemoveAll(filepath.Join(h.dir, ".krit-test", "type-index")); err != nil {
		t.Fatal(err)
	}
	h.write("BaseView.kt", baseViewNotView)
	h.run(true)
	if n := logCount(t, resolverOnlyRE, h.lastVerbose, 2); n != 3 {
		t.Fatalf("%d cached files without an entry were parsed, want 3", n)
	}
	h.write("BaseView.kt", baseViewIsView)
	h.wantWarmMatchesCold("type-index cache cleared")
}

func TestLoadResolverOnlyFilesSplitsHitsAndMisses(t *testing.T) {
	dir := t.TempDir()
	h := &resolverHarness{t: t, dir: dir}
	h.write("A.kt", "package p\n\nclass A\n")
	h.write("B.kt", "package p\n\nclass B\n")
	a, b := filepath.Join(dir, "A.kt"), filepath.Join(dir, "B.kt")
	cacheDir := filepath.Join(dir, "types")
	parsed, err := scanner.ParseFile(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	var r typeinfer.TypeResolver = typeinfer.NewResolver()
	indexer, ok := r.(interface {
		IndexFilesParallelCachedWithTracker([]*scanner.File, int, string, perf.Tracker) (int, int)
	})
	if !ok {
		t.Fatal("resolver lacks cached indexing")
	}
	indexer.IndexFilesParallelCachedWithTracker([]*scanner.File{parsed}, 1, cacheDir, nil)

	files, infos, reKotlin, reJava := loadResolverOnlyFiles(ProjectHostState{TypeIndexCacheDir: cacheDir},
		[]string{a, b, filepath.Join(dir, "Gone.kt")}, nil)
	if len(files) != 1 || files[0].Path != a || infos[a] == nil || files[0].FlatTree != nil {
		t.Fatalf("hits = %v, want A.kt as content only", files)
	}
	if strings.Join(reKotlin, ",") != b || len(reJava) != 0 {
		t.Fatalf("reparse = %v %v, want B.kt; an unreadable path is dropped", reKotlin, reJava)
	}

	// An edit changes the content key: the entry no longer serves it.
	h.write("A.kt", "package p\n\nclass A2\n")
	if files, _, reKotlin, _ := loadResolverOnlyFiles(ProjectHostState{TypeIndexCacheDir: cacheDir}, []string{a}, nil); len(files) != 0 || len(reKotlin) != 1 {
		t.Fatalf("an edited file was served from its old entry: hits %v, reparse %v", files, reKotlin)
	}
	if got := cachedPaths([]string{"a", "b"}, &cache.Result{CachedPaths: map[string]bool{"b": true}}); strings.Join(got, ",") != "b" {
		t.Fatalf("cachedPaths = %v", got)
	}
}
