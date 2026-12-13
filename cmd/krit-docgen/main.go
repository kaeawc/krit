// Command krit-docgen writes the per-rule documentation pages under
// docs/rules/ and the Java support matrix docs/java-support-readiness.yml.
// Run it from the repo root before `mkdocs build`:
//
//	go run ./cmd/krit-docgen
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/kaeawc/krit/config"
	"github.com/kaeawc/krit/internal/docgen"
	"github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/rules/api"
)

func main() {
	root := flag.String("root", ".", "repo root")
	out := flag.String("out", "", "output directory (default <root>/docs/rules)")
	javaReadiness := flag.String("java-readiness", "", "Java support matrix output file (default <root>/docs/java-support-readiness.yml)")
	flag.Parse()
	if *out == "" {
		*out = filepath.Join(*root, "docs", "rules")
	}
	if *javaReadiness == "" {
		*javaReadiness = filepath.Join(*root, "docs", "java-support-readiness.yml")
	}
	migration, err := os.ReadFile(filepath.Join(*root, "docs", "detekt-migration.md"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "krit-docgen:", err)
		os.Exit(1)
	}
	src := docgen.Sources{
		Fixtures:       os.DirFS(filepath.Join(*root, "tests", "fixtures")),
		DetektDefaults: config.DetektDefaults(),
		Migration:      string(migration),
		Notes:          os.DirFS(filepath.Join(*root, "docs", "rule-notes")),
	}
	if err := docgen.Generate(api.Registry, src, *out); err != nil {
		fmt.Fprintln(os.Stderr, "krit-docgen:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rule pages to %s\n", len(api.Registry), *out)
	matrix, err := rules.JavaSupportReadinessYAML()
	if err == nil {
		err = os.WriteFile(*javaReadiness, matrix, 0o644)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "krit-docgen:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote Java support matrix to %s\n", *javaReadiness)
}
