package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestSerializableUsageWarmRunAfterOtherInputsChange runs a cold scan, then changes only an input another file or the
// config holds, and checks that each warm (cached) scan reports what an uncached one does. SerializableUsage reads a
// supertype's ancestors and the file's package's declarations through the resolver, and its `packages` option from
// krit.yml; none of them is in the edited file's own content.
func TestSerializableUsageWarmRunAfterOtherInputsChange(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/main/kotlin/p/Base.kt", "package p\n\nopen class Base\n")
	write("src/main/kotlin/p/Child.kt", "package p\n\nimport java.io.Serializable\n\nclass Child : Base(), Serializable\n")
	write("src/main/kotlin/p/Star.kt", "package p\n\nimport java.io.*\n\nclass Star : Serializable\n")
	scan := func(extra ...string) []string {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-type-oracle", "--enable-rules", "SerializableUsage", "-f", "json", "-q"}, extra...)
		stdout, stderr, code := runKrit(t, append(args, dir)...)
		if code > 1 {
			t.Fatalf("krit exited %d: %s", code, stderr)
		}
		var report struct {
			Findings []scopeFinding `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout)
		}
		var keys []string
		for _, f := range report.Findings {
			if f.Rule == "SerializableUsage" {
				keys = append(keys, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
			}
		}
		sort.Strings(keys)
		return keys
	}
	check := func(step string, want []string) {
		t.Helper()
		warm := scan()
		uncached := scan("--no-cache")
		if strings.Join(warm, "\n") != strings.Join(uncached, "\n") {
			t.Fatalf("%s: warm scan differs from --no-cache:\nwarm:     %v\nno-cache: %v", step, warm, uncached)
		}
		if strings.Join(uncached, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s: want %v, got %v", step, want, uncached)
		}
	}
	check("cold", []string{"Child.kt:5", "Star.kt:5"})
	// Base becomes Parcelable; Child.kt is unchanged.
	write("src/main/kotlin/p/Base.kt", "package p\n\nimport android.os.Parcelable\n\nabstract class Base : Parcelable\n")
	check("parcelable supertype", []string{"Star.kt:5"})
	// A new file declares p.Serializable, which wins over the `java.io.*` import in Star.kt.
	write("src/main/kotlin/p/Serializable.kt", "package p\n\ninterface Serializable\n")
	check("same-package lookalike", nil)
	write("src/main/kotlin/p/Serializable.kt", "package q\n\ninterface Serializable\n")
	check("lookalike moved away", []string{"Star.kt:5"})
	// Only the config changes.
	write("krit.yml", "slack-lint:\n  SerializableUsage:\n    packages: [other]\n")
	check("packages filter", nil)
}

// A nested Serializable that another file's class declares shadows the import inside its subclasses (#2052), so
// adding or removing it there must re-analyze the subclass's file on a warm run.
func TestSerializableUsageWarmRunAfterInheritedNestedTypeChanges(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("src/main/kotlin/p/Base.kt", "package p\n\nopen class Base\n")
	write("src/main/kotlin/p/Sub.kt", "package p\n\nimport java.io.Serializable\n\nclass Sub : Base() {\n    class Inner : Serializable\n}\n")
	scan := func(extra ...string) []string {
		t.Helper()
		args := append([]string{"--no-daemon", "--no-type-oracle", "--enable-rules", "SerializableUsage", "-f", "json", "-q"}, extra...)
		stdout, stderr, code := runKrit(t, append(args, dir)...)
		if code > 1 {
			t.Fatalf("krit exited %d: %s", code, stderr)
		}
		var report struct {
			Findings []scopeFinding `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout)
		}
		var keys []string
		for _, f := range report.Findings {
			if f.Rule == "SerializableUsage" {
				keys = append(keys, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
			}
		}
		sort.Strings(keys)
		return keys
	}
	check := func(step string, want []string) {
		t.Helper()
		warm := scan()
		uncached := scan("--no-cache")
		if strings.Join(warm, "\n") != strings.Join(uncached, "\n") {
			t.Fatalf("%s: warm scan differs from --no-cache:\nwarm:     %v\nno-cache: %v", step, warm, uncached)
		}
		if strings.Join(uncached, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s: want %v, got %v", step, want, uncached)
		}
	}
	check("cold", []string{"Sub.kt:6"})
	write("src/main/kotlin/p/Base.kt", "package p\n\nopen class Base {\n    interface Serializable\n}\n")
	check("nested Serializable added to the superclass", nil)
	write("src/main/kotlin/p/Base.kt", "package p\n\nopen class Base\n")
	check("nested Serializable removed again", []string{"Sub.kt:6"})
}

// A project without Kotlin files gets no source index, so a Java source class looks like a library class to the
// resolver. The nested Serializable that Base declares must still shadow java.io's inside Sub (#2065 review); a
// class with no other supertype is still reported.
func TestSerializableUsageJavaOnlyProject(t *testing.T) {
	dir := t.TempDir()
	for rel, content := range map[string]string{
		"src/main/java/q/Base.java": "package q;\n\npublic class Base {\n  public interface Serializable {}\n}\n",
		"src/main/java/p/Sub.java": "package p;\n\nimport java.io.Serializable;\nimport q.Base;\n\nclass Sub extends Base {\n" +
			"  static class Inner implements Serializable {}\n}\n",
		"src/main/java/p/Plain.java": "package p;\n\nimport java.io.Serializable;\n\nclass Plain implements Serializable {}\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	stdout, stderr, code := runKrit(t, "--no-daemon", "--no-cache", "--no-type-oracle", "--enable-rules", "SerializableUsage", "-f", "json", "-q", dir)
	if code > 1 {
		t.Fatalf("krit exited %d: %s", code, stderr)
	}
	var report struct {
		Findings []scopeFinding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &report); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout)
	}
	var got []string
	for _, f := range report.Findings {
		if f.Rule == "SerializableUsage" {
			got = append(got, fmt.Sprintf("%s:%d", filepath.Base(f.File), f.Line))
		}
	}
	sort.Strings(got)
	if strings.Join(got, "\n") != "Plain.java:5" {
		t.Errorf("want only Plain.java:5, got %v", got)
	}
}
