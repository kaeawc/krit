package android

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func mkdirs(t *testing.T, root string, rels ...string) {
	t.Helper()
	for _, rel := range rels {
		if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(rel)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestResSrcDirsFromBuildScript(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, "custom/res", "extra/res", "more/res", "kts/res", "legacy/res", "src/test/res", "tests/res", "debugres", "named/res")
	script := filepath.Join(root, "build.gradle")
	abs := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	for _, tc := range []struct {
		name, content string
		want          []string
	}{
		{"groovy assign list", `android { sourceSets { main { res.srcDirs = ['custom/res', 'extra/res'] } } }`, []string{"custom/res", "extra/res"}},
		{"groovy plus-assign", "android {\n sourceSets {\n  main {\n   res.srcDirs += 'more/res'\n  }\n }\n}", []string{"more/res"}},
		{"groovy srcDir", "sourceSets {\n main {\n  res.srcDir 'legacy/res'\n }\n}", []string{"legacy/res"}},
		{"kotlin call", "android {\n sourceSets {\n  getByName(\"main\") {\n   res.srcDirs(\"kts/res\", \"extra/res\")\n  }\n }\n}", []string{"kts/res", "extra/res"}},
		{"kotlin set", "android { sourceSets { named(\"debug\") { res.setSrcDirs(listOf(\"debugres\")) } } }", []string{"debugres"}},
		{"res block", "sourceSets { main { res { srcDirs = ['named/res'] } } }", []string{"named/res"}},
		{"direct", "android.sourceSets.main.res.srcDirs = ['custom/res']\nsourceSets[\"debug\"].res.srcDirs += \"debugres\"", []string{"custom/res", "debugres"}},
		{"project dir prefix", "sourceSets { main { res.srcDirs = [\"$projectDir/custom/res\", \"${projectDir}/extra/res\"] } }", []string{"custom/res", "extra/res"}},
		{"test source sets are left out", "sourceSets { test { res.srcDirs = ['tests/res'] }\n androidTest { res.srcDirs = ['tests/res'] } }", nil},
		{"missing dirs and outside dirs", "sourceSets { main { res.srcDirs = ['nope/res', '../elsewhere', '/tmp'] } }", nil},
		{"computed paths", "sourceSets { main { res.srcDirs = [dir, \"$buildDir/gen/res\", rootProject.file('x')] } }", nil},
		{"commented out", "sourceSets { main {\n // res.srcDirs = ['custom/res']\n } }", nil},
		{"comment marker in a string", "sourceSets { main { res.srcDirs = ['custom/res'] } }\nurl 'https://example.com'", []string{"custom/res"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ResSrcDirsFromBuildScript(script, tc.content)
			var want []string
			for _, rel := range tc.want {
				want = append(want, abs(rel))
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %v, want %v", got, want)
			}
		})
	}
}

func TestDetectProjectFindsDeclaredAndFlatResDirs(t *testing.T) {
	root := t.TempDir()
	mkdirs(t, root, "eclipse/res", "gradle/src/main/res", "gradle/custom/res", "gradle/src/main/java", "gradle/src/debug/res")
	write := func(rel, body string) {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("eclipse/AndroidManifest.xml", "<manifest/>")
	write("gradle/src/main/AndroidManifest.xml", "<manifest/>")
	write("gradle/build.gradle", "android { sourceSets { main { res.srcDirs += 'custom/res' } } }")
	proj := DetectProject([]string{root})
	want := map[string]bool{
		filepath.Join(root, "eclipse", "res"):               true,
		filepath.Join(root, "gradle", "src", "main", "res"): true,
		filepath.Join(root, "gradle", "custom", "res"):      true,
	}
	got := map[string]bool{}
	for _, d := range proj.ResDirs {
		got[d] = true
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ResDirs = %v, want %v (src/debug/res stays with the sibling-source-set helpers)", proj.ResDirs, want)
	}
}
