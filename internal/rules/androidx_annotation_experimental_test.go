package rules

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"testing"

	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// A file-level opt-in covers every use in the file, and a same-named local function is not the marked API.
func TestUnsafeOptInUsageFileOptInAndLookalike(t *testing.T) {
	dir := t.TempDir()
	sources := map[string]string{
		"src/main/kotlin/a/Marker.kt": `package a

import androidx.annotation.RequiresOptIn

@RequiresOptIn
annotation class Exp

@Exp
fun marked() = 1
`,
		"src/main/kotlin/b/FileOptIn.kt": `@file:androidx.annotation.OptIn(markerClass = [a.Exp::class])
package b

import a.marked

fun use() = marked()
`,
		"src/main/kotlin/c/Lookalike.kt": `package c

fun marked() = 2

fun use() = marked()
`,
		"src/main/kotlin/d/Unopted.kt": `package d

import a.marked

fun use() = marked()
`,
	}
	var files []*scanner.File
	for rel, src := range sources {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := scanner.ParseFile(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	for _, r := range api.Registry {
		if r.ID != "UnsafeOptInUsageError" {
			continue
		}
		collector := scanner.NewFindingCollector(0)
		r.Check(&api.Context{ParsedFiles: files, Collector: collector, Rule: r})
		got := collector.Columns().Findings()
		if len(got) != 1 || filepath.Base(got[0].File) != "Unopted.kt" {
			t.Fatalf("want only d/Unopted.kt, got %v", got)
		}
		return
	}
	t.Fatal("UnsafeOptInUsageError not registered")
}

// A marked top-level function a star import brings in is the marked API (#1826), unless Kotlin binds the name first:
// a function of the same name in the file's own package, in any file, wins over a star import.
func TestUnsafeOptInUsageStarImportedTopLevelFunction(t *testing.T) {
	dir := t.TempDir()
	sources := map[string]string{
		"src/main/kotlin/a/Marker.kt": `package a

import androidx.annotation.RequiresOptIn

@RequiresOptIn
annotation class Exp

@Exp
fun marked() = 1
`,
		"src/main/kotlin/e/Star.kt": `package e

import a.*

fun use() = marked()
`,
		"src/main/kotlin/f/Decl.kt": `package f

fun marked() = 3
`,
		"src/main/kotlin/p/Prop.kt": `package p

val marked = 4
`,
		"src/main/kotlin/p/StarShadowedByProperty.kt": `package p

import a.*

fun use() = marked()
`,
		"src/main/kotlin/f/StarShadowed.kt": `package f

import a.*

fun use() = marked()
`,
		"src/main/kotlin/g/OtherStar.kt": `package g

import b.*

fun use() = marked()
`,
	}
	var files []*scanner.File
	for rel, src := range sources {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := scanner.ParseFile(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	for _, r := range api.Registry {
		if r.ID != "UnsafeOptInUsageError" {
			continue
		}
		collector := scanner.NewFindingCollector(0)
		r.Check(&api.Context{ParsedFiles: files, Collector: collector, Rule: r})
		got := collector.Columns().Findings()
		if len(got) != 1 || filepath.Base(got[0].File) != "Star.kt" {
			t.Fatalf("want only e/Star.kt, got %v", got)
		}
		return
	}
	t.Fatal("UnsafeOptInUsageError not registered")
}

// A Java type reference to a marked class is reported once, as a type; the class of a construction (with or without
// type arguments) is reported with the construction, and a class's own type parameter named like a marked class, an
// import and an unrelated same-named type are not references (#1826).
func TestUnsafeOptInUsageJavaTypeReferences(t *testing.T) {
	dir := t.TempDir()
	sources := map[string]string{
		"a/Exp.java": `package a;

import androidx.annotation.RequiresOptIn;

@RequiresOptIn
public @interface Exp {}
`,
		"a/Box.java": `package a;

@Exp
public class Box<T> {
    public Box() {}
}
`,
		"app/Use.java": `package app;

import a.Box;

class Use<Box> {
    a.Box<String> qualified;
    Box<String> viaTypeParameter;

    void f(Box<String> p) {}

    <Box> void g(Box p) {}
}
`,
		"app3/Plain.java": `package app3;

class Plain {
    Box<String> unimported;
}
`,
		"app2/Use.java": `package app2;

import a.Box;

class Use {
    Box<String> field;

    void make() {
        Box<String> local = new Box<String>();
    }
}
`,
	}
	var files []*scanner.File
	for rel, src := range sources {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := scanner.ParseJavaFile(context.Background(), path)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	for _, r := range api.Registry {
		if r.ID != "UnsafeOptInUsageError" {
			continue
		}
		collector := scanner.NewFindingCollector(0)
		r.Check(&api.Context{ParsedFiles: files, Collector: collector, Rule: r})
		var got []string
		for _, f := range collector.Columns().Findings() {
			got = append(got, filepath.Base(filepath.Dir(f.File))+":"+strconv.Itoa(f.Line)+":"+strconv.Itoa(f.Col))
		}
		sort.Strings(got)
		// app2: the field type (6:5), the local's type (9:9) and the construction (9:29), each once.
		if want := []string{"app2:6:5", "app2:9:29", "app2:9:9"}; !reflect.DeepEqual(got, want) {
			t.Fatalf("findings = %v, want %v", got, want)
		}
		return
	}
	t.Fatal("UnsafeOptInUsageError not registered")
}
