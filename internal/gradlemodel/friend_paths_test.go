package gradlemodel

import (
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
)

// A Bazel target with `associates` lists its associates' class jars as
// friendPaths (#1731); they reach the source set's resolved Kotlin settings.
func TestLoadReadsFriendPathsPerSourceSet(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "model")
	write(t, filepath.Join(dir, "m.json"), fmt.Sprintf(`{"schema":2,"projects":[{"path":"//pkg:lib_test","dir":%q,"sourceSets":[
		{"name":"//pkg:lib_test","kind":"test","classpath":["bazel-out/lib.jar"],"friendPaths":["bazel-out/lib.jar"],"kotlin":{"languageVersion":"2.1"}},
		{"name":"//pkg:other","kind":"main","kotlin":{"languageVersion":"2.1"}}]}]}`, root))
	model, _, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	sets := model.Projects[0].SourceSets
	if !reflect.DeepEqual(sets[0].FriendPaths, []string{"bazel-out/lib.jar"}) || sets[1].FriendPaths != nil {
		t.Fatalf("friend paths = %v, %v", sets[0].FriendPaths, sets[1].FriendPaths)
	}
	entries := model.KotlinSettingsBySourceSet()
	if !reflect.DeepEqual(entries[0].Settings.FriendPaths, []string{"bazel-out/lib.jar"}) || entries[1].Settings.FriendPaths != nil {
		t.Fatalf("settings friend paths = %+v", entries)
	}
	merged := model.EffectiveKotlinSettings()
	if !reflect.DeepEqual(merged.FriendPaths, []string{"bazel-out/lib.jar"}) {
		t.Fatalf("merged friend paths = %v", merged.FriendPaths)
	}
}

func TestFriendPathsAreAnIdentityOnlyWhenPresent(t *testing.T) {
	base := KotlinSettings{LanguageVersion: "2.1"}
	friends := base
	friends.FriendPaths = []string{"a.jar"}
	other := base
	other.FriendPaths = []string{"b.jar"}
	if base.Identity() == friends.Identity() || friends.Identity() == other.Identity() {
		t.Fatal("friend paths change what compiles, so they must change the identity")
	}
	// Settings without friends keep their existing identity (and cache keys).
	if got := (KotlinSettings{LanguageVersion: "2.1"}).Identity(); got != "kotlin-settings-v1|lang=2.1|api=|progressive=false|optin=|flags=" {
		t.Fatalf("identity without friends changed: %q", got)
	}
	if (KotlinSettings{FriendPaths: []string{"a.jar"}}).IsZero() {
		t.Fatal("friend paths alone reach the compiler")
	}
	if args := friends.CompilerArgs(); !reflect.DeepEqual(args, []string{"-language-version=2.1"}) {
		t.Fatalf("friend paths are not compiler arguments: %v", args)
	}
}

func TestMergeKotlinSettingsUnionsFriendPaths(t *testing.T) {
	merged := MergeKotlinSettings([]KotlinSettings{
		{FriendPaths: []string{"b.jar", "a.jar"}},
		{},
		{FriendPaths: []string{"a.jar", "c.jar"}},
	}, nil)
	if !reflect.DeepEqual(merged.FriendPaths, []string{"b.jar", "a.jar", "c.jar"}) {
		t.Fatalf("merged = %v", merged.FriendPaths)
	}
}

func TestRelocateRewritesFriendPaths(t *testing.T) {
	project := Project{Dir: "/old/root/pkg", SourceSets: []SourceSet{{FriendPaths: []string{"/old/root/bazel-out/lib.jar"}}}}
	relocateProject(&project, []relocation{{from: "/old/root", to: "/new/root"}})
	if got := project.SourceSets[0].FriendPaths[0]; got != "/new/root/bazel-out/lib.jar" {
		t.Fatalf("relocated friend path = %q", got)
	}
}
