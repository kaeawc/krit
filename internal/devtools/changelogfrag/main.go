// Command changelogfrag manages the changelog.d/ fragments that replace direct CHANGELOG.md edits (#1807).
//
//	go run ./internal/devtools/changelogfrag lint
//	go run ./internal/devtools/changelogfrag assemble [-version X.Y.Z [-date YYYY-MM-DD] [-force]]
//	go run ./internal/devtools/changelogfrag check [-base REV] [-head REV]
//
// lint validates every fragment. assemble folds them into CHANGELOG.md (scripts/changelog-assemble.sh) and deletes
// them. check fails when a branch adds lines under CHANGELOG.md's `## [Unreleased]` by hand (scripts/pre-push.sh and
// CI's changelog job). Run it from the repository root.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const usage = "usage: changelogfrag lint | assemble [-version X.Y.Z [-date YYYY-MM-DD] [-force]] | check [-base REV] [-head REV]"

var versionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)

func main() {
	if err := run(os.Args[1:], "."); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, root string) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", usage)
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	dir := filepath.Join(root, "changelog.d")
	switch args[0] {
	case "lint":
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		frags, err := loadFragments(dir)
		if err != nil {
			return err
		}
		fmt.Printf("changelog.d: %d fragment(s) OK\n", len(frags))
		return nil
	case "assemble":
		version := fs.String("version", "", "fold into ## [X.Y.Z], renaming ## [Unreleased] when that section is missing")
		date := fs.String("date", time.Now().UTC().Format("2006-01-02"), "release date for a new ## [X.Y.Z] heading")
		force := fs.Bool("force", false, "fold into an ## [X.Y.Z] section that already exists")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		v := strings.TrimPrefix(*version, "v")
		if v != "" && !versionRe.MatchString(v) {
			return fmt.Errorf("-version %q is not X.Y.Z", *version)
		}
		return assembleFiles(root, dir, v, *date, *force)
	case "check":
		base := fs.String("base", "origin/main", "compare with the merge base of this revision and -head")
		head := fs.String("head", "HEAD", "revision to check")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		note, err := check(gitRepo{dir: root}, *base, *head)
		if err != nil {
			return err
		}
		if note != "" {
			fmt.Println("changelog check skipped: " + note)
		} else {
			fmt.Println("changelog check: no direct edits under " + unreleasedHeading)
		}
		return nil
	}
	return fmt.Errorf("unknown command %q\n%s", args[0], usage)
}

// assembleFiles validates every fragment, writes CHANGELOG.md, then deletes the fragments it folded in. An invalid
// fragment changes nothing.
func assembleFiles(root, dir, version, date string, force bool) error {
	frags, err := loadFragments(dir)
	if err != nil {
		return err
	}
	path := filepath.Join(root, "CHANGELOG.md")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	out, err := assemble(string(data), frags, version, date, force)
	if err != nil {
		return err
	}
	if out != string(data) {
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(out), 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, path); err != nil {
			return err
		}
	}
	for _, f := range frags {
		if err := os.Remove(filepath.Join(dir, f.name)); err != nil {
			return err
		}
		fmt.Printf("folded changelog.d/%s\n", f.name)
	}
	target := unreleasedHeading
	if version != "" {
		target = "## [" + version + "]"
	}
	fmt.Printf("CHANGELOG.md: %d fragment(s) under %s\n", len(frags), target)
	return nil
}
