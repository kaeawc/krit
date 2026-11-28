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
// `## [Unreleased]`. The cut-over (#1807) is the commit that added changelog.d/README.md to main. A merge base
// without it is a branch opened before fragments, which may keep editing CHANGELOG.md until it merges. Otherwise a
// line is exempt only when the commit that added it (git blame) was authored before the cut-over: an open PR's own
// entries survive rebases, which keep author dates, but every new line needs a fragment. It returns a note when it
// skipped or exempted lines.
func check(g gitRepo, base, head string) (string, error) {
	shallow, err := g.run("rev-parse", "--is-shallow-repository")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(shallow) == "true" {
		return "", fmt.Errorf("changelog check: this clone is shallow, so the merge base or the commit that added " +
			"changelog.d/README.md may be missing. Run `git fetch --unshallow` and retry")
	}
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
	// --no-color --no-ext-diff: a user's color.diff=always or diff.external would hide the hunk headers addedLines
	// parses, and the check would pass.
	diff, err := g.run("diff", "--no-color", "--no-ext-diff", "-U0", "--no-renames", mb, head, "--", "CHANGELOG.md")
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
	authored, err := blameAuthorTimes(g, mb, head)
	if err != nil {
		return "", err
	}
	var fresh []directEdit
	for _, e := range edits {
		if t, ok := authored[e.line]; !ok || t >= cutover {
			fresh = append(fresh, e)
		}
	}
	if len(fresh) == 0 {
		return fmt.Sprintf("%d line(s) under %s come from commits authored before changelog.d/ landed; they may "+
			"stay until this branch merges", len(edits), unreleasedHeading), nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CHANGELOG.md: this branch adds %d line(s) under %s directly:\n", len(fresh), unreleasedHeading)
	for _, e := range fresh {
		fmt.Fprintf(&b, "  CHANGELOG.md:%d: %s\n", e.line, e.text)
	}
	b.WriteString(fixHint)
	return "", fmt.Errorf("%s", b.String())
}

// blameAuthorTimes maps each CHANGELOG.md line at head that a commit in mb..head added to that commit's author time.
// Lines older than mb are left out.
func blameAuthorTimes(g gitRepo, mb, head string) (map[int]int64, error) {
	// An empty --ignore-revs-file clears blame.ignoreRevsFile, which would credit lines to other commits.
	out, err := g.run("blame", "--porcelain", "--ignore-revs-file", "", mb+".."+head, "--", "CHANGELOG.md")
	if err != nil {
		return nil, err
	}
	return parseBlame(out), nil
}

var blameHeaderRe = regexp.MustCompile(`^([0-9a-f]{40,64}) \d+ (\d+)`)

// parseBlame reads `git blame --porcelain` output into final line number -> author time, leaving out boundary lines.
func parseBlame(out string) map[int]int64 {
	finalLines := map[string][]int{}
	times := map[string]int64{}
	boundary := map[string]bool{}
	sha := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "\t") {
			continue
		}
		if m := blameHeaderRe.FindStringSubmatch(line); m != nil {
			sha = m[1]
			n, _ := strconv.Atoi(m[2])
			finalLines[sha] = append(finalLines[sha], n)
			continue
		}
		if t, ok := strings.CutPrefix(line, "author-time "); ok {
			times[sha], _ = strconv.ParseInt(t, 10, 64)
		} else if line == "boundary" {
			boundary[sha] = true
		}
	}
	authored := map[int]int64{}
	for sha, lines := range finalLines {
		if boundary[sha] {
			continue
		}
		for _, n := range lines {
			authored[n] = times[sha]
		}
	}
	return authored
}

// deletedFragmentLines returns the lines of the fragments that exist at mb and not at head: what an assembly folded
// into CHANGELOG.md.
func deletedFragmentLines(g gitRepo, mb, head string) (map[string]bool, error) {
	names, err := g.run("diff", "--no-color", "--no-ext-diff", "--name-only", "--no-renames", "--diff-filter=D", mb, head,
		"--", "changelog.d/")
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
