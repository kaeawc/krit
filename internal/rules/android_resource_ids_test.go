package rules_test

import (
	"testing"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/rules"
)

func idView(typ, id string, children ...*android.View) *android.View {
	attrs := map[string]string{}
	v := &android.View{Type: typ, Line: 3, Col: 3, Attributes: attrs, Children: children}
	if id != "" {
		v.ID = id
		attrs["android:id"] = id
	}
	return v
}

func layoutsIndex(layouts ...*android.Layout) *android.ResourceIndex {
	idx := emptyIndex()
	idx.LayoutVariants = layouts
	for _, l := range layouts {
		idx.Layouts[l.Name] = l
	}
	return idx
}

func TestDuplicateIdsResource_OnlyNewIDDefinitions(t *testing.T) {
	r := findResourceRule(t, "DuplicateIdsResource")
	root := idView("LinearLayout", "",
		idView("TextView", "@+id/a"), idView("TextView", "@+id/a"), idView("TextView", "@id/a"),
		idView("TextView", "@android:id/text1"), idView("TextView", "@android:id/text1"))
	got := runResourceRule(r, indexWithLayout("main", "res/layout/main.xml", root))
	if len(got) != 1 || got[0].Message != "Duplicate id `@+id/a`, already defined earlier in this layout" {
		t.Fatalf("unexpected findings: %+v", got)
	}
}

func TestDuplicateIncludedIdsResource_ReportsAtTheLaterInclude(t *testing.T) {
	r := findResourceRule(t, "DuplicateIncludedIdsResource")
	include := func(name string, line int, attrs map[string]string) *android.View {
		if attrs == nil {
			attrs = map[string]string{}
		}
		attrs["layout"] = "@layout/" + name
		return &android.View{Type: "include", Line: line, Col: 3, Attributes: attrs}
	}
	layout := func(name string, root *android.View) *android.Layout {
		return &android.Layout{Name: name, FilePath: "res/layout/" + name + ".xml", RootView: root}
	}
	defines := func(name, id string) *android.Layout {
		return layout(name, idView("FrameLayout", "", idView("TextView", id)))
	}

	t.Run("two includes defining the same id", func(t *testing.T) {
		a := layout("a", idView("LinearLayout", "", include("b", 3, nil), include("c", 4, nil)))
		got := runResourceRule(r, layoutsIndex(a, defines("b", "@+id/x"), defines("c", "@+id/x")))
		if len(got) != 1 || got[0].Line != 4 {
			t.Fatalf("expected one finding at the second include, got %+v", got)
		}
		want := "Duplicate id @+id/x, defined or included multiple times in layout/a.xml: [layout/a.xml => layout/b.xml defines @+id/x, layout/a.xml => layout/c.xml defines @+id/x]"
		if got[0].Message != want {
			t.Fatalf("unexpected message %q", got[0].Message)
		}
	})

	t.Run("a local definition and a transitive include", func(t *testing.T) {
		a := layout("a", idView("LinearLayout", "", idView("TextView", "@+id/y"), include("b", 5, nil)))
		b := layout("b", idView("FrameLayout", "", include("c", 3, nil)))
		got := runResourceRule(r, layoutsIndex(a, b, defines("c", "@+id/y")))
		want := "Duplicate id @+id/y, defined or included multiple times in layout/a.xml: [layout/a.xml defines @+id/y, layout/a.xml => layout/b.xml => layout/c.xml defines @+id/y]"
		if len(got) != 1 || got[0].Line != 5 || got[0].Message != want {
			t.Fatalf("unexpected findings %+v", got)
		}
	})

	t.Run("an id on the include does not replace the included root id", func(t *testing.T) {
		a := layout("a", idView("LinearLayout", "", idView("TextView", "@+id/z"), include("b", 4, map[string]string{"android:id": "@+id/inc"})))
		b := layout("b", idView("FrameLayout", "@+id/z"))
		// Lint 32.4.1 ignores the include's own android:id, so the duplicate is still reported.
		if got := runResourceRule(r, layoutsIndex(a, b)); len(got) != 1 {
			t.Fatalf("expected 1 finding, got %+v", got)
		}
	})

	t.Run("includeIdReplacesRoot lets an id on the include replace the included root id", func(t *testing.T) {
		build := func(includeID string) *android.ResourceIndex {
			attrs := func() map[string]string {
				if includeID == "" {
					return nil
				}
				return map[string]string{"android:id": includeID}
			}
			a := layout("a", idView("LinearLayout", "", include("b", 4, attrs()), include("c", 5, attrs())))
			a.RootView.Children[0].ID = includeID
			a.RootView.Children[1].ID = includeID
			b := layout("b", idView("FrameLayout", "@+id/root", idView("TextView", "@+id/label_b")))
			c := layout("c", idView("FrameLayout", "@+id/root", idView("TextView", "@+id/label_c")))
			return layoutsIndex(a, b, c)
		}
		impl := r.Implementation.(*rules.DuplicateIncludedIDsResourceRule)
		t.Cleanup(func() { impl.IncludeIDReplacesRoot = false })

		// Default: Lint's behavior, the include's id does not hide the root's.
		if got := runResourceRule(r, build("@+id/header")); len(got) != 1 {
			t.Fatalf("default: expected 1 finding, got %+v", got)
		}
		impl.IncludeIDReplacesRoot = true
		if got := runResourceRule(r, build("@+id/header")); len(got) != 0 {
			t.Fatalf("option on, includes with ids: expected 0 findings, got %+v", got)
		}
		// Without an id on the includes the roots still collide.
		if got := runResourceRule(r, build("")); len(got) != 1 {
			t.Fatalf("option on, includes without ids: expected 1 finding, got %+v", got)
		}
		// A duplicate among the children is still reported.
		a := layout("a", idView("LinearLayout", "", include("b", 4, map[string]string{"android:id": "@+id/h1"}), include("c", 5, map[string]string{"android:id": "@+id/h2"})))
		a.RootView.Children[0].ID, a.RootView.Children[1].ID = "@+id/h1", "@+id/h2"
		b := layout("b", idView("FrameLayout", "@+id/root", idView("TextView", "@+id/label")))
		c := layout("c", idView("FrameLayout", "@+id/root", idView("TextView", "@+id/label")))
		if got := runResourceRule(r, layoutsIndex(a, b, c)); len(got) != 1 {
			t.Fatalf("option on, duplicate child id: expected 1 finding, got %+v", got)
		}
	})

	t.Run("includeIdReplacesRoot: one include without an id keeps the root id, in either order", func(t *testing.T) {
		impl := r.Implementation.(*rules.DuplicateIncludedIDsResourceRule)
		t.Cleanup(func() { impl.IncludeIDReplacesRoot = false })
		impl.IncludeIDReplacesRoot = true
		withID := map[string]string{"android:id": "@+id/slot"}
		for name, includes := range map[string][]*android.View{
			"with id first":    {include("b", 4, withID), include("b", 5, nil), include("c", 6, withID)},
			"without id first": {include("b", 4, nil), include("b", 5, withID), include("c", 6, withID)},
		} {
			for _, v := range includes {
				if v.Attributes["android:id"] != "" {
					v.ID = v.Attributes["android:id"]
				}
			}
			a := layout("a", idView("LinearLayout", "", includes...))
			b := layout("b", idView("FrameLayout", "@+id/root"))
			c := layout("c", idView("FrameLayout", "@+id/root"))
			// b's root id appears (one include gives it none), c's is replaced: no collision.
			if got := runResourceRule(r, layoutsIndex(a, b, c)); len(got) != 0 {
				t.Errorf("%s: want 0 findings, got %+v", name, got)
			}
			// d is also included without an id and has the same root id as b: a real collision.
			d := layout("d", idView("FrameLayout", "@+id/root"))
			a2 := layout("a", idView("LinearLayout", "", append(includes, include("d", 7, nil))...))
			if got := runResourceRule(r, layoutsIndex(a2, b, c, d)); len(got) != 1 {
				t.Errorf("%s: want the b/d root collision, got %+v", name, got)
			}
		}
	})

	t.Run("includeIdReplacesRoot: a nested include with an id hides only its own target's root", func(t *testing.T) {
		impl := r.Implementation.(*rules.DuplicateIncludedIDsResourceRule)
		t.Cleanup(func() { impl.IncludeIDReplacesRoot = false })
		impl.IncludeIDReplacesRoot = true
		nested := include("c", 3, map[string]string{"android:id": "@+id/inner"})
		nested.ID = "@+id/inner"
		a := layout("a", idView("LinearLayout", "", idView("TextView", "@+id/root"), include("b", 4, nil)))
		b := layout("b", idView("FrameLayout", "@+id/other", nested))
		c := layout("c", idView("FrameLayout", "@+id/root"))
		if got := runResourceRule(r, layoutsIndex(a, b, c)); len(got) != 0 {
			t.Errorf("the nested root id is replaced by the include's, want 0 findings, got %+v", got)
		}
		impl.IncludeIDReplacesRoot = false
		if got := runResourceRule(r, layoutsIndex(a, b, c)); len(got) != 1 {
			t.Errorf("Lint's behavior keeps the nested root id, want 1 finding, got %+v", got)
		}
	})

	t.Run("tools:ignore on the include silences the finding", func(t *testing.T) {
		a := layout("a", idView("LinearLayout", "", idView("TextView", "@+id/x"), include("b", 4, map[string]string{"tools:ignore": "DuplicateIncludedIds"})))
		if got := runResourceRule(r, layoutsIndex(a, defines("b", "@+id/x"))); len(got) != 0 {
			t.Fatalf("expected 0 findings, got %+v", got)
		}
	})

	// Expectations below come from running Android Lint 32.4.1 on equivalent projects.
	t.Run("one layout included repeatedly is listed once and anchors on the last include", func(t *testing.T) {
		a := layout("a", idView("LinearLayout", "", idView("TextView", "@+id/x"),
			include("b", 3, nil), include("b", 4, nil), include("b", 5, nil), include("b", 6, nil)))
		got := runResourceRule(r, layoutsIndex(a, defines("b", "@+id/x")))
		want := "Duplicate id @+id/x, defined or included multiple times in layout/a.xml: [layout/a.xml defines @+id/x, layout/a.xml => layout/b.xml defines @+id/x]"
		if len(got) != 1 || got[0].Line != 6 || got[0].Message != want {
			t.Fatalf("unexpected findings %+v", got)
		}
	})

	t.Run("repeated includes with no other definition are not duplicates", func(t *testing.T) {
		a := layout("a", idView("LinearLayout", "", include("b", 3, nil), include("b", 4, nil)))
		if got := runResourceRule(r, layoutsIndex(a, defines("b", "@+id/x"))); len(got) != 0 {
			t.Fatalf("expected 0 findings, got %+v", got)
		}
	})

	t.Run("each conflicting included layout gets its own finding at its last include", func(t *testing.T) {
		a := layout("a", idView("LinearLayout", "", idView("TextView", "@+id/x"),
			include("b", 3, nil), include("c", 4, nil), include("b", 5, nil), include("c", 6, nil)))
		got := runResourceRule(r, layoutsIndex(a, defines("b", "@+id/x"), defines("c", "@+id/x")))
		want := "Duplicate id @+id/x, defined or included multiple times in layout/a.xml: [layout/a.xml defines @+id/x, layout/a.xml => layout/b.xml defines @+id/x, layout/a.xml => layout/c.xml defines @+id/x]"
		if len(got) != 2 || got[0].Line != 5 || got[1].Line != 6 || got[0].Message != want || got[1].Message != want {
			t.Fatalf("unexpected findings %+v", got)
		}
	})

	t.Run("a layout included twice through a middle layout is listed once", func(t *testing.T) {
		a := layout("a", idView("LinearLayout", "", idView("TextView", "@+id/x"), include("m", 3, nil), include("m", 4, nil)))
		m := layout("m", idView("FrameLayout", "", include("b", 3, nil)))
		got := runResourceRule(r, layoutsIndex(a, m, defines("b", "@+id/x")))
		want := "Duplicate id @+id/x, defined or included multiple times in layout/a.xml: [layout/a.xml defines @+id/x, layout/a.xml => layout/m.xml => layout/b.xml defines @+id/x]"
		if len(got) != 1 || got[0].Line != 4 || got[0].Message != want {
			t.Fatalf("unexpected findings %+v", got)
		}
	})
}
