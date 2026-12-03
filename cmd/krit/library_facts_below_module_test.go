package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// A scan below a module's root reads that module's declared dependencies, as a scan of the project or the module
// does: a dependency-gated rule reported nothing there, though the facts' fingerprint then also has to cover the
// module's build script so a warm run follows an edit to it (#2037).
func TestLibraryFactsOfTheModuleBelowWhichTheScanLies(t *testing.T) {
	repo := shortTempDir(t)
	writeRepoFile(t, repo, "settings.gradle.kts", "include(\":app\")\n")
	build := func(dep string) {
		writeRepoFile(t, repo, "app/build.gradle.kts", "plugins { id(\"com.android.application\") }\n\ndependencies {\n"+dep+"}\n")
	}
	build("    implementation(\"androidx.webkit:webkit:1.18.0\")\n")
	writeRepoFile(t, repo, "app/src/main/java/com/example/C.kt",
		"package com.example\n\nclass C : android.webkit.WebViewClient()\n")
	below := filepath.Join(repo, "app", "src", "main", "java")
	args := []string{"--enable-rules", "MissingOnRenderProcessGone"}

	root := parityFindings(t, repo, false, append(args, repo)...)
	if !strings.Contains(root, "MissingOnRenderProcessGone") {
		t.Fatalf("a scan of the project lacks the finding: %s", root)
	}
	if got := parityFindings(t, repo, false, append(args, below)...); !strings.Contains(got, "MissingOnRenderProcessGone") {
		t.Fatalf("a scan below the module lacks the finding its dependency gates: %s", got)
	}

	// Cold, then warm after an edit that changes only the module's build script.
	scan := func() string { return cliFindings(t, repo, append(args, below)...) }
	if first := scan(); !strings.Contains(first, "MissingOnRenderProcessGone") {
		t.Fatalf("the first cached run lacks the finding: %s", first)
	}
	build("")
	want := parityFindings(t, repo, false, append(args, below)...)
	if strings.Contains(want, "MissingOnRenderProcessGone") {
		t.Fatalf("a cold run after dropping the dependency still reports: %s", want)
	}
	if got := scan(); got != want {
		t.Fatalf("a warm run after the build script edit differs from a cold run:\nwarm: %s\ncold: %s", got, want)
	}
}
