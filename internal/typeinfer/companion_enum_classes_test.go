package typeinfer

import (
	"testing"

	"github.com/kaeawc/krit/internal/scanner"
)

// Classes declared in a companion object or after an enum's entries are
// indexed, with the enclosing class krit-fir names them by: the companion's
// name, or Companion when it has none, and the enum itself (#1944). The
// companion's own functions stay members, not bare-name functions.
func TestClassesInCompanionObjectsAndEnumBodiesAreIndexed(t *testing.T) {
	file := parseTestFile(t, `package com.example

open class Base

class Outer {
    companion object {
        open class Inner : Base()
        fun create(): Outer = Outer()
    }
}

class O2 {
    companion object Factory {
        class Built
    }
}

enum class E {
    ONE;

    open class InEnum : Base()
}

enum class F {
    TWO;

    companion object {
        class InEnumCompanion : Base()
    }
}
`)
	r := NewResolver()
	r.IndexFilesParallel([]*scanner.File{file}, 1)

	for _, tc := range []struct{ name, outer string }{
		{"Inner", "com.example.Outer.Companion"},
		{"Built", "com.example.O2.Factory"},
		{"InEnum", "com.example.E"},
		{"InEnumCompanion", "com.example.F.Companion"},
	} {
		info := r.ClassHierarchy("com.example." + tc.name)
		if info == nil {
			t.Errorf("%s is not indexed", tc.name)
			continue
		}
		if !info.IsNested || info.Outer != tc.outer {
			t.Errorf("%s: IsNested=%v Outer=%q, want nested in %q", tc.name, info.IsNested, info.Outer, tc.outer)
		}
	}
	if info := r.ClassHierarchy("com.example.Inner"); info != nil && len(info.Supertypes) != 1 {
		t.Errorf("Inner supertypes = %v, want [Base]", info.Supertypes)
	}
	if r.HasFunction("create") || r.HasFunction("com.example.create") {
		t.Error("a companion function was indexed as a bare-name function")
	}
}
