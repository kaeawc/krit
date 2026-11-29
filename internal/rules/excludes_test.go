package rules_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/config"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

func TestMatchExcludePattern(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		pattern string
		want    bool
	}{
		{"test dir pattern matches", "src/test/kotlin/Foo.kt", "**/test/**", true},
		{"test dir pattern no match", "src/main/kotlin/Foo.kt", "**/test/**", false},
		{"suffix Test.kt matches", "src/main/kotlin/FooTest.kt", "**/*Test.kt", true},
		{"suffix Test.kt no match", "src/main/kotlin/Foo.kt", "**/*Test.kt", false},
		{"suffix Spec.kt matches", "src/main/kotlin/FooSpec.kt", "**/*Spec.kt", true},
		{"suffix Spec.kt no match", "src/main/kotlin/Foo.kt", "**/*Spec.kt", false},
		{"exact filename match", "src/main/kotlin/Foo.kt", "**/Foo.kt", true},
		{"exact filename no match", "src/main/kotlin/Bar.kt", "**/Foo.kt", false},
		{"plain glob basename", "src/main/kotlin/Foo.kt", "*.kt", true},
		{"plain glob no match", "src/main/kotlin/Foo.java", "*.kt", false},
		{"nested test dir", "project/module/src/test/java/Foo.kt", "**/test/**", true},
		{"androidTest dir", "src/androidTest/kotlin/Foo.kt", "**/androidTest/**", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := rules.IsFileExcluded(tt.path, []string{tt.pattern})
			if got != tt.want {
				t.Errorf("IsFileExcluded(%q, [%q]) = %v, want %v", tt.path, tt.pattern, got, tt.want)
			}
		})
	}
}

func TestExcludes_SkipsRuleForMatchingFile(t *testing.T) {
	code := `package test
fun check(x: Boolean) {
    if (x) {
        foo()
    } else { }
}
`

	// Write to a path that looks like a test file
	dir := t.TempDir()
	testPath := filepath.Join(dir, "src", "test", "kotlin", "FooTest.kt")
	if err := os.MkdirAll(filepath.Dir(testPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(testPath, []byte(code), 0644); err != nil {
		t.Fatal(err)
	}

	file, err := scanner.ParseFile(context.Background(), testPath)
	if err != nil {
		t.Fatal(err)
	}

	// Find EmptyElseBlock rule
	var rule *api.Rule
	for _, r := range api.Registry {
		if r.ID == "EmptyElseBlock" {
			rule = r
			break
		}
	}
	if rule == nil {
		t.Fatal("EmptyElseBlock rule not found in registry")
	}

	// Clear any prior excludes
	rules.SetRuleExcludes("EmptyElseBlock", nil)

	// Without excludes: should produce findings
	d := rules.NewDispatcher([]*api.Rule{rule}, nil)
	findings := d.Run(file)
	if findings.Len() == 0 {
		t.Fatal("expected EmptyElseBlock to fire without excludes")
	}

	// Set excludes for EmptyElseBlock
	rules.SetRuleExcludes("EmptyElseBlock", []string{"**/test/**", "**/*Test.kt"})
	defer rules.SetRuleExcludes("EmptyElseBlock", nil) // cleanup

	// With excludes: should skip the rule for this test file
	d2 := rules.NewDispatcher([]*api.Rule{rule}, nil)
	findings2 := d2.Run(file)
	if findings2.Len() != 0 {
		t.Errorf("expected EmptyElseBlock to be excluded for test file, got %d findings", findings2.Len())
	}
}

func TestExcludes_DoesNotSkipNonMatchingFile(t *testing.T) {
	code := `package test
fun check(x: Boolean) {
    if (x) {
        foo()
    } else { }
}
`

	// Write to a path that does NOT match excludes
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "src", "main", "kotlin", "Foo.kt")
	if err := os.MkdirAll(filepath.Dir(mainPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainPath, []byte(code), 0644); err != nil {
		t.Fatal(err)
	}

	file, err := scanner.ParseFile(context.Background(), mainPath)
	if err != nil {
		t.Fatal(err)
	}

	var rule *api.Rule
	for _, r := range api.Registry {
		if r.ID == "EmptyElseBlock" {
			rule = r
			break
		}
	}
	if rule == nil {
		t.Fatal("EmptyElseBlock rule not found in registry")
	}

	// Set excludes that should NOT match this file
	rules.SetRuleExcludes("EmptyElseBlock", []string{"**/test/**", "**/*Test.kt"})
	defer rules.SetRuleExcludes("EmptyElseBlock", nil)

	d := rules.NewDispatcher([]*api.Rule{rule}, nil)
	findings := d.Run(file)
	if findings.Len() == 0 {
		t.Error("expected EmptyElseBlock to fire on non-excluded main file")
	}
}

func TestExcludes_MultiplePatterns(t *testing.T) {
	code := `package test
fun check(x: Boolean) {
    if (x) {
        foo()
    } else { }
}
`

	dir := t.TempDir()

	// Test with *Spec.kt pattern
	specPath := filepath.Join(dir, "src", "main", "kotlin", "FooSpec.kt")
	if err := os.MkdirAll(filepath.Dir(specPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(specPath, []byte(code), 0644); err != nil {
		t.Fatal(err)
	}

	file, err := scanner.ParseFile(context.Background(), specPath)
	if err != nil {
		t.Fatal(err)
	}

	var rule *api.Rule
	for _, r := range api.Registry {
		if r.ID == "EmptyElseBlock" {
			rule = r
			break
		}
	}
	if rule == nil {
		t.Fatal("EmptyElseBlock rule not found in registry")
	}

	// Set excludes with multiple patterns; second should match
	rules.SetRuleExcludes("EmptyElseBlock", []string{"**/test/**", "**/*Spec.kt"})
	defer rules.SetRuleExcludes("EmptyElseBlock", nil)

	d := rules.NewDispatcher([]*api.Rule{rule}, nil)
	findings := d.Run(file)
	if findings.Len() != 0 {
		t.Errorf("expected EmptyElseBlock to be excluded for Spec file, got %d findings", findings.Len())
	}
}

func TestExcludes_ConfigIntegration(t *testing.T) {
	// Verify that SetRuleExcludes/GetRuleExcludes roundtrip works
	rules.SetRuleExcludes("TestRule", []string{"**/test/**"})
	defer rules.SetRuleExcludes("TestRule", nil)

	got := rules.GetRuleExcludes("TestRule")
	if len(got) != 1 || got[0] != "**/test/**" {
		t.Errorf("expected [**/test/**], got %v", got)
	}

	// Clearing
	rules.SetRuleExcludes("TestRule", nil)
	got = rules.GetRuleExcludes("TestRule")
	if got != nil {
		t.Errorf("expected nil after clearing, got %v", got)
	}
}

// A file dispatched without a prebuilt suppression filter (LSP/MCP) gets one
// rooted at the dispatcher's project root, so an exclude glob cannot match a
// folder above the checkout while the dispatcher's own exclude check, which
// is rooted, keeps the rule running (#1834).
func TestExcludes_FallbackFilterMatchesRootRelativePath(t *testing.T) {
	code := "package test\nfun check(x: Boolean) {\n    if (x) {\n        foo()\n    } else { }\n}\n"
	root := filepath.Join(t.TempDir(), "test", "repo")
	write := func(rel string) *scanner.File {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(code), 0o644); err != nil {
			t.Fatal(err)
		}
		file, err := scanner.ParseFile(context.Background(), p)
		if err != nil {
			t.Fatal(err)
		}
		return file
	}
	var rule *api.Rule
	for _, r := range api.Registry {
		if r.ID == "EmptyElseBlock" {
			rule = r
			break
		}
	}
	if rule == nil {
		t.Fatal("EmptyElseBlock rule not found in registry")
	}
	rules.SetRuleExcludes("EmptyElseBlock", []string{"**/test/**"})
	defer rules.SetRuleExcludes("EmptyElseBlock", nil)

	d := rules.NewDispatcher([]*api.Rule{rule}, nil)
	d.SetProjectRoot(root)
	if findings := d.Run(write("app/src/main/kotlin/Foo.kt")); findings.Len() == 0 {
		t.Error("a test/ folder above the project root excluded a production file")
	}
	if findings := d.Run(write("app/src/test/kotlin/Foo.kt")); findings.Len() != 0 {
		t.Errorf("a test/ folder inside the project must still exclude, got %d findings", findings.Len())
	}
}

// Applying a config that no longer sets a rule's excludes drops the globs an
// earlier config set. The daemon re-applies its config to the same process
// after krit.yml changes; the deleted file's excludes stayed in force and
// were written to the findings cache (#2045).
func TestApplyConfigDropsExcludesTheConfigNoLongerSets(t *testing.T) {
	const id = "SerialVersionUIDInSerializableClass"
	saved := rules.GetRuleExcludes(id)
	t.Cleanup(func() {
		rules.ApplyConfig(config.NewConfigFromData(map[string]interface{}{}))
		rules.SetRuleExcludes(id, saved)
	})
	rules.ApplyConfig(config.NewConfigFromData(map[string]interface{}{
		"style": map[string]interface{}{
			id: map[string]interface{}{"excludes": []interface{}{"**/A.kt"}},
		},
	}))
	if got := rules.GetRuleExcludes(id); len(got) != 1 {
		t.Fatalf("excludes after a config that sets them = %v, want [**/A.kt]", got)
	}
	rules.ApplyConfig(config.NewConfigFromData(map[string]interface{}{}))
	if got := rules.GetRuleExcludes(id); len(got) != 0 {
		t.Fatalf("excludes after a config without them = %v, want none", got)
	}
	if _, ok := rules.GetAllRuleExcludes()[id]; ok {
		t.Fatal("GetAllRuleExcludes still lists the dropped excludes")
	}
}
