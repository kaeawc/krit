package gradlemodel

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/fsutil"
)

// writeAAR writes an exploded AAR the way Gradle's transform cache holds one and returns its
// jars/classes.jar, the entry AGP's android-classes-jar view lists.
func writeAAR(t *testing.T, root, name, pkg, rTxt string) string {
	t.Helper()
	dir := filepath.Join(root, "gradle-home", "caches", "transforms-4", "0123abcd", "transformed", name)
	jar := filepath.Join(dir, "jars", "classes.jar")
	write(t, jar, "")
	write(t, filepath.Join(dir, "AndroidManifest.xml"), `<manifest xmlns:android="http://schemas.android.com/apk/res/android" package="`+pkg+`"/>`)
	write(t, filepath.Join(dir, "R.txt"), rTxt)
	return jar
}

// withClasspath puts entries on the classpath of every source set of the project.
func withClasspath(project map[string]any, entries ...string) map[string]any {
	for _, set := range project["sourceSets"].([]any) {
		set.(map[string]any)["classpath"] = entries
	}
	return project
}

func libraryStubs(model *Model) map[string]RStub {
	out := map[string]RStub{}
	for _, stub := range model.RStubs {
		if stub.Library != "" {
			out[stub.Namespace] = stub
		}
	}
	return out
}

const materialRTxt = "int string mtrl_badge 0x7f0f0001\nint[] styleable Chip { 0x7f040001 }\nint styleable Chip_chipIcon 0\n"

// An unbuilt module's R jar would hold the R class of every Android library on its classpath; the
// AAR's classes.jar has none. Each library gets a stub from its R.txt, in its manifest package,
// attached to the source sets whose R jar is missing (#2131).
func TestAddRStubsSynthesizesLibraryRFromRTxt(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	material := writeAAR(t, root, "material-1.12.0", "com.google.android.material", materialRTxt)
	appcompatLib := filepath.Join(filepath.Dir(writeAAR(t, root, "appcompat-1.7.0", "androidx.appcompat", "int string abc_title 0x7f0f0001\n")), "libs", "extra.jar")
	write(t, appcompatLib, "")
	plainJar := filepath.Join(root, "gradle-home", "caches", "files-2.1", "g", "n", "1", "h", "n-1.jar")
	write(t, plainJar, "")
	app := withClasspath(writeAndroidProject(t, root, "app", "com.example.app", "app_title", missingRJar(root, "app")), material, appcompatLib, plainJar)
	model, notes := loadStubbed(t, writeModel(t, root, app))
	if len(notes.Warnings) > 0 {
		t.Fatalf("notes = %+v", notes)
	}
	libs := libraryStubs(model)
	if len(libs) != 2 {
		t.Fatalf("library stubs = %+v, want material and appcompat", model.RStubs)
	}
	mat := libs["com.google.android.material"]
	if mat.Project != "" || mat.Library != filepath.Dir(filepath.Dir(material)) {
		t.Errorf("material stub = %+v", mat)
	}
	src := stubSource(t, mat)
	for _, want := range []string{"package com.google.android.material;", "public static int mtrl_badge;", "public static int[] Chip;", "public static int Chip_chipIcon;"} {
		if !strings.Contains(src, want) {
			t.Errorf("material stub lacks %q:\n%s", want, src)
		}
	}
	if app := stubSource(t, stubsByProject(model)[":app"]); strings.Contains(app, "mtrl_badge") {
		t.Errorf("a non-transitive :app stub must not hold library resources:\n%s", app)
	}
	for _, kind := range []string{"main", "test"} {
		set := setOf(t, model, ":app", kind)
		for _, lib := range libs {
			if !slices.Contains(set.GeneratedSourceDirs, lib.Dir) {
				t.Errorf(":app %s generated roots %v lack %s's stub", kind, set.GeneratedSourceDirs, lib.Namespace)
			}
		}
	}
	if androidTest := setOf(t, model, ":app", "androidTest"); len(androidTest.GeneratedSourceDirs) != 0 {
		t.Errorf("androidTest lists no missing R jar, so it gets no stub: %v", androidTest.GeneratedSourceDirs)
	}
}

// A built R jar already holds the libraries' R classes: a stub would only shadow them.
func TestAddRStubsLeavesLibrariesOfABuiltModuleAlone(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	rJar := missingRJar(root, "app")
	write(t, rJar, "")
	app := withClasspath(writeAndroidProject(t, root, "app", "com.example.app", "app_title", rJar),
		writeAAR(t, root, "material-1.12.0", "com.google.android.material", materialRTxt))
	model, _ := loadStubbed(t, writeModel(t, root, app))
	if len(model.RStubs) != 0 {
		t.Fatalf("RStubs = %+v, want none", model.RStubs)
	}
}

// With transitive R classes, a module's R also holds its libraries' resources.
func TestAddRStubsMergesLibrariesWhenTransitive(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	write(t, filepath.Join(root, "gradle.properties"), "android.nonTransitiveRClass=false\n")
	app := withClasspath(writeAndroidProject(t, root, "app", "com.example.app", "app_title", missingRJar(root, "app")),
		writeAAR(t, root, "material-1.12.0", "com.google.android.material", materialRTxt))
	model, _ := loadStubbed(t, writeModel(t, root, app))
	if src := stubSource(t, stubsByProject(model)[":app"]); !strings.Contains(src, "public static int mtrl_badge;") || !strings.Contains(src, "public static int Chip_chipIcon;") {
		t.Errorf("a transitive :app stub lacks the library's resources:\n%s", src)
	}
	if len(libraryStubs(model)) != 1 {
		t.Errorf("the library keeps its own R class: %+v", model.RStubs)
	}
}

// A library whose package is a project's namespace loses to the project's own R class.
func TestAddRStubsSkipsALibraryInAProjectNamespace(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	app := withClasspath(writeAndroidProject(t, root, "app", "com.example.app", "app_title", missingRJar(root, "app")),
		writeAAR(t, root, "clash-1.0", "com.example.app", "int string clash 0x7f0f0001\n"))
	model, _ := loadStubbed(t, writeModel(t, root, app))
	if libs := libraryStubs(model); len(libs) != 0 {
		t.Fatalf("library stubs = %+v, want none", libs)
	}
}

// An R.txt edit (cold-then-warm): the warm stub matches a cold run's.
func TestAddRStubsFollowsAnRTxtChangeWarm(t *testing.T) {
	t.Setenv(fsutil.HomeEnv, t.TempDir())
	root := t.TempDir()
	jar := writeAAR(t, root, "material-1.12.0", "com.google.android.material", materialRTxt)
	dir := writeModel(t, root, withClasspath(writeAndroidProject(t, root, "app", "com.example.app", "app_title", missingRJar(root, "app")), jar))
	first, _ := loadStubbed(t, dir)
	if !strings.Contains(stubSource(t, libraryStubs(first)["com.google.android.material"]), "mtrl_badge") {
		t.Fatal("first library stub lacks its resource")
	}
	rTxt := filepath.Join(filepath.Dir(filepath.Dir(jar)), "R.txt")
	write(t, rTxt, "int string mtrl_other 0x7f0f0001\n")
	future := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(rTxt, future, future); err != nil {
		t.Fatal(err)
	}
	warm, _ := loadStubbed(t, dir)
	stubMu.Lock()
	savedStubs, savedAARs := stubMemo, aarMemo
	stubMemo, aarMemo = map[string]stubEntry{}, map[string]aarRead{}
	stubMu.Unlock()
	cold, _ := loadStubbed(t, dir)
	stubMu.Lock()
	stubMemo, aarMemo = savedStubs, savedAARs
	stubMu.Unlock()
	warmSource := stubSource(t, libraryStubs(warm)["com.google.android.material"])
	coldSource := stubSource(t, libraryStubs(cold)["com.google.android.material"])
	if warmSource != coldSource || !strings.Contains(warmSource, "mtrl_other") || strings.Contains(warmSource, "mtrl_badge") {
		t.Fatalf("warm library stub after the R.txt change:\n%s\ncold:\n%s", warmSource, coldSource)
	}
}

// A read in the same second as a same-size rewrite is not trusted: the next load reads R.txt again.
func TestLibraryRereadsAnRTxtWrittenInTheSecondOfItsRead(t *testing.T) {
	root := t.TempDir()
	jar := writeAAR(t, root, "lib-1.0", "com.example.lib", "int string aaaa 0x7f0f0001\n")
	dir := aarDirOf(jar)
	if dir == "" {
		t.Fatal("aarDirOf found no exploded AAR")
	}
	mtime := time.Now().Truncate(time.Second).Add(500 * time.Millisecond)
	rTxt := filepath.Join(dir, "R.txt")
	if err := os.Chtimes(rTxt, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	saved := aarNow
	aarNow = func() time.Time { return mtime.Add(100 * time.Millisecond) }
	defer func() { aarNow = saved }()
	if lib, ok := library(dir); !ok || !lib.symbols.Names["string"]["aaaa"] {
		t.Fatalf("first read = %+v %v", lib, ok)
	}
	write(t, rTxt, "int string bbbb 0x7f0f0001\n")
	if err := os.Chtimes(rTxt, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if lib, ok := library(dir); !ok || !lib.symbols.Names["string"]["bbbb"] {
		t.Fatalf("a same-second rewrite was trusted: %+v", lib.symbols.Names)
	}
}

func TestAARDirOfNeedsAnRTxtBesideJars(t *testing.T) {
	root := t.TempDir()
	jar := filepath.Join(root, "x", "jars", "classes.jar")
	write(t, jar, "")
	if dir := aarDirOf(jar); dir != "" {
		t.Errorf("aarDirOf without R.txt = %q", dir)
	}
	write(t, filepath.Join(root, "x", "R.txt"), "")
	if dir := aarDirOf(jar); dir != filepath.Join(root, "x") {
		t.Errorf("aarDirOf = %q", dir)
	}
	if dir := aarDirOf(filepath.Join(root, "x", "classes.jar")); dir != "" {
		t.Errorf("a jar outside jars/ = %q", dir)
	}
}
