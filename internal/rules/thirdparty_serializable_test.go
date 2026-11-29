package rules_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

const serializableUsageWantMessage = "Don't use Serializable: it's brittle, relies on reflection and doesn't work well with " +
	"Kotlin. Implement Parcelable or use a safer serialization mechanism."

func serializableUsageRule(t *testing.T) (*api.Rule, *rules.SerializableUsageRule) {
	t.Helper()
	for _, r := range api.Registry {
		if r.ID == "SerializableUsage" {
			return r, r.Implementation.(*rules.SerializableUsageRule)
		}
	}
	t.Fatal("SerializableUsage not registered")
	return nil, nil
}

// runSerializableUsage runs the rule over a project of the given files (relative path -> source), with a source
// resolver indexed over all of them as the pipeline builds it, and returns `path:line:col` for each finding, sorted.
// A nil resolver runs the rule as `--no-type-inference` does.
func runSerializableUsage(t *testing.T, srcs map[string]string, withResolver bool) []string {
	t.Helper()
	rule, _ := serializableUsageRule(t)
	dir := t.TempDir()
	var files []*scanner.File
	var rels []string
	for rel, src := range srcs {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		var file *scanner.File
		var err error
		if strings.HasSuffix(rel, ".java") {
			file, err = scanner.ParseJavaFile(context.Background(), path)
		} else {
			file, err = scanner.ParseFile(context.Background(), path)
		}
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
		rels = append(rels, rel)
	}
	var resolver typeinfer.TypeResolver
	if withResolver {
		r := typeinfer.NewResolver()
		r.IndexFilesParallel(files, 1)
		resolver = r
	}
	d := rules.NewDispatcher([]*api.Rule{rule}, resolver)
	var out []string
	for i, file := range files {
		cols := d.Run(file)
		for _, f := range cols.Findings() {
			if f.Message != serializableUsageWantMessage {
				t.Errorf("unexpected message %q", f.Message)
			}
			out = append(out, fmt.Sprintf("%s:%d:%d", rels[i], f.Line, f.Col))
		}
	}
	sort.Strings(out)
	return out
}

func readFixture(t *testing.T, parts ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(append([]string{fixtureRoot(t)}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// The fixtures report exactly these declarations, at the name, with and without the resolver for the ones whose
// other supertypes are standard types.
func TestSerializableUsageFixtures(t *testing.T) {
	for _, tc := range []struct {
		name, kind, file string
		want, noResolver []string
	}{
		{"kotlin positive", "positive", "SerializableUsage.kt",
			[]string{":9:12", ":11:8", ":13:7", ":15:7", ":18:11", ":22:7", ":24:7", ":31:7", ":33:7",
				":40:11", ":42:18", ":45:5", ":48:34"},
			// Without the resolver the source supertype Base cannot be placed.
			[]string{":9:12", ":11:8", ":13:7", ":15:7", ":18:11", ":22:7", ":24:7", ":33:7",
				":40:11", ":42:18", ":45:5", ":48:34"}},
		{"java positive", "positive", "SerializableUsage.java",
			[]string{":5:14", ":6:16", ":8:16", ":10:16", ":12:10", ":14:13"},
			[]string{":5:14", ":6:16", ":8:16", ":10:16", ":12:10", ":14:13"}},
		{"kotlin negative", "negative", "SerializableUsage.kt", nil, nil},
		{"java negative", "negative", "SerializableUsage.java", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rel := "src/main/java/" + tc.file
			srcs := map[string]string{rel: readFixture(t, tc.kind, "slack-lint", tc.file)}
			for _, withResolver := range []bool{true, false} {
				want := tc.want
				if !withResolver {
					want = tc.noResolver
				}
				var expected []string
				for _, w := range want {
					expected = append(expected, rel+w)
				}
				sort.Strings(expected)
				if got := runSerializableUsage(t, srcs, withResolver); !slices.Equal(got, expected) {
					t.Errorf("resolver=%t: want %v, got %v", withResolver, expected, got)
				}
			}
		})
	}
}

// Only a name that resolves to java.io's interface counts: a local lookalike, kotlinx.serialization's annotation,
// an unimported simple name, or a wildcard import that a same-package class shadows does not.
func TestSerializableUsageSupertypeProof(t *testing.T) {
	for _, tc := range []struct {
		name string
		srcs map[string]string
		want int
	}{
		{"kotlin local interface", map[string]string{"a/A.kt": "package a\n\ninterface Serializable\n\nclass A : Serializable\n"}, 0},
		{"kotlin same-package lookalike in another file", map[string]string{
			"a/Serializable.kt": "package a\n\ninterface Serializable\n",
			"a/A.kt":            "package a\n\nclass A : Serializable\n"}, 0},
		{"kotlin unimported name", map[string]string{"a/A.kt": "package a\n\nclass A : Serializable\n"}, 0},
		{"kotlin nested lookalike shadows the import", map[string]string{
			"a/A.kt": "package a\n\nimport java.io.Serializable\n\nclass Outer {\n  interface Serializable\n  class A : Serializable\n}\n"}, 0},
		{"kotlin nested lookalike is not in scope outside its class", map[string]string{
			"a/A.kt": "package a\n\nimport java.io.Serializable\n\nclass Outer {\n  class Serializable\n}\n\nclass AfterNested : Serializable\n\nclass Sibling {\n  class Inner : Serializable\n}\n"}, 2},
		{"kotlin own nested lookalike", map[string]string{
			"a/A.kt": "package a\n\nimport java.io.Serializable\n\nclass A : Serializable {\n  interface Serializable\n}\n"}, 0},
		{"kotlin local lookalike in an enclosing function", map[string]string{
			"a/A.kt": "package a\n\nimport java.io.Serializable\n\nfun f() {\n  class Serializable\n  class A : Serializable\n}\n\nclass B : Serializable\n"}, 1},
		{"kotlinx annotation import", map[string]string{
			"a/A.kt": "package a\n\nimport kotlinx.serialization.Serializable\n\n@Serializable\ndata class A(val x: Int)\n\nclass B : Serializable\n"}, 0},
		{"kotlin wildcard import", map[string]string{"a/A.kt": "package a\n\nimport java.io.*\n\nclass A : Serializable\n"}, 1},
		{"kotlin wildcard import shadowed by the package", map[string]string{
			"a/Serializable.kt": "package a\n\ninterface Serializable\n",
			"a/A.kt":            "package a\n\nimport java.io.*\n\nclass A : Serializable\n"}, 0},
		{"kotlin typealias", map[string]string{"a/A.kt": "package a\n\ntypealias Ser = java.io.Serializable\n\nclass A : Ser\n"}, 0},
		{"java local interface", map[string]string{"a/A.java": "package a;\n\ninterface Serializable {}\n\nclass A implements Serializable {}\n"}, 0},
		{"java same-package lookalike in another file", map[string]string{
			"a/Serializable.java": "package a;\n\npublic interface Serializable {}\n",
			"a/A.java":            "package a;\n\nclass A implements Serializable {}\n"}, 0},
		{"java nested lookalike shadows the import", map[string]string{
			"a/A.java": "package a;\n\nimport java.io.Serializable;\n\nclass Outer {\n  interface Serializable {}\n  static class A implements Serializable {}\n}\n"}, 0},
		{"java nested lookalike is not in scope outside its class", map[string]string{
			"a/A.java": "package a;\n\nimport java.io.Serializable;\n\nclass Outer {\n  interface Serializable {}\n}\n\nclass After implements Serializable {}\n"}, 1},
		{"kotlin interfaces", map[string]string{
			"a/A.kt": "package a\n\nimport java.io.Serializable\n\ninterface I : Serializable\n\nsealed interface S : java.io.Serializable\n\nfun interface F : Serializable {\n  fun f()\n}\n\nclass Impl : I\n"}, 3},
		{"java interface", map[string]string{
			"a/A.java": "package a;\n\ninterface I extends java.io.Serializable {}\n\nclass Impl implements I {}\n"}, 1},
		{"kotlin enum and annotation class", map[string]string{
			"a/A.kt": "package a\n\nimport java.io.Serializable\n\nenum class E : Serializable { X }\n\nannotation class Ann\n"}, 0},
		{"kotlin companion objects", map[string]string{
			"a/A.kt": "package a\n\nimport java.io.Serializable\n\nclass A {\n  companion object : Serializable\n}\n\nclass B {\n  companion object Named : Serializable\n}\n"}, 2},
		{"anonymous objects are not checked", map[string]string{
			"a/A.kt":   "package a\n\nimport java.io.Serializable\n\nval x = object : Serializable {}\n",
			"a/B.java": "package a;\n\nclass B {\n  Object x = new java.io.Serializable() {};\n}\n"}, 0},
		{"java wildcard import", map[string]string{"a/A.java": "package a;\n\nimport java.io.*;\n\nclass A implements Serializable {}\n"}, 1},
		{"java fully qualified", map[string]string{"a/A.java": "package a;\n\nclass A implements java.io.Serializable {}\n"}, 1},
		{"java annotation type", map[string]string{"a/A.java": "package a;\n\nimport java.io.Serializable;\n\n@interface A {}\n"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := runSerializableUsage(t, tc.srcs, true); len(got) != tc.want {
				t.Errorf("want %d findings, got %v", tc.want, got)
			}
		})
	}
}

// A supertype declared in another file is followed through the resolver: a Parcelable ancestor, or one krit cannot
// place, makes the rule abstain. A subclass of a Serializable source class is not reported.
func TestSerializableUsageCrossFileSupertypes(t *testing.T) {
	const child = "package a\n\nimport java.io.Serializable\n\nclass Child : Base(), Serializable\n"
	const javaChild = "package a;\n\nimport java.io.Serializable;\n\nclass Child extends Base implements Serializable {}\n"
	for _, tc := range []struct {
		name string
		srcs map[string]string
		want []string
	}{
		{"plain kotlin base", map[string]string{"a/Base.kt": "package a\n\nopen class Base\n", "a/Child.kt": child},
			[]string{"a/Child.kt:5:7"}},
		{"parcelable kotlin base", map[string]string{
			"a/Base.kt":  "package a\n\nimport android.os.Parcelable\n\nabstract class Base : Parcelable\n",
			"a/Child.kt": child}, nil},
		{"parcelable kotlin grandparent", map[string]string{
			"a/Root.kt":  "package a\n\nimport android.os.Parcelable\n\nabstract class Root : Parcelable\n",
			"a/Base.kt":  "package a\n\nabstract class Base : Root()\n",
			"a/Child.kt": child}, nil},
		{"base extends a library class", map[string]string{
			"a/Base.kt":  "package a\n\nimport com.thirdparty.Model\n\nopen class Base : Model()\n",
			"a/Child.kt": child}, nil},
		{"base in another package", map[string]string{
			"b/Base.kt":  "package b\n\nopen class Base : Comparable<Base> {\n  override fun compareTo(other: Base) = 0\n}\n",
			"a/Child.kt": "package a\n\nimport b.Base\nimport java.io.Serializable\n\nclass Child : Base(), Serializable\n"},
			[]string{"a/Child.kt:6:7"}},
		{"subclass of a serializable class", map[string]string{
			"a/Base.kt":  "package a\n\nimport java.io.Serializable\n\nopen class Base : Serializable\n",
			"a/Child.kt": "package a\n\nclass Child : Base()\n"},
			[]string{"a/Base.kt:5:12"}},
		{"plain java base", map[string]string{"a/Base.java": "package a;\n\nclass Base {}\n", "a/Child.java": javaChild},
			[]string{"a/Child.java:5:7"}},
		{"parcelable java base", map[string]string{
			"a/Base.java":  "package a;\n\nimport android.os.Parcelable;\n\nabstract class Base implements Parcelable {}\n",
			"a/Child.java": javaChild}, nil},
		{"parcelable kotlin base with a source android.os.Parcelable", map[string]string{
			"android/os/Parcelable.kt": "package android.os\n\ninterface Parcelable\n",
			"a/Base.kt":                "package a\n\nimport android.os.Parcelable\n\nabstract class Base : Parcelable\n",
			"a/Child.kt":               child}, nil},
		{"direct parcelable with a source android.os.Parcelable", map[string]string{
			"android/os/Parcelable.java": "package android.os;\n\npublic interface Parcelable {}\n",
			"a/Both.java":                "package a;\n\nimport android.os.Parcelable;\nimport java.io.Serializable;\n\nabstract class Both implements Serializable, Parcelable {}\n",
			"a/Both.kt":                  "package a\n\nimport android.os.Parcelable\nimport java.io.Serializable\n\nabstract class KtBoth : Parcelable, Serializable\n"}, nil},
		{"java base extends a java.lang type", map[string]string{
			"a/Base.java":  "package a;\n\nclass Base extends Exception {}\n",
			"a/Child.java": javaChild}, []string{"a/Child.java:5:7"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := runSerializableUsage(t, tc.srcs, true); !slices.Equal(got, tc.want) {
				t.Errorf("want %v, got %v", tc.want, got)
			}
		})
	}
}

// The packages option matches the file's package declaration and its subpackages; empty checks every package.
func TestSerializableUsagePackages(t *testing.T) {
	_, r := serializableUsageRule(t)
	t.Cleanup(func() { r.Packages = nil })
	srcs := map[string]string{
		"com/example/feature/A.kt": "package com.example.feature\n\nimport java.io.Serializable\n\nclass A : Serializable\n",
		"org/other/B.java":         "package org.other;\n\nimport java.io.Serializable;\n\nclass B implements Serializable {}\n",
		"Default.kt":               "import java.io.Serializable\n\nclass D : Serializable\n",
	}
	for _, tc := range []struct {
		name     string
		packages []string
		want     []string
	}{
		{"empty", nil, []string{"Default.kt:3:7", "com/example/feature/A.kt:5:7", "org/other/B.java:5:7"}},
		{"parent package", []string{"com.example"}, []string{"com/example/feature/A.kt:5:7"}},
		{"exact package with a trailing dot", []string{"com.example.feature."}, []string{"com/example/feature/A.kt:5:7"}},
		{"segment prefix does not match", []string{"com.ex", "org.oth"}, nil},
		{"several", []string{"org.other", "com.example"}, []string{"com/example/feature/A.kt:5:7", "org/other/B.java:5:7"}},
		{"no match", []string{"net.app"}, nil},
		{"only blank entries", []string{"", "  ", "."}, []string{"Default.kt:3:7", "com/example/feature/A.kt:5:7", "org/other/B.java:5:7"}},
		{"blank entries beside a prefix", []string{"", "org.other"}, []string{"org/other/B.java:5:7"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r.Packages = tc.packages
			if got := runSerializableUsage(t, srcs, true); !slices.Equal(got, tc.want) {
				t.Errorf("want %v, got %v", tc.want, got)
			}
		})
	}
}

// The rule runs on test sources too, as Lint's TEST_SOURCES scope does.
func TestSerializableUsageTestSources(t *testing.T) {
	srcs := map[string]string{"src/test/java/a/ATest.kt": "package a\n\nimport java.io.Serializable\n\nclass Payload : Serializable\n"}
	if got := runSerializableUsage(t, srcs, true); len(got) != 1 {
		t.Errorf("want one finding in a test source, got %v", got)
	}
}

// Where SerializableUsage reports a Kotlin class or object that names `Serializable`,
// SerialVersionUIDInSerializableClass, which reads the same supertype list, treats it as Serializable too.
func TestSerializableUsageAgreesWithSerialVersionUID(t *testing.T) {
	src := readFixture(t, "positive", "slack-lint", "SerializableUsage.kt")
	file := parseInline(t, src)
	usage := map[int]bool{}
	for _, f := range runRuleByNameOnFile(t, "SerializableUsage", file) {
		usage[f.Line] = true
	}
	uid := map[int]bool{}
	for _, f := range runRuleByNameOnFile(t, "SerialVersionUIDInSerializableClass", file) {
		uid[f.Line] = true
	}
	lines := strings.Split(src, "\n")
	for line := range usage {
		// SerialVersionUIDInSerializableClass matches the written name `Serializable` only, as detekt does, and skips
		// interfaces and companion objects, which cannot or need not hold the field.
		text := lines[line-1]
		if strings.Contains(text, " Serializable") && !strings.Contains(text, "interface ") &&
			!strings.Contains(text, "companion ") && !uid[line] {
			t.Errorf("line %d: SerializableUsage reports a Serializable class SerialVersionUIDInSerializableClass does not", line)
		}
	}
	if len(usage) == 0 {
		t.Fatal("no SerializableUsage findings")
	}
}

// A nested type an enclosing class inherits from its supertypes wins over the import in both languages, as an
// unqualified MeasureSpec does inside a custom View (#2052). The supertype may be in the file or in another one.
func TestSerializableUsageInheritedNestedTypes(t *testing.T) {
	const imp = "package a\n\nimport java.io.Serializable\n\n"
	for _, tc := range []struct {
		name string
		srcs map[string]string
		want []string
	}{
		{"kotlin same-file superclass", map[string]string{
			"a/A.kt": imp + "open class Base {\n  interface Serializable\n}\n\nclass Sub : Base() {\n  class Inner : Serializable\n}\n"}, nil},
		{"kotlin superclass in another file", map[string]string{
			"a/Base.kt": "package a\n\nopen class Base {\n  interface Serializable\n}\n",
			"a/Sub.kt":  imp + "class Sub : Base() {\n  class Inner : Serializable\n}\n"}, nil},
		{"kotlin grandparent in another file", map[string]string{
			"a/Root.kt": "package a\n\nopen class Root {\n  interface Serializable\n}\n",
			"a/Base.kt": "package a\n\nopen class Base : Root()\n",
			"a/Sub.kt":  imp + "class Sub : Base() {\n  class Inner : Serializable\n}\n"}, nil},
		{"kotlin inherited through an interface", map[string]string{
			"a/A.kt": imp + "interface Holder {\n  interface Serializable\n}\n\nclass Sub : Holder {\n  companion object : Serializable\n}\n"}, nil},
		{"kotlin outer class's superclass", map[string]string{
			"a/A.kt": imp + "open class Base {\n  interface Serializable\n}\n\nclass Sub : Base() {\n  class Mid {\n    class Inner : Serializable\n  }\n}\n"}, nil},
		{"java same-file superclass", map[string]string{
			"a/A.java": "package a;\n\nimport java.io.Serializable;\n\nclass Base {\n  interface Serializable {}\n}\n\nclass Sub extends Base {\n  static class Inner implements Serializable {}\n}\n"}, nil},
		{"java superclass in another file", map[string]string{
			"a/Base.java": "package a;\n\npublic class Base {\n  public interface Serializable {}\n}\n",
			"a/Sub.java":  "package a;\n\nimport java.io.Serializable;\n\nclass Sub extends Base {\n  static class Inner implements Serializable {}\n}\n"}, nil},
		{"enclosing class's supertype is a same-file typealias", map[string]string{
			"a/A.kt": imp + "typealias Base = Any\n\nclass Sub : Base() {\n  class Inner : Serializable\n}\n"}, nil},
		// A supertype no source class declares, in the package or a wildcard-imported one, is a library class, which
		// is taken to declare no nested Serializable (#2065 review).
		{"unimported supertype no source class declares", map[string]string{
			"a/A.kt": imp + "class Sub : Unknown() {\n  class Inner : Serializable\n}\n"}, []string{"a/A.kt:6:9"}},
		{"wildcard-imported library superclass", map[string]string{
			"a/A.kt": imp + "import androidx.fragment.app.*\n\nclass MyFrag : Fragment() {\n  class State : Serializable\n}\n"},
			[]string{"a/A.kt:8:9"}},
		{"wildcard-imported source superclass with the nested type", map[string]string{
			"b/Fragment.kt": "package b\n\nopen class Fragment {\n  interface Serializable\n}\n",
			"a/A.kt":        imp + "import b.*\n\nclass MyFrag : Fragment() {\n  class State : Serializable\n}\n"}, nil},
		{"kotlin.collections superclasses", map[string]string{
			"a/A.kt": imp + "class T1 : AbstractList<Int>() {\n  override val size = 0\n  override fun get(index: Int) = 0\n  class S1 : Serializable\n}\n\n" +
				"class T2 : HashMap<String, Int>() {\n  class S2 : Serializable\n}\n\nclass T3 : ArrayList<Int>() {\n  class S3 : Serializable\n}\n"},
			[]string{"a/A.kt:12:9", "a/A.kt:16:9", "a/A.kt:8:9"}},
		{"java wildcard-imported library superclass", map[string]string{
			"a/A.java": "package a;\n\nimport android.view.*;\nimport java.io.Serializable;\n\nclass V1 extends View {\n  static class S1 implements Serializable {}\n}\n"},
			[]string{"a/A.java:7:16"}},
		// Neighbouring behaviour that must not change.
		{"superclass without the nested type", map[string]string{
			"a/Base.kt": "package a\n\nopen class Base {\n  class Other\n}\n",
			"a/Sub.kt":  imp + "class Sub : Base() {\n  class Inner : Serializable\n}\n"}, []string{"a/Sub.kt:6:9"}},
		{"library superclass", map[string]string{
			"a/A.kt": imp + "import android.app.Activity\n\nclass Screen : Activity() {\n  data class State(val id: Int) : Serializable\n}\n"}, []string{"a/A.kt:8:14"}},
		{"java library superclass", map[string]string{
			"a/A.java": "package a;\n\nimport android.app.Activity;\nimport java.io.Serializable;\n\nclass Screen extends Activity {\n  static class State implements Serializable {}\n}\n"}, []string{"a/A.java:7:16"}},
		{"enclosing superclass's ancestor is a same-package nested type", map[string]string{
			"lib/Span.java": "package lib;\n\npublic class Span {\n  public interface Layout {}\n}\n",
			"lib/Base.java": "package lib;\n\nimport android.widget.EditText;\n\npublic abstract class Base extends EditText implements Span.Layout {}\n",
			"a/A.java":      "package a;\n\nimport java.io.Serializable;\nimport lib.Base;\n\nclass Screen extends Base {\n  static class State implements Serializable {}\n}\n"},
			[]string{"a/A.java:7:16"}},
		{"sibling class's superclass is not in scope", map[string]string{
			"a/A.kt": imp + "open class Base {\n  interface Serializable\n}\n\nclass Sub : Base()\n\nclass Other {\n  class Inner : Serializable\n}\n"}, []string{"a/A.kt:12:9"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := runSerializableUsage(t, tc.srcs, true); !slices.Equal(got, tc.want) {
				t.Errorf("want %v, got %v", tc.want, got)
			}
		})
	}
}
