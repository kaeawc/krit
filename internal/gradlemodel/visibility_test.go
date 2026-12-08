package gradlemodel

import (
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
)

// visibilityModel has two independent modules :alpha and :beta, :consumer
// depending on :alpha only, :fixtured with test fixtures that :consumer's
// tests use through :alpha, and a common source set no context adds.
func visibilityModel(root string) *Model {
	dir := func(module, set string) []string { return []string{filepath.Join(root, module, "src", set, "kotlin")} }
	return &Model{Projects: []Project{
		{Path: ":alpha", Dir: filepath.Join(root, "alpha"), SourceSets: []SourceSet{
			{Name: "main", Kind: "main", Platform: "jvm", SourceDirs: dir("alpha", "main"), ProjectDeps: []string{":fixtured"}},
			{Name: "test", Kind: "test", Platform: "jvm", SourceDirs: dir("alpha", "test")},
		}},
		{Path: ":beta", Dir: filepath.Join(root, "beta"), SourceSets: []SourceSet{
			{Name: "main", Kind: "main", Platform: "jvm", SourceDirs: dir("beta", "main")},
			{Name: "commonMain", Kind: "main", Platform: "common", SourceDirs: dir("beta", "commonMain")},
		}},
		{Path: ":consumer", Dir: filepath.Join(root, "consumer"), SourceSets: []SourceSet{
			{Name: "main", Kind: "main", Platform: "jvm", SourceDirs: dir("consumer", "main"), ProjectDeps: []string{":alpha"}},
			{Name: "test", Kind: "test", Platform: "jvm", SourceDirs: dir("consumer", "test")},
		}},
		{Path: ":fixtured", Dir: filepath.Join(root, "fixtured"), SourceSets: []SourceSet{
			{Name: "main", Kind: "main", Platform: "jvm", SourceDirs: dir("fixtured", "main")},
			{Name: "testFixtures", Kind: "testFixtures", Platform: "jvm", SourceDirs: dir("fixtured", "testFixtures")},
		}},
	}}
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func TestSourceSetsSeeingListsTheDependents(t *testing.T) {
	model := visibilityModel(t.TempDir())
	for id, want := range map[string][]string{
		":alpha:main":            {":alpha:main", ":alpha:test", ":consumer:main", ":consumer:test"},
		":beta:main":             {":beta:main"},
		":consumer:test":         {":consumer:test"},
		":fixtured:main":         {":alpha:main", ":alpha:test", ":consumer:main", ":consumer:test", ":fixtured:main", ":fixtured:testFixtures"},
		":fixtured:testFixtures": {":alpha:main", ":alpha:test", ":consumer:main", ":consumer:test", ":fixtured:testFixtures"},
	} {
		got, ok := model.SourceSetsSeeing(id)
		if !ok || !reflect.DeepEqual(sortedKeys(got), want) {
			t.Errorf("SourceSetsSeeing(%s) = %v, %v; want %v", id, sortedKeys(got), ok, want)
		}
	}
	for _, id := range []string{":beta:commonMain", ":missing:main"} {
		if got, ok := model.SourceSetsSeeing(id); ok {
			t.Errorf("SourceSetsSeeing(%s) = %v, want not ok", id, sortedKeys(got))
		}
	}
}

// SourceSetsSeeing is the inverse of CompileContext: S sees D exactly when
// CompileContext of a file in S includes D, except that a main source set may
// also see the testFixtures of a project it depends on.
func TestSourceSetsSeeingInvertsCompileContext(t *testing.T) {
	root := t.TempDir()
	model := visibilityModel(root)
	for _, project := range model.Projects {
		for _, set := range project.SourceSets {
			viewer := project.Path + ":" + set.Name
			file := filepath.Join(set.SourceDirs[0], "File.kt")
			context := model.CompileContext([]string{file}).SourceSetIDs()
			for _, target := range model.SourceSetIDs() {
				seeing, ok := model.SourceSetsSeeing(target)
				if !ok {
					continue
				}
				inContext := slices.Contains(context, target)
				if seeing[viewer] && !inContext && set.Kind == "main" && strings.HasSuffix(target, ":testFixtures") {
					continue
				}
				if seeing[viewer] != inContext {
					t.Errorf("%s sees %s = %v, but CompileContext(%s) = %v", viewer, target, seeing[viewer], viewer, context)
				}
			}
		}
	}
}

func TestSourceSetIDsForUsesSourceFiles(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "pkg")
	first, second := filepath.Join(shared, "First.kt"), filepath.Join(shared, "Second.kt")
	model := &Model{Projects: []Project{
		{Path: "//pkg:first", Dir: shared, SourceSets: []SourceSet{{Name: "main", Kind: "main", SourceDirs: []string{shared}, SourceFiles: []string{first}}}},
		{Path: "//pkg:second", Dir: shared, SourceSets: []SourceSet{{Name: "main", Kind: "main", SourceDirs: []string{shared}, SourceFiles: []string{second}}}},
	}}
	if got, want := model.SourceSetIDsFor(second), []string{"//pkg:second:main"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("SourceSetIDsFor = %v, want %v", got, want)
	}
	if got := model.SourceSetIDsFor(filepath.Join(root, "Loose.kt")); got != nil {
		t.Fatalf("SourceSetIDsFor of a file in no source set = %v, want nil", got)
	}
}

// A file under a test root nested in main's root is compiled by both, so a
// consumer of the project's main still sees it. A SourceFiles list stays exact.
func TestSourceSetIDsForKeepsEveryRootHoldingTheFile(t *testing.T) {
	root := t.TempDir()
	mainDir := filepath.Join(root, "p", "src", "main", "kotlin")
	fixturesDir := filepath.Join(mainDir, "fixtures")
	fixture, plain := filepath.Join(fixturesDir, "Fixture.kt"), filepath.Join(mainDir, "Plain.kt")
	listedDir := filepath.Join(root, "listed")
	listed := filepath.Join(listedDir, "Listed.kt")
	model := &Model{Projects: []Project{
		{Path: ":p", Dir: filepath.Join(root, "p"), SourceSets: []SourceSet{
			{Name: "main", Kind: "main", Platform: "jvm", SourceDirs: []string{mainDir}},
			{Name: "test", Kind: "test", Platform: "jvm", SourceDirs: []string{fixturesDir}},
		}},
		{Path: ":consumer", Dir: filepath.Join(root, "consumer"), SourceSets: []SourceSet{
			{Name: "main", Kind: "main", Platform: "jvm", SourceDirs: []string{filepath.Join(root, "consumer", "src")}, ProjectDeps: []string{":p"}},
		}},
		{Path: "//listed:lib", Dir: listedDir, SourceSets: []SourceSet{
			{Name: "main", Kind: "main", SourceDirs: []string{listedDir}, SourceFiles: []string{listed}},
			{Name: "test", Kind: "test", SourceDirs: []string{listedDir}},
		}},
	}}
	for path, want := range map[string][]string{
		fixture: {":p:main", ":p:test"},
		plain:   {":p:main"},
		listed:  {"//listed:lib:main"},
	} {
		if got := model.SourceSetIDsFor(path); !reflect.DeepEqual(got, want) {
			t.Errorf("SourceSetIDsFor(%s) = %v, want %v", path, got, want)
		}
	}
	seeing, ok := model.SourceSetsSeeing(":p:main")
	if !ok || !seeing[":consumer:main"] {
		t.Fatalf("SourceSetsSeeing(:p:main) = %v, %v; want :consumer:main in it", sortedKeys(seeing), ok)
	}
}
