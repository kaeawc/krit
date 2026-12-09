package modshard

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/gradlemodel"
)

// fakeFIREnv makes this test binary act as a krit-fir module worker (TestFakeKritFirWorker).
const fakeFIREnv = "KRIT_MODSHARD_FAKE_FIR"

// moduleWorker writes a java stand-in that runs this test binary as a krit-fir module worker: each
// module gets facts for its own sources and, when one of them is requested, a check response for
// them, as krit-fir writes them.
func moduleWorker(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake worker is a shell script")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	java := filepath.Join(t.TempDir(), "java")
	quoted := "'" + strings.ReplaceAll(exe, "'", `'\''`) + "'"
	script := fmt.Sprintf("#!/bin/sh\n%s=1 exec %s -test.run='^TestFakeKritFirWorker$' -- \"$@\"\n", fakeFIREnv, quoted)
	if err := os.WriteFile(java, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return java
}

// TestFakeKritFirWorker is the module worker moduleWorker runs; it does nothing as a test.
func TestFakeKritFirWorker(t *testing.T) {
	if os.Getenv(fakeFIREnv) != "1" || !slices.Contains(os.Args, "--module-facts-file") {
		t.Skip("runs only as the fake krit-fir worker")
	}
	value := func(flag string) string {
		for i, arg := range os.Args {
			if arg == flag && i+1 < len(os.Args) {
				return os.Args[i+1]
			}
		}
		return ""
	}
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	data, err := os.ReadFile(value("--module-facts-file"))
	if err != nil {
		fail(err)
	}
	var request firchecks.AnalyzeModulesRequest
	if err := json.Unmarshal(data, &request); err != nil {
		fail(err)
	}
	requested := map[string]bool{}
	if path := value("--check-request"); path != "" {
		if data, err = os.ReadFile(path); err != nil {
			fail(err)
		}
		var check struct{ Files []struct{ Path string } }
		if err := json.Unmarshal(data, &check); err != nil {
			fail(err)
		}
		for _, f := range check.Files {
			requested[f.Path] = true
		}
	}
	dir := value("--facts-dir")
	for _, spec := range request.Modules {
		own := ownSources(spec)
		files := map[string]any{}
		checked := 0
		for _, f := range own {
			files[f] = map[string]any{"package": "p"}
			if requested[f] {
				checked++
			}
		}
		name := strings.TrimSuffix(factsFileName(spec.ID), ".json")
		if checked > 0 {
			resp, _ := json.Marshal(map[string]any{"succeeded": checked, "findings": []any{}, "rules": []string{"R"}, "errorFiles": map[string]string{}})
			if err := os.WriteFile(filepath.Join(dir, name+".check.json"), resp, 0o644); err != nil {
				fail(err)
			}
		} else if len(requested) > 0 {
			fmt.Fprintf(os.Stderr, "FACTS\t%s\tno-check\tnone of the requested files is among its sources\n", spec.ID)
		}
		facts, _ := json.Marshal(map[string]any{"files": files})
		if err := os.WriteFile(filepath.Join(dir, name+".json"), facts, 0o644); err != nil {
			fail(err)
		}
		fmt.Fprintf(os.Stderr, "FACTS\t%s\tok\t1\n", spec.ID)
	}
	os.Exit(0)
}

// A Kotlin file the FIR check requests outside every source directory, such as a spotless license
// template under the root project, is compiled by the merged session (the check's requested files
// join its sources), so a groups run covers it with a residual unit instead of reporting it as not
// checked (#2307).
func TestGroupsRunChecksARequestedFileOutsideEverySourceSet(t *testing.T) {
	t.Setenv("KRIT_WORKER_AOT", "0")
	t.Setenv(SplitJVMTargetEnv, "")
	withMemoryMB(t, 64<<10)
	root := t.TempDir()
	write := func(rel, content string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	app := write("app/src/main/kotlin/A.kt", "package p\nclass A\n")
	template := write("spotless/copyright.kt", "/*\n * Copyright $YEAR\n */\n")
	writeModel(t, root, &gradlemodel.Model{Projects: []gradlemodel.Project{
		{Path: ":", Dir: root},
		{Path: ":app", Dir: filepath.Join(root, "app"), SourceSets: []gradlemodel.SourceSet{{
			Name: "main", Kind: "main", Platform: "jvm", SourceDirs: []string{filepath.Join(root, "app", "src", "main", "kotlin")},
		}}},
	}})
	// The merged session opts in to x.Y and :app does not, so :app is a settings group of its own.
	request, _ := json.Marshal(map[string]any{
		"id": 1, "files": []map[string]string{{"path": app}, {"path": template}}, "rules": []string{"R"},
		"kotlinArgs": []string{"-opt-in=x.Y"},
	})
	var log strings.Builder
	res, err := Run(context.Background(), Input{
		ScanPaths: []string{root}, JarPath: filepath.Join(root, "krit-fir.jar"), JavaPath: moduleWorker(t), Workers: 1,
		CacheDir: filepath.Join(t.TempDir(), "cache"), OutputPath: filepath.Join(t.TempDir(), "types.json"),
		// As the pipeline passes it: the Kotlin files under the oracle's source directories.
		Required: []string{app}, CheckRequest: request, Groups: true,
		Logf: func(format string, args ...any) { fmt.Fprintf(&log, format, args...) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Applied || res.GroupUnits != 1 {
		t.Fatalf("result = %+v, want a groups run with one own group\n%s", res, log.String())
	}
	var check struct {
		Succeeded  int
		ErrorFiles map[string]string
	}
	if err := json.Unmarshal(res.Check, &check); err != nil {
		t.Fatal(err)
	}
	if reason, gated := check.ErrorFiles[template]; gated {
		t.Fatalf("%s gated as %q; want it checked by a residual unit\n%s", template, reason, log.String())
	}
	if check.Succeeded != 2 || len(check.ErrorFiles) != 0 {
		t.Fatalf("check = %s; want both requested files checked\n%s", res.Check, log.String())
	}
}

// A groups run requires every file the check requests under the scan paths, as well as the caller's
// list; other runs, and requested files outside the scan paths, keep the caller's list.
func TestRequiredFilesTakeTheGroupsCheckRequest(t *testing.T) {
	root := t.TempDir()
	inside, listed := filepath.Join(root, "spotless", "copyright.kt"), filepath.Join(root, "a", "A.kt")
	outside := filepath.Join(t.TempDir(), "Other.kt")
	request, _ := json.Marshal(map[string]any{
		"id": 1, "files": []map[string]string{{"path": inside}, {"path": outside}}, "rules": []string{"R"},
	})
	in := Input{ScanPaths: []string{root}, Required: []string{listed}, CheckRequest: request}
	if got := slices.Sorted(maps.Keys(requiredFiles(in, parseCheckContext(request)))); !slices.Equal(got, []string{listed}) {
		t.Fatalf("required without groups = %v, want the caller's list", got)
	}
	in.Groups = true
	if got, want := slices.Sorted(maps.Keys(requiredFiles(in, parseCheckContext(request)))), slices.Sorted(slices.Values([]string{inside, listed})); !slices.Equal(got, want) {
		t.Fatalf("required with groups = %v, want %v", got, want)
	}
}
