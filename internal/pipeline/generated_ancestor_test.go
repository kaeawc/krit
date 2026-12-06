package pipeline

import (
	"context"
	"path/filepath"
	"sort"
	"sync/atomic"
	"testing"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/config"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// A project checked out under a folder named "generated" keeps its files;
// a generated folder inside the project is still skipped (#2242).
func TestGeneratedAncestorAboveProjectDoesNotSkipFiles(t *testing.T) {
	for _, marked := range []bool{true, false} {
		project := filepath.Join(t.TempDir(), "generated", "app")
		if marked {
			writeKt(t, filepath.Join(project, "settings.gradle.kts"), "")
		}
		source := filepath.Join(project, "src", "main", "kotlin", "Foo.kt")
		generated := filepath.Join(project, "build", "generated", "ksp", "Gen.kt")
		writeKt(t, source, "class Foo\n")
		writeKt(t, generated, "class Gen\n")
		parsed, err := (ParsePhase{}).Run(context.Background(), ParseInput{
			Paths:       []string{project},
			KotlinPaths: []string{source, generated},
			ActiveRules: []*api.Rule{},
		})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, f := range parsed.KotlinFiles {
			got = append(got, f.Path)
		}
		sort.Strings(got)
		if len(got) != 1 || got[0] != source {
			t.Errorf("marked=%t: parsed %v, want only %s", marked, got, source)
		}
	}
}

func TestIsGeneratedSourcePathUnderReadsBelowOutermostRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "generated", "repo")
	module := filepath.Join(root, "app")
	cases := []struct {
		path string
		want bool
	}{
		{filepath.Join(module, "src", "Foo.kt"), false},
		{filepath.Join(module, "build", "generated", "Gen.kt"), true},
		{filepath.Join(root, "generated", "Top.kt"), true},
		// Outside every root: the whole path is read, as before.
		{filepath.Join(filepath.Dir(root), "other", "Foo.kt"), true},
	}
	for _, tc := range cases {
		if got := IsGeneratedSourcePathUnder(tc.path, []string{module, root}, nil); got != tc.want {
			t.Errorf("IsGeneratedSourcePathUnder(%q) = %t, want %t", tc.path, got, tc.want)
		}
	}
	if !IsGeneratedSourcePathUnder(filepath.Join(module, "src", "Foo.kt"), nil, nil) {
		t.Error("IsGeneratedSourcePathUnder without roots should still read the whole path")
	}
}

// Java files of a project under a "generated" folder reach the cross-file
// index, so a Kotlin class used only from Java counts as referenced (#2242).
func TestGeneratedAncestorKeepsJavaInCrossFileIndex(t *testing.T) {
	project := filepath.Join(t.TempDir(), "generated", "app")
	writeKt(t, filepath.Join(project, "settings.gradle.kts"), "")
	kt := filepath.Join(project, "src", "main", "kotlin", "Widget.kt")
	java := filepath.Join(project, "src", "main", "java", "Caller.java")
	writeKt(t, kt, "class Widget\n")
	writeKt(t, java, "package a;\npublic class Caller { Widget w = new Widget(); }\n")
	kotlinFile, err := scanner.ParseFile(context.Background(), kt)
	if err != nil {
		t.Fatal(err)
	}
	out, err := IndexPhase{SkipAndroid: true, SkipModules: true}.Run(context.Background(), IndexInput{
		ParseResult: ParseResult{
			Paths:       []string{project},
			KotlinFiles: []*scanner.File{kotlinFile},
		},
		BuildCodeIndex:     true,
		CrossFileJavaPaths: []string{java},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.JavaFiles) != 1 {
		t.Fatalf("JavaFiles = %d, want 1", len(out.JavaFiles))
	}
	if out.CodeIndex == nil || !out.CodeIndex.IsReferencedOutsideFile("Widget", kt) {
		t.Fatal("Widget is used from Caller.java but the cross-file index has no outside reference")
	}
}

// A project under a "generated" folder is analysed both with nil KotlinPaths
// (the daemon's cold start) and with the CLI's collected paths, and the
// second run hits the analysis cache instead of re-dispatching (#2242).
func TestGeneratedAncestorDaemonPathAnalysesAndWarmRunHitsCache(t *testing.T) {
	for _, daemon := range []bool{true, false} {
		t.Run(map[bool]string{true: "daemon", false: "cli"}[daemon], func(t *testing.T) {
			runGeneratedAncestorWarmRun(t, daemon)
		})
	}
}

func runGeneratedAncestorWarmRun(t *testing.T, daemon bool) {
	project := filepath.Join(t.TempDir(), "generated", "app")
	writeKt(t, filepath.Join(project, "settings.gradle.kts"), "")
	writeKt(t, filepath.Join(project, "src", "A.kt"), "package test\n\nclass A\n")
	writeKt(t, filepath.Join(project, "src", "B.kt"), "package test\n\nclass B\n")
	writeKt(t, filepath.Join(project, "build", "generated", "ksp", "Gen.kt"), "package test\n\nclass Gen\n")
	cachePath := filepath.Join(t.TempDir(), "krit.cache")
	var kotlinPaths []string
	if !daemon {
		collected, err := scanner.CollectKotlinFiles([]string{project}, nil)
		if err != nil {
			t.Fatal(err)
		}
		kotlinPaths = collected
	}
	var calls int64
	rule := api.FakeRule("ClassDecl",
		api.WithNodeTypes("class_declaration"),
		api.WithSeverity(api.SeverityWarning),
		api.WithCheck(func(ctx *api.Context) {
			atomic.AddInt64(&calls, 1)
			ctx.EmitAt(int(ctx.Node.StartRow)+1, 1, "class declared")
		}),
	)
	run := func() ProjectResult {
		t.Helper()
		res, err := RunProject(context.Background(), ProjectInput{
			Args: ProjectArgs{
				Config:      config.NewConfig(),
				Paths:       []string{project},
				KotlinPaths: kotlinPaths,
				ActiveRules: []*api.Rule{rule},
				Format:      "json",
				Version:     "test",
			},
			Host: ProjectHostState{
				AnalysisCache:         cache.Load(cachePath),
				AnalysisCacheFilePath: cachePath,
				AnalysisCacheLookup:   true,
			},
		})
		if err != nil {
			t.Fatalf("RunProject: %v", err)
		}
		return res
	}

	// settings.gradle.kts, A.kt and B.kt; Gen.kt is generated.
	if first := run(); first.FilesScanned != 3 || atomic.LoadInt64(&calls) != 2 {
		t.Fatalf("cold run scanned=%d calls=%d, want scanned=3 calls=2", first.FilesScanned, calls)
	}
	// The parse-skip path counts the caller's unfiltered paths, so only the
	// daemon run has a stable warm FilesScanned.
	if second := run(); daemon && second.FilesScanned != 3 {
		t.Fatalf("warm run FilesScanned=%d, want 3", second.FilesScanned)
	}
	if got := atomic.LoadInt64(&calls); got != 2 {
		t.Fatalf("warm run re-dispatched cached files; calls=%d want 2", got)
	}
}
