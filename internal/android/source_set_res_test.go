package android

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSiblingSourceSetResDirs(t *testing.T) {
	src := filepath.Join(t.TempDir(), "app", "src")
	for _, set := range []string{"main", "debug", "testing", "test", "androidTest", "testDebug"} {
		if err := os.MkdirAll(filepath.Join(src, set, "res"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got := SiblingSourceSetResDirs(filepath.Join(src, "main", "res"))
	want := []string{filepath.Join(src, "debug", "res"), filepath.Join(src, "testing", "res")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("siblings = %v, want %v", got, want)
	}
	if got := SiblingSourceSetResDirs(filepath.Join(t.TempDir(), "res")); got != nil {
		t.Fatalf("non source-set res dir siblings = %v, want nil", got)
	}
}

func TestModuleResDirsMergesSourceSetsAndDeclaredDirs(t *testing.T) {
	module := filepath.Join(t.TempDir(), "app")
	for _, rel := range []string{"src/main/res", "src/debug/res", "src/paid/res", "src/test/res", "res-extra"} {
		if err := os.MkdirAll(filepath.Join(module, filepath.FromSlash(rel)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := `android { sourceSets { getByName("main") { res.srcDirs("res-extra") } } }`
	if err := os.WriteFile(filepath.Join(module, "build.gradle.kts"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	mainRes := filepath.Join(module, "src", "main", "res")
	extra := filepath.Join(module, "res-extra")
	want := []string{mainRes, extra, filepath.Join(module, "src", "debug", "res"), filepath.Join(module, "src", "paid", "res")}
	for _, dir := range []string{mainRes, extra, filepath.Join(module, "src", "debug", "res")} {
		if got := ModuleResDirs(dir); !reflect.DeepEqual(got, want) {
			t.Fatalf("ModuleResDirs(%s) = %v, want %v", dir, got, want)
		}
	}
	bazelRes := filepath.Join(t.TempDir(), "java", "com", "app", "res")
	if got := ModuleResDirs(bazelRes); !reflect.DeepEqual(got, []string{bazelRes}) {
		t.Fatalf("a res directory outside a Gradle module = %v, want itself alone", got)
	}

	other := filepath.Join(filepath.Dir(module), "lib", "src", "main", "res")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	groups := ResDirGroups([]string{mainRes, other, extra})
	wantGroups := []ResDirGroup{{Dir: mainRes, Dirs: want}, {Dir: other, Dirs: []string{other}}}
	if !reflect.DeepEqual(groups, wantGroups) {
		t.Fatalf("ResDirGroups = %+v, want %+v", groups, wantGroups)
	}
}

// A res directory belongs to the module whose folder holds it, whichever module declares it with res.srcDirs and
// whatever the order of the listed directories (#2186). app declares the res of widgets, a module nested in its
// folder: widgets keeps its group and its debug res.
func TestResDirGroupsKeepADeclaredDirWithItsOwnModule(t *testing.T) {
	app := filepath.Join(t.TempDir(), "app")
	lib := filepath.Join(app, "widgets")
	for _, dir := range []string{
		filepath.Join(app, "src", "main", "res"), filepath.Join(app, "src", "debug", "res"),
		filepath.Join(lib, "src", "main", "res"), filepath.Join(lib, "src", "debug", "res"),
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := `android { sourceSets { getByName("main") { res.srcDirs("widgets/src/main/res") } } }`
	if err := os.WriteFile(filepath.Join(app, "build.gradle.kts"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lib, "build.gradle.kts"), []byte(`android { namespace = "com.example.widgets" }`), 0o644); err != nil {
		t.Fatal(err)
	}
	appMain, libMain := filepath.Join(app, "src", "main", "res"), filepath.Join(lib, "src", "main", "res")
	want := []ResDirGroup{
		{Dir: appMain, Dirs: []string{appMain, filepath.Join(app, "src", "debug", "res")}},
		{Dir: libMain, Dirs: []string{libMain, filepath.Join(lib, "src", "debug", "res")}},
	}
	if got := ResDirGroups([]string{appMain, libMain}); !reflect.DeepEqual(got, want) {
		t.Fatalf("app first: ResDirGroups = %+v, want %+v", got, want)
	}
	if got := ResDirGroups([]string{libMain, appMain}); !reflect.DeepEqual(got, []ResDirGroup{want[1], want[0]}) {
		t.Fatalf("widgets first: ResDirGroups = %+v, want %+v", got, []ResDirGroup{want[1], want[0]})
	}
}

// A res.srcDirs directory nested below the module (src/main/res-screens/home) belongs to that module.
func TestResDirModuleOfNestedDeclaredDir(t *testing.T) {
	module := filepath.Join(t.TempDir(), "app")
	nested := filepath.Join(module, "src", "main", "res-screens", "home")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	script := `android { sourceSets { getByName("main") { res.srcDirs("src/main/res-screens/home") } } }`
	if err := os.WriteFile(filepath.Join(module, "build.gradle.kts"), []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := ResDirModule(nested); !ok || got != module {
		t.Fatalf("ResDirModule(%s) = %q, %v, want %q", nested, got, ok, module)
	}
	undeclared := filepath.Join(module, "src", "main", "res-screens", "away")
	if got, ok := ResDirModule(undeclared); ok {
		t.Fatalf("ResDirModule of an undeclared directory = %q, want none", got)
	}
}
