package oracle

import (
	"encoding/json"
	"slices"
	"testing"
	"unsafe"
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
	found := idx.FindTopLevelBySignature("com.acme.load", sigIntLoad)
	if len(found) != 1 {
		t.Fatalf("FindTopLevelBySignature(Int.load) = %+v, want one", found)
	}
	d := found[0]
	if d.File != "/p/Load.kt" || d.Kind != "function" || d.NameStart != 66 || d.NameEnd != 70 || d.OverloadKey != sigIntLoad {
		t.Fatalf("Int.load decl = %+v", d)
	}
	if got := idx.FindTopLevelBySignature("com.acme.load", "com/acme/load||||kotlin.Long"); len(got) != 0 {
		t.Fatalf("an unknown signature matched %+v", got)
	}
	if p := idx.FindTopLevelBySignature("com.acme.limit", "com/acme/limit||||"); len(p) != 1 || p[0].Kind != "property" {
		t.Fatalf("limit = %+v; want one property", p)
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
		`"topLevel":[{"name":"load","kind":"function","visibility":"private","fqn":"com.acme.load","signature":"s0","nameStartByte":22,"nameEndByte":26}]}},"dependencies":{}}`
	var data Data
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		t.Fatal(err)
	}
	f := data.Files["/p/Load.kt"]
	want := TopLevel{Name: "load", Kind: "function", Visibility: "private", FQN: "com.acme.load", Signature: "s0", NameStartByte: 22, NameEndByte: 26}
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

const sigHelper = "com/acme/helper||||"

// Same-signature top-level declarations of several files: A.kt and B.kt each
// declare `private fun helper()`, and two modules declare `internal fun
// shared()` (or one expect and one actual).
func sameSignatureTestData() *Data {
	helper := func(start int) []*TopLevel {
		return []*TopLevel{{Name: "helper", Kind: "function", Visibility: "private", FQN: "com.acme.helper", Signature: sigHelper, NameStartByte: start, NameEndByte: start + 6}}
	}
	shared := []*TopLevel{{Name: "shared", Kind: "function", Visibility: "internal", FQN: "com.acme.shared", Signature: "com/acme/shared||||", NameStartByte: 50, NameEndByte: 56}}
	return &Data{
		Version: 1,
		Files: map[string]*File{
			"/a/A.kt": { // Module a.
				Package: "com.acme", TopLevel: append(helper(10), shared...),
				Expressions: map[string]*ExpressionType{
					"5:5": {Type: "kotlin.Unit", CallTarget: "com.acme.helper", CallTargetResolved: true, CallTargetSignature: sigHelper},
				},
			},
			"/a/B.kt": {
				Package: "com.acme", TopLevel: helper(20),
				Expressions: map[string]*ExpressionType{
					"5:5": {Type: "kotlin.Unit", CallTarget: "com.acme.helper", CallTargetResolved: true, CallTargetSignature: sigHelper},
					"7:5": {Type: "kotlin.Unit", CallTarget: "com.acme.shared", CallTargetResolved: true, CallTargetSignature: "com/acme/shared||||"},
				},
			},
			"/b/Shared.kt": {Package: "com.acme", TopLevel: []*TopLevel{
				{Name: "shared", Kind: "function", Visibility: "internal", FQN: "com.acme.shared", Signature: "com/acme/shared||||", NameStartByte: 5, NameEndByte: 11},
			}},
		},
	}
}

func refAt(t *testing.T, idx *Index, fqn, file string) ReferenceLocation {
	t.Helper()
	for _, r := range idx.FindReferencesByFQN(fqn) {
		if r.File == file {
			return r
		}
	}
	t.Fatalf("no reference to %s in %s", fqn, file)
	return ReferenceLocation{}
}

func files(decls []*DeclLocation) []string {
	out := make([]string, len(decls))
	for i, d := range decls {
		out[i] = d.File
	}
	return out
}

func TestSameSignatureDeclarationsOfTwoFilesAreAllReturned(t *testing.T) {
	idx := BuildIndex(sameSignatureTestData())
	if got := files(idx.FindTopLevelBySignature("com.acme.helper", sigHelper)); !slices.Equal(got, []string{"/a/A.kt", "/a/B.kt"}) {
		t.Fatalf("helper declarations = %v, want both files", got)
	}
	if got := idx.FindTopLevelBySignature("com.acme.helper", sigHelper); got[0].Visibility != "private" {
		t.Fatalf("visibility = %q, want private", got[0].Visibility)
	}
}

func TestPrivateTopLevelUseResolvesToItsOwnFile(t *testing.T) {
	idx := BuildIndex(sameSignatureTestData())
	if got := files(idx.TopLevelTargets(refAt(t, idx, "com.acme.helper", "/a/A.kt"))); !slices.Equal(got, []string{"/a/A.kt"}) {
		t.Fatalf("A.kt helper() targets %v", got)
	}
	// Only B.kt can see B.kt's private helper.
	if got := files(idx.TopLevelTargets(refAt(t, idx, "com.acme.helper", "/a/B.kt"))); !slices.Equal(got, []string{"/a/B.kt"}) {
		t.Fatalf("B.kt helper() targets %v", got)
	}
}

func TestInternalOrExpectActualDuplicatesAreAmbiguous(t *testing.T) {
	idx := BuildIndex(sameSignatureTestData())
	if got := files(idx.TopLevelTargets(refAt(t, idx, "com.acme.shared", "/a/B.kt"))); !slices.Equal(got, []string{"/a/A.kt", "/b/Shared.kt"}) {
		t.Fatalf("shared() targets %v, want both (ambiguous)", got)
	}
	if got := idx.TopLevelTargets(ReferenceLocation{FQN: "com.acme.shared"}); got != nil {
		t.Fatalf("a use without an overload key targets %v", got)
	}
}

// A constants file has only top-level records: it is listed, marked dropped,
// and a later update does not count as a new key.
func TestTopLevelOnlyFileIsListedAndDropped(t *testing.T) {
	idx := BuildIndex(topLevelTestData())
	if !slices.Contains(idx.Files(), "/p/Load.kt") {
		t.Fatalf("Files() = %v, want /p/Load.kt", idx.Files())
	}
	gen := idx.KeyGeneration()
	idx.ApplyFileUpdate("/p/Load.kt", topLevelTestData().Files["/p/Load.kt"])
	if idx.KeyGeneration() != gen {
		t.Fatal("updating a listed top-level-only file bumped KeyGeneration")
	}
	idx.RemoveFile("/p/Load.kt")
	if got := idx.DroppedFiles("com.acme.load"); !slices.Equal(got, []string{"/p/Load.kt"}) {
		t.Fatalf("DroppedFiles(load) = %v", got)
	}
}

// A file naming a member only through `repo::load` does not count for that
// member's DroppedFiles, as before callable references were recorded, but one
// naming a top-level function only through `::load` does.
func TestDroppedFilesCountsCallableReferencesToTopLevelTargetsOnly(t *testing.T) {
	idx := BuildIndex(&Data{Version: 1, Files: map[string]*File{
		"/p/Member.kt": {Package: "p", Expressions: map[string]*ExpressionType{
			"3:5": {Type: "kotlin.reflect.KFunction0<kotlin.Unit>", ReferenceTarget: "p.Repo.load"},
		}},
		"/p/Top.kt": {Package: "p", Expressions: map[string]*ExpressionType{
			"3:5": {Type: "kotlin.reflect.KFunction0<kotlin.Unit>", ReferenceTarget: "p.load", ReferenceTargetSignature: "p/load||||"},
		}},
	}})
	if got := idx.FindCallableReferencesByFQN("p.Repo.load"); len(got) != 1 {
		t.Fatalf("member callable references = %+v, want 1", got)
	}
	idx.RemoveFile("/p/Member.kt")
	idx.RemoveFile("/p/Top.kt")
	if got := idx.DroppedFiles("p.Repo.load"); len(got) != 0 {
		t.Fatalf("DroppedFiles(Repo.load) = %v, want none", got)
	}
	if got := idx.DroppedFiles("p.load"); !slices.Equal(got, []string{"/p/Top.kt"}) {
		t.Fatalf("DroppedFiles(load) = %v", got)
	}
	if got := idx.FindCallableReferencesByFQN("p.Repo.load"); len(got) != 0 {
		t.Fatalf("member callable reference survived RemoveFile: %+v", got)
	}
}

func TestOverloadKeysAreInterned(t *testing.T) {
	idx := BuildIndex(topLevelTestData())
	decl := idx.FindTopLevelBySignature("com.acme.load", sigLoad)[0]
	for _, r := range append(idx.FindReferencesByFQN("com.acme.load"), idx.FindCallableReferencesByFQN("com.acme.load")...) {
		if r.OverloadKey == sigLoad && unsafe.StringData(r.OverloadKey) != unsafe.StringData(decl.OverloadKey) {
			t.Fatalf("reference at %d:%d keeps its own copy of the overload key", r.Line, r.Column)
		}
	}
}

func TestTopLevelUsesInFileListsSignedCallsAndReferences(t *testing.T) {
	data := topLevelTestData()
	data.Files["/p/Use.kt"].Expressions["6:1"] = &ExpressionType{Type: "kotlin.Unit", CallTarget: "com.acme.Repo.load", CallTargetResolved: true}
	idx := BuildIndex(data)
	uses := idx.TopLevelUsesInFile("/p/Use.kt")
	if len(uses) != 3 {
		t.Fatalf("TopLevelUsesInFile = %+v, want the two signed calls and the reference", uses)
	}
	refs := 0
	for _, u := range uses {
		if u.OverloadKey == "" || u.File != "/p/Use.kt" {
			t.Fatalf("use %+v", u)
		}
		if u.IsCallableRef {
			refs++
		}
	}
	if refs != 1 {
		t.Fatalf("callable references = %d, want 1", refs)
	}
	if got := idx.TopLevelUsesInFile("/p/Load.kt"); len(got) != 0 {
		t.Fatalf("declarations listed as uses: %+v", got)
	}
}
