package firchecks

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/gradlemodel"
)

func checkRequestFields(t *testing.T, target CompileTarget) map[string]any {
	t.Helper()
	data, _, err := encodeCheckRequest(1, []fileRef{{Path: "/p/A.kt"}}, []string{"/p"}, nil, nil, nil, FileFacts{}, target)
	if err != nil {
		t.Fatal(err)
	}
	var req map[string]any
	if err := json.Unmarshal(data, &req); err != nil {
		t.Fatal(err)
	}
	return req
}

// The model's jar friends (Bazel associates, #1731) reach the krit-fir check
// request, absolute because the daemon runs elsewhere; without them the
// request is unchanged.
func TestCheckRequestCarriesFriendPaths(t *testing.T) {
	req := checkRequestFields(t, CompileTarget{Kotlin: gradlemodel.KotlinSettings{FriendPaths: []string{"bazel-out/lib.jar"}}})
	abs, err := filepath.Abs("bazel-out/lib.jar")
	if err != nil {
		t.Fatal(err)
	}
	if got := req["friendPaths"]; !reflect.DeepEqual(got, []any{abs}) {
		t.Fatalf("friendPaths = %v, want [%s]", got, abs)
	}
	if _, ok := checkRequestFields(t, CompileTarget{})["friendPaths"]; ok {
		t.Fatal("a request without friends must not carry the key")
	}
}

func TestFriendPathsAreAPartOfTheCompileTarget(t *testing.T) {
	with := CompileTarget{Kotlin: gradlemodel.KotlinSettings{FriendPaths: []string{"a.jar"}}}
	if sameCompileTarget(with, CompileTarget{}) {
		t.Fatal("a target with friends compiles differently from one without")
	}
	if with.registrySuffix() == (CompileTarget{}).registrySuffix() {
		t.Fatal("friends must key the daemon registry")
	}
}

func TestModuleSpecsFromModelCarriesJarFriends(t *testing.T) {
	model := &gradlemodel.Model{Projects: []gradlemodel.Project{{Path: "//pkg:lib_test", SourceSets: []gradlemodel.SourceSet{
		{Name: "//pkg:lib_test", Kind: "test", SourceDirs: []string{"/r/pkg"}, FriendPaths: []string{"/r/lib.jar"}},
	}}, {Path: "//pkg:lib", SourceSets: []gradlemodel.SourceSet{
		{Name: "//pkg:lib", Kind: "main", SourceDirs: []string{"/r/pkg"}},
	}}}}
	specs := ModuleSpecsFromModel(model)
	if !reflect.DeepEqual(specs[0].FriendPaths, []string{"/r/lib.jar"}) || specs[1].FriendPaths != nil {
		t.Fatalf("jar friends = %v, %v", specs[0].FriendPaths, specs[1].FriendPaths)
	}
	// Module-id friends are unchanged: a jar is never a module edge.
	if len(specs[0].Friends) != 0 {
		t.Fatalf("module friends = %v", specs[0].Friends)
	}
	data, err := json.Marshal(specs[0])
	if err != nil || strings.Contains(string(data), "/r/lib.jar") {
		t.Fatalf("jar friends must not reach a module request as module ids: %s (%v)", data, err)
	}
}
