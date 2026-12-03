package typeinfer

import "testing"

// The val/var parameters of a primary constructor are property members of the class; plain parameters are not
// (#2153).
func TestClassMembersIncludePrimaryConstructorProperties(t *testing.T) {
	file := parseTestFile(t, `package p

class Binding(val root: String, private var count: Int, plain: Long, override val label: String,
    @Named(FOO) val tagged: Int, vararg val rest: String) : Base() {
    val body: Int = 1
    fun act() {}
}
`)
	var info *ClassInfo
	for _, ci := range IndexFileParallel(file).Classes {
		if ci.Name == "Binding" {
			info = ci
		}
	}
	if info == nil {
		t.Fatal("Binding not indexed")
	}
	got := map[string]MemberInfo{}
	for _, m := range info.Members {
		got[m.Name] = m
	}
	for _, name := range []string{"plain", "FOO", "rest"} {
		if _, ok := got[name]; ok {
			t.Errorf("%s is a member: %v", name, info.Members)
		}
	}
	for name, want := range map[string]struct {
		kind, typ, vis string
		override       bool
	}{
		"root":   {"property", "String", "", false},
		"count":  {"property", "Int", "private", false},
		"label":  {"property", "String", "", true},
		"tagged": {"property", "Int", "", false},
		"body":   {"property", "Int", "", false},
		"act":    {"function", "", "", false},
	} {
		m, ok := got[name]
		if !ok {
			t.Errorf("member %s missing: %v", name, info.Members)
			continue
		}
		if m.Kind != want.kind || m.IsOverride != want.override || (want.vis != "" && m.Visibility != want.vis) {
			t.Errorf("%s = %+v, want kind %s override %v visibility %q", name, m, want.kind, want.override, want.vis)
		}
		if want.typ != "" && (m.Type == nil || m.Type.Name != want.typ) {
			t.Errorf("%s type = %+v, want %s", name, m.Type, want.typ)
		}
	}
}

func TestAbstractConstructorPropertyKeepsItsFlag(t *testing.T) {
	file := parseTestFile(t, "package p\n\nabstract class B(abstract val e: Int, open val o: Int)\n")
	for _, ci := range IndexFileParallel(file).Classes {
		for _, m := range ci.Members {
			if m.Name == "e" && !m.IsAbstract {
				t.Errorf("abstract constructor property lost its flag: %+v", m)
			}
		}
	}
}
