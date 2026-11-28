package module

import (
	"fmt"
	"path/filepath"
	"testing"
)

func TestFileToModule(t *testing.T) {
	root := "/project"
	g := NewModuleGraph(root)
	g.Modules[":app"] = &Module{
		Path: ":app",
		Dir:  filepath.Join(root, "app"),
	}
	g.Modules[":core:util"] = &Module{
		Path: ":core:util",
		Dir:  filepath.Join(root, "core", "util"),
	}
	g.Modules[":core"] = &Module{
		Path: ":core",
		Dir:  filepath.Join(root, "core"),
	}

	tests := []struct {
		file string
		want string
	}{
		{"/project/app/src/main/kotlin/Foo.kt", ":app"},
		{"/project/core/util/src/main/kotlin/Bar.kt", ":core:util"},
		{"/project/core/src/main/kotlin/Baz.kt", ":core"},
		{"/project/unknown/Foo.kt", ""},
		{"/other/project/app/Foo.kt", ""},
	}

	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			got := g.FileToModule(tt.file)
			if got != tt.want {
				t.Errorf("FileToModule(%q) = %q, want %q", tt.file, got, tt.want)
			}
		})
	}
}

func TestFileToModuleLongestMatch(t *testing.T) {
	root := "/project"
	g := NewModuleGraph(root)
	g.Modules[":samples"] = &Module{
		Path: ":samples",
		Dir:  filepath.Join(root, "samples"),
	}
	g.Modules[":samples:star"] = &Module{
		Path: ":samples:star",
		Dir:  filepath.Join(root, "samples", "star"),
	}
	g.Modules[":samples:star:apk"] = &Module{
		Path: ":samples:star:apk",
		Dir:  filepath.Join(root, "samples", "star", "apk"),
	}

	got := g.FileToModule("/project/samples/star/apk/src/main/kotlin/Main.kt")
	if got != ":samples:star:apk" {
		t.Errorf("expected :samples:star:apk, got %q", got)
	}

	got = g.FileToModule("/project/samples/star/src/main/kotlin/Main.kt")
	if got != ":samples:star" {
		t.Errorf("expected :samples:star, got %q", got)
	}
}

// Sibling builds can include the same directory, so two modules share it.
// The smaller path wins every time instead of the map's iteration order.
func TestFileToModuleSharedDirectoryIsDeterministic(t *testing.T) {
	root := "/project"
	g := NewModuleGraph(root)
	shared := filepath.Join(root, "shared")
	for _, p := range []string{":web:shared", ":app:shared", ":shared-tools"} {
		g.Modules[p] = &Module{Path: p, Dir: shared}
	}
	for range 50 {
		if got := g.FileToModule(filepath.Join(shared, "src", "A.kt")); got != ":app:shared" {
			t.Fatalf("FileToModule = %q, want :app:shared", got)
		}
	}
}

// FileToModule runs for every source file of a module-aware scan, once per
// module per file, so the containment check must not allocate.
func BenchmarkFileToModule(b *testing.B) {
	root := b.TempDir()
	g := NewModuleGraph(root)
	for i := 0; i < 160; i++ {
		p := fmt.Sprintf(":m%d", i)
		g.Modules[p] = &Module{Path: p, Dir: filepath.Join(root, fmt.Sprintf("m%d", i))}
	}
	b.Chdir(root)
	rel := filepath.Join("m77", "src", "main", "kotlin", "A.kt")
	abs := filepath.Join(root, rel)
	b.Run("absolute", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			g.FileToModule(abs)
		}
	})
	b.Run("relative", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			g.FileToModule(rel)
		}
	})
}
