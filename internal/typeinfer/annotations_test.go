package typeinfer

import (
	"slices"
	"testing"
)

func indexedClass(t *testing.T, src, name string) *ClassInfo {
	t.Helper()
	for _, ci := range IndexFileParallel(parseTestFile(t, src)).Classes {
		if ci.Name == name {
			return ci
		}
	}
	t.Fatalf("class %s not indexed", name)
	return nil
}

// Classes record their own annotations and the union of their members', resolved through the file's imports (#1620).
func TestClassAnnotationsAndMemberAnnotations(t *testing.T) {
	info := indexedClass(t, `package p

import android.webkit.JavascriptInterface
import android.webkit.JavascriptInterface as JI
import other.*

@JavascriptInterface
class Bridge(@get:JI val a: String, @param:Named val b: Int) {
    @JavascriptInterface fun go() {}
    @android.webkit.JavascriptInterface fun qualified() {}
    @Star fun starred() {}
    @get:JavascriptInterface val prop: Int = 1
    var other: Int
        @JavascriptInterface get() = 1
        @set:JavascriptInterface set(v) {}
    @field:JavascriptInterface val field: Int = 2
}
`, "Bridge")
	if want := []string{"android.webkit.JavascriptInterface"}; !slices.Equal(info.Annotations, want) {
		t.Errorf("class Annotations = %v, want %v", info.Annotations, want)
	}
	for _, want := range []string{
		"android.webkit.JavascriptInterface", "get:android.webkit.JavascriptInterface", "?other.Star", "Star",
		"param:Named", "param:?other.Named", "set:android.webkit.JavascriptInterface", "field:android.webkit.JavascriptInterface",
	} {
		if !slices.Contains(info.MemberAnnotations, want) {
			t.Errorf("MemberAnnotations lacks %q: %v", want, info.MemberAnnotations)
		}
	}
	if !slices.IsSorted(info.MemberAnnotations) || len(slices.Compact(slices.Clone(info.MemberAnnotations))) != len(info.MemberAnnotations) {
		t.Errorf("MemberAnnotations not a sorted union: %v", info.MemberAnnotations)
	}
}

func TestJavaClassAnnotationsAndMethodAnnotations(t *testing.T) {
	dir := t.TempDir()
	file := parseTempJavaFile(t, dir, "Bridge.java", `package p;

import android.webkit.JavascriptInterface;

@Deprecated
public class Bridge {
    @JavascriptInterface
    public String go() { return ""; }
    @android.webkit.JavascriptInterface
    public void other() {}
    public void plain() {}
}
`)
	var info *ClassInfo
	for _, ci := range IndexFileParallel(file).Classes {
		if ci.Name == "Bridge" {
			info = ci
		}
	}
	if info == nil {
		t.Fatal("Bridge not indexed")
	}
	if want := []string{"Deprecated"}; !slices.Equal(info.Annotations, want) {
		t.Errorf("class Annotations = %v, want %v", info.Annotations, want)
	}
	if want := []string{"android.webkit.JavascriptInterface"}; !slices.Equal(info.MemberAnnotations, want) {
		t.Errorf("MemberAnnotations = %v, want %v", info.MemberAnnotations, want)
	}
}

func TestJavaAnnotationsThroughStarImportAddCandidates(t *testing.T) {
	file := parseTempJavaFile(t, t.TempDir(), "Star.java", `package q;

import android.webkit.*;

public class Star {
    @JavascriptInterface
    public void go() {}
}
`)
	var info *ClassInfo
	for _, ci := range IndexFileParallel(file).Classes {
		if ci.Name == "Star" {
			info = ci
		}
	}
	if info == nil {
		t.Fatal("Star not indexed")
	}
	if !slices.Contains(info.MemberAnnotations, "?android.webkit.JavascriptInterface") {
		t.Errorf("MemberAnnotations = %v, want the star-import candidate", info.MemberAnnotations)
	}
}
