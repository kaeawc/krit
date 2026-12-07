package modshard

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// answeringWorker writes a java stand-in that answers each module of its request with facts for the
// files listed for its ID. A module in noCheck gets no check response and a `FACTS <id> no-check`
// line, as krit-fir writes; every other module gets an empty one. Each run appends a line to the
// runs file beside it.
func answeringWorker(t *testing.T, files map[string][]string, noCheck map[string]string) (java, runs string) {
	t.Helper()
	return answeringWorkerKind(t, files, noCheck, "no-check")
}

// answeringWorkerKind is answeringWorker with the FACTS line kind of the modules in noCheck: "no-check"
// for a reason that repeats, "check-failed" for a fallback krit retries.
func answeringWorkerKind(t *testing.T, files map[string][]string, noCheck map[string]string, kind string) (java, runs string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake worker is a shell script")
	}
	dir := t.TempDir()
	java, runs = filepath.Join(dir, "java"), filepath.Join(dir, "runs")
	var script strings.Builder
	script.WriteString("#!/bin/sh\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = --facts-dir ]; then dir=$2; fi\n  shift\ndone\n")
	script.WriteString("echo run >> '" + runs + "'\n")
	for id, paths := range files {
		facts := map[string]any{"files": map[string]any{}}
		for _, p := range paths {
			facts["files"].(map[string]any)[p] = map[string]any{"package": "p"}
		}
		data, _ := json.Marshal(facts)
		name := strings.TrimSuffix(factsFileName(id), ".json")
		if reason, ok := noCheck[id]; ok {
			fmt.Fprintf(&script, "printf 'FACTS\\t%s\\t%s\\t%s\\n' >&2\n", id, kind, reason)
		} else {
			script.WriteString("printf '%s' '{\"succeeded\":1,\"findings\":[],\"rules\":[\"R\"],\"errorFiles\":{}}' > \"$dir/" + name + ".check.json\"\n")
		}
		script.WriteString("printf '%s' '" + string(data) + "' > \"$dir/" + name + ".json\"\n")
		fmt.Fprintf(&script, "printf 'FACTS\\t%s\\tok\\t1\\n' >&2\n", id)
	}
	if err := os.WriteFile(java, []byte(script.String()), 0o755); err != nil {
		t.Fatal(err)
	}
	return java, runs
}

func workerRuns(t *testing.T, runs string) int {
	t.Helper()
	data, err := os.ReadFile(runs)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(data), "run\n")
}

// A unit krit-fir analyzes without a check response logs why and is cached, so a warm run does not
// analyze it again; its requested files stay reported as not checked (#2285).
func TestRunCachesAndLogsAUnitWithNoCheckResponse(t *testing.T) {
	t.Setenv("KRIT_WORKER_AOT", "0")
	model, root := fixtureModel(t)
	writeModel(t, root, model)
	app := filepath.Join(root, "app", "src", "main", "kotlin", "A.kt")
	java, runs := answeringWorker(t, map[string][]string{":app:release": {app}}, map[string]string{":app:release": "the reason"})
	request, _ := json.Marshal(map[string]any{"id": 1, "files": []map[string]string{{"path": app}}, "rules": []string{"R"}})
	cache := filepath.Join(t.TempDir(), "cache")
	run := func() (Result, string) {
		var log strings.Builder
		res, err := Run(context.Background(), Input{
			ScanPaths: []string{root}, JarPath: filepath.Join(root, "krit-fir.jar"), JavaPath: java, Workers: 1,
			CacheDir: cache, OutputPath: filepath.Join(t.TempDir(), "types.json"),
			Required: []string{app}, Only: []string{app}, CheckRequest: request,
			Logf: func(format string, args ...any) { fmt.Fprintf(&log, format, args...) },
		})
		if err != nil {
			t.Fatal(err)
		}
		return res, log.String()
	}

	cold, log := run()
	if !cold.Applied || cold.AnalyzedUnits != 1 {
		t.Fatalf("cold run = %+v", cold)
	}
	if want := ":app:release wrote no check response: the reason"; !strings.Contains(log, want) {
		t.Fatalf("log lacks %q:\n%s", want, log)
	}
	var check struct{ ErrorFiles map[string]string }
	if err := json.Unmarshal(cold.Check, &check); err != nil || !strings.Contains(check.ErrorFiles[app], "not checked") {
		t.Fatalf("check = %s (%v)", cold.Check, err)
	}

	warm, _ := run()
	if !warm.Applied || warm.AnalyzedUnits != 0 || warm.CachedUnits != 1 || workerRuns(t, runs) != 1 {
		t.Fatalf("warm run = %+v after %d worker runs, want the unit cached", warm, workerRuns(t, runs))
	}
	if string(warm.Check) != string(cold.Check) {
		t.Fatalf("warm check %s, cold %s", warm.Check, cold.Check)
	}
}

// A unit with a check response keeps it: the no-check marker is not a check (#2285).
func TestFinishedUnitsSkipAUnitWithANoCheckMarker(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"k1.json", "k1.nocheck.json", "k2.json", "k2.check.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	units := []Unit{{}, {}}
	units[0].Spec.ID, units[1].Spec.ID = ":a:main", ":b:main"
	requested := map[string][]string{":a:main": {"/a/A.kt"}, ":b:main": {"/b/B.kt"}}
	if !cached(dir, "k1", true) || !cached(dir, "k2", true) {
		t.Fatal("both units should count as cached")
	}
	_, keys, rechecked := finishedUnits(dir, units, []string{"k1", "k2"}, requested)
	if len(keys) != 1 || keys[0] != "k2" || len(rechecked) != 1 || rechecked[0] != "/b/B.kt" {
		t.Fatalf("finished keys %v rechecked %v, want only the unit with a check", keys, rechecked)
	}
}

// krit-fir keys a module's facts by canonical path. Scanned through a symlink, the merged oracle is
// keyed the way the scan spells the files, so they count as covered (#2284); the canonical scan's
// units and facts are unchanged.
func TestRunThroughASymlinkCoversTheCanonicallyKeyedFacts(t *testing.T) {
	t.Setenv("KRIT_WORKER_AOT", "0")
	resolvedRoot, link, _ := writeSymlinkedModel(t, false)
	canonical := func(name string) string {
		return filepath.Join(resolvedRoot, name, "src", "main", "kotlin", strings.ToUpper(name)+".kt")
	}
	java, _ := answeringWorker(t, map[string][]string{":app:main": {canonical("app")}, ":lib:main": {canonical("lib")}}, nil)
	scan := func(root string) (Result, map[string]json.RawMessage) {
		out := filepath.Join(t.TempDir(), "types.json")
		required := []string{
			filepath.Join(root, "app", "src", "main", "kotlin", "APP.kt"),
			filepath.Join(root, "lib", "src", "main", "kotlin", "LIB.kt"),
		}
		res, err := Run(context.Background(), Input{
			ScanPaths: []string{root}, JarPath: filepath.Join(resolvedRoot, "krit-fir.jar"), JavaPath: java, Workers: 1,
			CacheDir: filepath.Join(t.TempDir(), "cache"), OutputPath: out, Required: required,
		})
		if err != nil {
			t.Fatal(err)
		}
		var merged struct {
			Files map[string]json.RawMessage `json:"files"`
		}
		data, _ := os.ReadFile(out)
		_ = json.Unmarshal(data, &merged)
		for _, f := range required {
			if merged.Files[f] == nil {
				t.Fatalf("scan of %s: no facts for %s in %v (%+v)", root, f, merged.Files, res)
			}
		}
		return res, merged.Files
	}

	viaLink, linkFiles := scan(link)
	if !viaLink.Applied || viaLink.Units != 2 || viaLink.Uncovered != 0 || len(linkFiles) != 2 {
		t.Fatalf("scan through the symlink = %+v", viaLink)
	}
	direct, directFiles := scan(resolvedRoot)
	if !direct.Applied || direct.Units != 2 || direct.Uncovered != 0 || len(directFiles) != 2 {
		t.Fatalf("canonical scan = %+v", direct)
	}
}

// A shared compile that fell back to the oracle alone may succeed on a rerun, so the unit gets no
// marker and the next scan analyzes it again (#2285).
func TestRunDoesNotCacheAUnitWhoseCheckFailed(t *testing.T) {
	t.Setenv("KRIT_WORKER_AOT", "0")
	model, root := fixtureModel(t)
	writeModel(t, root, model)
	app := filepath.Join(root, "app", "src", "main", "kotlin", "A.kt")
	java, runs := answeringWorkerKind(t, map[string][]string{":app:release": {app}},
		map[string]string{":app:release": "its shared compile fell back to the oracle alone"}, "check-failed")
	request, _ := json.Marshal(map[string]any{"id": 1, "files": []map[string]string{{"path": app}}, "rules": []string{"R"}})
	cache := filepath.Join(t.TempDir(), "cache")
	run := func() (Result, string) {
		var log strings.Builder
		res, err := Run(context.Background(), Input{
			ScanPaths: []string{root}, JarPath: filepath.Join(root, "krit-fir.jar"), JavaPath: java, Workers: 1,
			CacheDir: cache, OutputPath: filepath.Join(t.TempDir(), "types.json"),
			Required: []string{app}, Only: []string{app}, CheckRequest: request,
			Logf: func(format string, args ...any) { fmt.Fprintf(&log, format, args...) },
		})
		if err != nil {
			t.Fatal(err)
		}
		return res, log.String()
	}

	_, log := run()
	if want := ":app:release check failed, retried on the next scan"; !strings.Contains(log, want) {
		t.Fatalf("log lacks %q:\n%s", want, log)
	}
	if markers, _ := filepath.Glob(filepath.Join(cache, "*"+noCheckSuffix)); len(markers) != 0 {
		t.Fatalf("a failed check wrote markers %v", markers)
	}
	warm, _ := run()
	if warm.AnalyzedUnits != 1 || workerRuns(t, runs) != 2 {
		t.Fatalf("warm run = %+v after %d worker runs, want the unit analyzed again", warm, workerRuns(t, runs))
	}
}

// Only a unit with requested files logs and caches a no-check answer; the others had no check to answer (#2285).
func TestStoreUnitsMarksOnlyUnitsWithRequestedFiles(t *testing.T) {
	cache, facts := t.TempDir(), t.TempDir()
	units := []Unit{{}, {}, {}}
	units[0].Spec.ID, units[1].Spec.ID, units[2].Spec.ID = ":a:main", ":b:main", ":c:main"
	keyOf := map[string]string{":a:main": "ka", ":b:main": "kb", ":c:main": "kc"}
	for id := range keyOf {
		if err := os.WriteFile(filepath.Join(facts, factsFileName(id)), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	requested := map[string][]string{":a:main": {"/a/A.kt"}, ":c:main": {"/c/C.kt"}}
	noCheck := map[string]string{":a:main": "r", ":b:main": "r", ":c:main": "r"}
	failed := map[string]string{":c:main": "f"}
	if n := storeUnits(Input{CacheDir: cache}, units, keyOf, facts, true, requested, noCheck, failed); n != 0 {
		t.Fatalf("%d units failed", n)
	}
	for key, want := range map[string]bool{"ka": true, "kb": false, "kc": false} {
		if got := fileExists(filepath.Join(cache, key+noCheckSuffix)); got != want {
			t.Errorf("marker for %s = %v, want %v", key, got, want)
		}
	}
	var log strings.Builder
	logNoCheck(func(f string, a ...any) { fmt.Fprintf(&log, f, a...) }, units, requested, noCheck, failed)
	if got := log.String(); !strings.Contains(got, ":a:main wrote no check response") ||
		strings.Contains(got, ":b:main") || !strings.Contains(got, ":c:main check failed") {
		t.Fatalf("log = %q", got)
	}
}

func TestStoreUnitsDropsTheMergeMarkerWhenFactsChange(t *testing.T) {
	cache, facts := t.TempDir(), t.TempDir()
	out := filepath.Join(cache, "oracle.json")
	if err := os.WriteFile(out+".merged", []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	units := []Unit{{}}
	units[0].Spec.ID = ":a:main"
	if err := os.WriteFile(filepath.Join(facts, factsFileName(":a:main")), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := Input{CacheDir: cache, OutputPath: out}
	if n := storeUnits(in, units, map[string]string{":a:main": "ka"}, facts, false, nil, nil, nil); n != 0 {
		t.Fatalf("%d units failed", n)
	}
	if fileExists(out + ".merged") {
		t.Error("a unit stored under a reused key must invalidate the merged output's marker")
	}
}
