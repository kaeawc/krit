package typeinfer

import (
	"slices"
	"testing"

	"github.com/kaeawc/krit/internal/scanner"
)

// A Kotlin supertype written as a simple name is qualified through the
// declaring file's imports, not through any project class that happens to
// share the simple name in another package (#2009).
func TestKotlinSupertypeFollowsTheFileImportNotAProjectNamesake(t *testing.T) {
	badge := parseTestFile(t, `package com.example.views

import android.content.Context
import android.view.View

open class BadgeView(context: Context) : View(context)
`)
	fake := parseTestFile(t, `package com.example.fake

class View
`)
	other := parseTestFile(t, `package com.example.other

class Other
`)
	r := NewResolver()
	r.IndexFilesParallel([]*scanner.File{badge, fake, other}, 1)

	info := r.ClassHierarchy("com.example.views.BadgeView")
	if info == nil {
		t.Fatal("BadgeView not indexed")
	}
	if slices.Contains(info.Supertypes, "com.example.fake.View") {
		t.Fatalf("Supertypes = %v, took the unrelated com.example.fake.View", info.Supertypes)
	}
	if !slices.Contains(info.Supertypes, "android.view.View") {
		t.Fatalf("Supertypes = %v, want the imported android.view.View", info.Supertypes)
	}
	if n := countOf(info.Supertypes, "android.view.View"); n != 1 {
		t.Fatalf("Supertypes = %v, want android.view.View once", info.Supertypes)
	}
}

// A same-package class keeps resolving when the file imports nothing for
// the name, and is listed once.
func TestKotlinSupertypeStillResolvesSamePackageClass(t *testing.T) {
	base := parseTestFile(t, `package com.example.views

open class BaseView
`)
	child := parseTestFile(t, `package com.example.views

class ChildView : BaseView()
`)
	r := NewResolver()
	r.IndexFilesParallel([]*scanner.File{base, child}, 1)

	info := r.ClassHierarchy("com.example.views.ChildView")
	if info == nil {
		t.Fatal("ChildView not indexed")
	}
	if !slices.Equal(info.Supertypes, []string{"com.example.views.BaseView"}) {
		t.Fatalf("Supertypes = %v, want [com.example.views.BaseView]", info.Supertypes)
	}
}

// A class nested in an enclosing class shadows an import of the same
// simple name.
func TestKotlinSupertypePrefersEnclosingClassMember(t *testing.T) {
	file := parseTestFile(t, `package com.example.views

import android.view.View

class Screen {
    open class View
    class Header : View()
}
`)
	r := NewResolver()
	r.IndexFilesParallel([]*scanner.File{file}, 1)

	info := r.ClassHierarchy("Header")
	if info == nil {
		t.Fatal("Header not indexed")
	}
	// Nested classes carry flat FQNs (pkg.Name) with Outer naming the
	// enclosing class.
	nested := r.ClassHierarchy("com.example.views.View")
	if nested == nil || nested.Outer != "com.example.views.Screen" {
		t.Fatalf("nested View = %+v, want Outer com.example.views.Screen", nested)
	}
	if !slices.Equal(info.Supertypes, []string{"com.example.views.View"}) {
		t.Fatalf("Supertypes = %v, want the nested Screen.View (com.example.views.View)", info.Supertypes)
	}
}

func countOf(list []string, s string) int {
	n := 0
	for _, v := range list {
		if v == s {
			n++
		}
	}
	return n
}
