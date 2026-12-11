package oracle

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func writeSource(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A krit_aspect action scans a target's files, not its directories (#2353):
// the target's Java must still be a compile source, or Kotlin calling it is
// gated on an unresolved reference.
func TestFindSourceDirsKeepsScannedJavaFilesOutsideAnyRoot(t *testing.T) {
	root := t.TempDir()
	kt := writeSource(t, filepath.Join(root, "app", "src", "main", "kotlin", "p", "VisitLabel.kt"), "package p\n")
	java := writeSource(t, filepath.Join(root, "app", "src", "main", "java", "p", "VisitCounter.java"), "package p; class VisitCounter {}\n")
	got := FindSourceDirs([]string{kt, java})
	if want := []string{java}; !reflect.DeepEqual(got, want) {
		t.Fatalf("FindSourceDirs(files) = %v, want %v", got, want)
	}
	if CompilesKotlinRoots(got) {
		t.Errorf("CompilesKotlinRoots(%v) = true, want false: Java file roots alone give an oracle nothing to compile", got)
	}
}

func TestFindSourceDirsDoesNotRepeatJavaFileUnderAFoundRoot(t *testing.T) {
	root := t.TempDir()
	javaDir := filepath.Join(root, "app", "src", "main", "java")
	java := writeSource(t, filepath.Join(javaDir, "p", "A.java"), "package p; class A {}\n")
	got := FindSourceDirs([]string{root, java})
	if want := []string{javaDir}; !reflect.DeepEqual(got, want) {
		t.Fatalf("FindSourceDirs = %v, want %v", got, want)
	}
}

func TestFindSourceDirsSkipsScannedJavaOfNonJVMSourceSets(t *testing.T) {
	root := t.TempDir()
	java := writeSource(t, filepath.Join(root, "src", "jsMain", "java", "A.java"), "class A {}\n")
	if got := FindSourceDirs([]string{java}); len(got) != 0 {
		t.Fatalf("FindSourceDirs(jsMain java) = %v, want none", got)
	}
}

func TestFindSourceDirsKeepsScannedJavaOutsideGradleLayout(t *testing.T) {
	root := t.TempDir()
	java := writeSource(t, filepath.Join(root, "lib", "A.java"), "class A {}\n")
	missing := filepath.Join(root, "lib", "Gone.java")
	notJava := writeSource(t, filepath.Join(root, "lib", "B.kt"), "class B\n")
	got := FindSourceDirs([]string{java, java, missing, notJava})
	if want := []string{java}; !reflect.DeepEqual(got, want) {
		t.Fatalf("FindSourceDirs = %v, want %v", got, want)
	}
}

func TestUnionSourceDirsDropsJavaFileHeldByAModelRoot(t *testing.T) {
	root := t.TempDir()
	javaDir := filepath.Join(root, "app", "src", "main", "java")
	java := writeSource(t, filepath.Join(javaDir, "p", "A.java"), "package p; class A {}\n")
	other := writeSource(t, filepath.Join(root, "lib", "B.java"), "class B {}\n")
	got := UnionSourceDirs([]string{java, other}, []string{javaDir})
	if want := []string{other, javaDir}; !reflect.DeepEqual(got, want) {
		t.Fatalf("UnionSourceDirs = %v, want %v", got, want)
	}
}

func TestCompilesKotlinRootsWithADirectoryRoot(t *testing.T) {
	root := t.TempDir()
	java := writeSource(t, filepath.Join(root, "A.java"), "class A {}\n")
	if !CompilesKotlinRoots([]string{java, root}) {
		t.Error("CompilesKotlinRoots(java file + directory) = false, want true")
	}
	if CompilesKotlinRoots(nil) {
		t.Error("CompilesKotlinRoots(nil) = true, want false")
	}
}
