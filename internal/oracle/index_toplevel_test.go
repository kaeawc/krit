package oracle

import (
	"encoding/json"
	"testing"
)

const (
	sigLoad    = "com/acme/load||||"
	sigLoadInt = "com/acme/load||||kotlin.Int"
	sigIntLoad = "com/acme/load|||kotlin.Int|"
)

// A file declaring three overloads of the top-level com.acme.load, calling two
// of them and referencing one with `::load`.
func topLevelTestData() *Data {
	return &Data{
		Version: 1,
		Files: map[string]*File{
			"/p/Load.kt": {
				Package: "com.acme",
				TopLevel: []*TopLevel{
					{Name: "load", Kind: "function", FQN: "com.acme.load", Signature: sigLoad, NameStartByte: 22, NameEndByte: 26},
					{Name: "load", Kind: "function", FQN: "com.acme.load", Signature: sigLoadInt, NameStartByte: 40, NameEndByte: 44},
					{Name: "load", Kind: "function", FQN: "com.acme.load", Signature: sigIntLoad, NameStartByte: 66, NameEndByte: 70},
					{Name: "limit", Kind: "property", FQN: "com.acme.limit", Signature: "com/acme/limit||||", NameStartByte: 80, NameEndByte: 85},
				},
			},
			"/p/Use.kt": {
				Package: "com.acme.use",
				Expressions: map[string]*ExpressionType{
					"3:5": {Type: "kotlin.Unit", CallTarget: "com.acme.load", CallTargetResolved: true, CallTargetSignature: sigLoad, StartByte: 30, EndByte: 36},
					"4:5": {Type: "kotlin.Unit", CallTarget: "com.acme.load", CallTargetResolved: true, CallTargetSignature: sigLoadInt, StartByte: 41, EndByte: 48},
					"5:13": {
						Type: "kotlin.reflect.KFunction0<kotlin.Unit>", ReferenceTarget: "com.acme.load",
						ReferenceTargetSignature: sigLoad, StartByte: 60, EndByte: 66,
					},
				},
			},
		},
	}
}

func TestFindTopLevelKeepsEveryOverload(t *testing.T) {
	idx := BuildIndex(topLevelTestData())
	decls := idx.FindTopLevel("com.acme.load")
	if len(decls) != 3 {
		t.Fatalf("FindTopLevel(load) = %d decls, want 3", len(decls))
	}
	d, ok := idx.FindTopLevelBySignature("com.acme.load", sigIntLoad)
	if !ok {
		t.Fatal("FindTopLevelBySignature(Int.load) not found")
	}
	if d.File != "/p/Load.kt" || d.Kind != "function" || d.NameStart != 66 || d.NameEnd != 70 || d.OverloadKey != sigIntLoad {
		t.Fatalf("Int.load decl = %+v", d)
	}
	if _, ok := idx.FindTopLevelBySignature("com.acme.load", "com/acme/load||||kotlin.Long"); ok {
		t.Fatal("an unknown signature must not match")
	}
	if p, ok := idx.FindTopLevelBySignature("com.acme.limit", "com/acme/limit||||"); !ok || p.Kind != "property" {
		t.Fatalf("limit = %+v, %v; want a property", p, ok)
	}
}

// Slice 1a adds records only: the lookups the LSP uses today do not see them.
func TestTopLevelRecordsStayOutOfExistingLookups(t *testing.T) {
	idx := BuildIndex(topLevelTestData())
	if _, ok := idx.FindDeclarationByFQN("com.acme.load"); ok {
		t.Fatal("FindDeclarationByFQN must not return a top-level record yet")
	}
	if got := idx.FindDeclarationBySimpleName("load"); len(got) != 0 {
		t.Fatalf("FindDeclarationBySimpleName(load) = %v, want none", got)
	}
	for _, ref := range idx.FindReferencesByFQN("com.acme.load") {
		if ref.IsCallableRef {
			t.Fatalf("FindReferencesByFQN returned a callable reference: %+v", ref)
		}
	}
	if _, ok := idx.CallTargetAt("/p/Use.kt", 5, 13, 20, "load"); ok {
		t.Fatal("a callable reference must not count as a call")
	}
}

func TestReferencesCarryTheirOverloadKey(t *testing.T) {
	idx := BuildIndex(topLevelTestData())
	calls := idx.FindReferencesByFQN("com.acme.load")
	if len(calls) != 2 {
		t.Fatalf("calls of load = %+v, want 2", calls)
	}
	keys := map[string]bool{}
	for _, c := range calls {
		keys[c.OverloadKey] = true
	}
	if !keys[sigLoad] || !keys[sigLoadInt] {
		t.Fatalf("call overload keys = %v", keys)
	}
	refs := idx.FindCallableReferencesByFQN("com.acme.load")
	if len(refs) != 1 {
		t.Fatalf("callable references of load = %+v, want 1", refs)
	}
	r := refs[0]
	if !r.IsCallableRef || r.OverloadKey != sigLoad || r.File != "/p/Use.kt" || r.Line != 5 || r.Column != 13 || r.StartByte != 60 || r.EndByte != 66 {
		t.Fatalf("callable reference = %+v", r)
	}
}

func TestTopLevelRecordsAreEvictedWithTheirFile(t *testing.T) {
	idx := BuildIndex(topLevelTestData())
	idx.RemoveFile("/p/Load.kt")
	if got := idx.FindTopLevel("com.acme.load"); len(got) != 0 {
		t.Fatalf("FindTopLevel after RemoveFile = %v", got)
	}
	idx.ApplyFileUpdate("/p/Load.kt", &File{Package: "com.acme", TopLevel: []*TopLevel{
		{Name: "load", Kind: "function", FQN: "com.acme.load", Signature: sigLoad, NameStartByte: 1, NameEndByte: 5},
	}})
	if got := idx.FindTopLevel("com.acme.load"); len(got) != 1 || got[0].NameStart != 1 {
		t.Fatalf("FindTopLevel after update = %+v", got)
	}
	idx.ApplyFileUpdate("/p/Use.kt", &File{Package: "com.acme.use"})
	if got := idx.FindCallableReferencesByFQN("com.acme.load"); len(got) != 0 {
		t.Fatalf("callable references after update = %+v", got)
	}
}

// A payload from a krit-fir without the new fields decodes with them empty.
func TestPayloadWithoutTopLevelFieldsParses(t *testing.T) {
	raw := `{"version":1,"files":{"/p/Use.kt":{"package":"com.acme","declarations":[],` +
		`"expressions":{"3:5":{"type":"kotlin.Unit","nullable":false,"callTarget":"com.acme.load","callTargetResolved":true}}}},"dependencies":{}}`
	var data Data
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatal(err)
	}
	f := data.Files["/p/Use.kt"]
	if f == nil || len(f.TopLevel) != 0 {
		t.Fatalf("file = %+v", f)
	}
	et := f.Expressions["3:5"]
	if et.CallTarget != "com.acme.load" || et.CallTargetSignature != "" || et.ReferenceTarget != "" {
		t.Fatalf("expression = %+v", et)
	}
	idx := BuildIndex(&data)
	if got := idx.FindTopLevel("com.acme.load"); len(got) != 0 {
		t.Fatalf("FindTopLevel = %v", got)
	}
	if refs := idx.FindReferencesByFQN("com.acme.load"); len(refs) != 1 || refs[0].OverloadKey != "" {
		t.Fatalf("refs = %+v", refs)
	}
}

// The wire names krit-fir writes decode into the new fields.
func TestPayloadWithTopLevelFieldsParses(t *testing.T) {
	raw := `{"version":1,"files":{"/p/Load.kt":{"package":"com.acme","declarations":[],"expressions":{` +
		`"5:13":{"type":"kotlin.reflect.KFunction0<kotlin.Unit>","nullable":false,"referenceTarget":"com.acme.load","referenceTargetSignature":"s0"},` +
		`"3:5":{"type":"kotlin.Unit","nullable":false,"callTarget":"com.acme.load","callTargetResolved":true,"callTargetSignature":"s1"}},` +
		`"topLevel":[{"name":"load","kind":"function","fqn":"com.acme.load","signature":"s0","nameStartByte":22,"nameEndByte":26}]}},"dependencies":{}}`
	var data Data
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatal(err)
	}
	f := data.Files["/p/Load.kt"]
	want := TopLevel{Name: "load", Kind: "function", FQN: "com.acme.load", Signature: "s0", NameStartByte: 22, NameEndByte: 26}
	if len(f.TopLevel) != 1 || *f.TopLevel[0] != want {
		t.Fatalf("topLevel = %+v", f.TopLevel)
	}
	if et := f.Expressions["5:13"]; et.ReferenceTarget != "com.acme.load" || et.ReferenceTargetSignature != "s0" || et.CallTarget != "" {
		t.Fatalf("reference = %+v", et)
	}
	if et := f.Expressions["3:5"]; et.CallTargetSignature != "s1" {
		t.Fatalf("call = %+v", et)
	}
}
