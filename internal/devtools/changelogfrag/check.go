package main

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

const fixHint = "Add a changelog.d/ fragment instead; see changelog.d/README.md. To reword an existing entry, delete it " +
	"from CHANGELOG.md and put the new wording in a fragment."

// directEdit is a line a branch added under CHANGELOG.md's `## [Unreleased]` by hand.
type directEdit struct {
	line int
	text string
}

// directEdits returns the added lines (1-based numbers in changelog) that fall inside `## [Unreleased]`, skipping
// blank lines, headings, and lines that came from a fragment the same change deleted (an assembly).
func directEdits(changelog string, added []int, assembled map[string]bool) []directEdit {
	lines := strings.Split(changelog, "\n")
	u := sectionStart(lines, "Unreleased")
	if u < 0 {
		return nil
	}
	end := sectionEnd(lines, u)
	var out []directEdit
	for _, n := range added {
		i := n - 1
		if i <= u || i >= end {
			continue
		}
		text := strings.TrimRight(lines[i], " \t\r")
		if strings.TrimSpace(text) == "" || strings.HasPrefix(text, "#") || assembled[text] {
			continue
		}
		out = append(out, directEdit{line: n, text: text})
	}
	return out
}

var hunkRe = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// addedLines parses `git diff -U0` output into the new-file line numbers it adds.
func addedLines(diff string) []int {
	var out []int
	for _, line := range strings.Split(diff, "\n") {
		m := hunkRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		start, _ := strconv.Atoi(m[1])
		count := 1
		if m[2] != "" {
			count, _ = strconv.Atoi(m[2])
		}
		for i := 0; i < count; i++ {
			out = append(out, start+i)
		}
	}
	return out
}

type gitRepo struct{ dir string }

func (g gitRepo) run(args ...string) (string, error) {
	// #nosec G702 -- runs git, no shell, on revisions the developer or CI passes in.
	cmd := exec.CommandContext(context.Background(), "git", append([]string{"-C", g.dir}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// check fails when the branch head (compared with its merge base with base) adds lines under CHANGELOG.md's
// `## [Unreleased]`. The cut-over (#1807) is the commit that added changelog.d/README.md to the merge base: a merge
// base without it, or a branch holding a commit authored before it, is a PR opened before fragments and may keep its
// CHANGELOG.md edits until it merges. It returns a note saying why it skipped, if it did.
func check(g gitRepo, base, head string) (string, error) {
	mbOut, err := g.run("merge-base", base, head)
	if err != nil {
		return "", err
	}
	mb := strings.TrimSpace(mbOut)
	// --first-parent: on main's own history the adding commit is the squash or merge commit, dated when it landed.
	cutOut, err := g.run("log", "--first-parent", "--diff-filter=A", "--format=%ct", mb, "--", "changelog.d/"+readmeName)
	if err != nil {
		return "", err
	}
	adds := strings.Fields(cutOut)
	if len(adds) == 0 {
		return "the merge base predates changelog.d/; this branch may edit CHANGELOG.md directly", nil
	}
	cutover, err := strconv.ParseInt(adds[len(adds)-1], 10, 64)
	if err != nil {
		return "", err
	}
	dates, err := g.run("log", "--no-merges", "--format=%at %h", mb+".."+head)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(strings.TrimSpace(dates), "\n") {
		at, sha, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		if t, err := strconv.ParseInt(at, 10, 64); err == nil && t < cutover {
			return fmt.Sprintf("commit %s was authored before changelog.d/ landed; this branch may edit CHANGELOG.md "+
				"directly until it merges", sha), nil
		}
	}
	diff, err := g.run("diff", "-U0", "--no-renames", mb, head, "--", "CHANGELOG.md")
	if err != nil || diff == "" {
		return "", err
	}
	changelog, err := g.run("show", head+":CHANGELOG.md")
	if err != nil {
		return "", err
	}
	assembled, err := deletedFragmentLines(g, mb, head)
	if err != nil {
		return "", err
	}
	edits := directEdits(changelog, addedLines(diff), assembled)
	if len(edits) == 0 {
		return "", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CHANGELOG.md: this branch adds %d line(s) under %s directly:\n", len(edits), unreleasedHeading)
	for _, e := range edits {
		fmt.Fprintf(&b, "  CHANGELOG.md:%d: %s\n", e.line, e.text)
	}
	b.WriteString(fixHint)
	return "", fmt.Errorf("%s", b.String())
}

// deletedFragmentLines returns the lines of the fragments that exist at mb and not at head: what an assembly folded
// into CHANGELOG.md.
func deletedFragmentLines(g gitRepo, mb, head string) (map[string]bool, error) {
	names, err := g.run("diff", "--name-only", "--no-renames", "--diff-filter=D", mb, head, "--", "changelog.d/")
	if err != nil {
		return nil, err
	}
	lines := map[string]bool{}
	for _, path := range strings.Fields(names) {
		if path == "changelog.d/"+readmeName {
			continue
		}
		text, err := g.run("show", mb+":"+path)
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(text, "\n") {
			lines[strings.TrimRight(line, " \t\r")] = true
		}
	}
	return lines, nil
}
