package firchecks

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/gradlemodel"
)

// krit-fir rejects an empty "platform", "kind" or "jvmTarget" if it is ever
// sent as a value, so unset fields must be left out of the request (#759).
func TestModuleSpecOmitsUnsetDefaultedFields(t *testing.T) {
	data, err := json.Marshal(ModuleSpec{ID: ":lib:main", SourceRoots: []string{"/src"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"platform"`, `"kind"`, `"jvmTarget"`} {
		if strings.Contains(string(data), key) {
			t.Errorf("unset %s encoded: %s", key, data)
		}
	}
	data, err = json.Marshal(ModuleSpec{ID: ":app:test", Platform: "android", Kind: "test", JVMTarget: "17"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"platform":"android"`, `"kind":"test"`, `"jvmTarget":"17"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("missing %s in %s", want, data)
		}
	}
}

// A source set that names its own files (a Bazel target in a shared package directory, #1775)
// reaches krit-fir as the module's sourceFiles; one that does not sends no such key.
func TestModuleSpecsFromModelCarriesSourceFiles(t *testing.T) {
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: "//pkg:a", SourceSets: []gradlemodel.SourceSet{
		{Name: "main", Kind: "main", SourceDirs: []string{"/r/pkg"}, SourceFiles: []string{"/r/pkg/a.kt"}},
	}}, {Path: "//pkg:b", SourceSets: []gradlemodel.SourceSet{
		{Name: "main", Kind: "main", SourceDirs: []string{"/r/pkg"}},
	}}}}
	specs := ModuleSpecsFromModel(model)
	if len(specs) != 2 || len(specs[0].SourceFiles) != 1 || specs[0].SourceFiles[0] != "/r/pkg/a.kt" || specs[1].SourceFiles != nil {
		t.Fatalf("specs = %+v", specs)
	}
	data, err := json.Marshal(specs[1])
	if err != nil || strings.Contains(string(data), "sourceFiles") {
		t.Fatalf("a spec without source files encoded the key: %s (%v)", data, err)
	}
}
