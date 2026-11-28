package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// categories are the Keep a Changelog headings a fragment may use, in the order CHANGELOG.md lists them.
var categories = []string{"Added", "Changed", "Deprecated", "Removed", "Fixed", "Security"}

const readmeName = "README.md"

var fragmentNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*\.md$`)

// fragment is one changelog.d/*.md file: its entry lines under each category, in file order.
type fragment struct {
	name    string
	entries map[string][]string
}

func categoryIndex(name string) int {
	for i, c := range categories {
		if c == name {
			return i
		}
	}
	return -1
}

// parseFragment validates a fragment and returns its entries. A fragment holds `### <Category>` headings, each with
// at least one `- ` bullet; indented lines continue the bullet above them, and blank lines are dropped.
func parseFragment(name, text string) (fragment, []string) {
	f := fragment{name: name, entries: map[string][]string{}}
	var problems []string
	bad := func(line int, format string, args ...any) {
		problems = append(problems, fmt.Sprintf("changelog.d/%s:%d: %s", name, line, fmt.Sprintf(format, args...)))
	}
	if !fragmentNameRe.MatchString(name) {
		bad(1, "name it <issue>-<slug>.md, such as 1807-changelog-fragments.md")
	}
	// state: before any heading, under a known heading, or under an unknown one (already reported, so its
	// bullets are not reported again).
	const (
		noHeading = iota
		known
		unknown
	)
	state, current, headingLine, bullets := noHeading, "", 0, 0
	closeHeading := func() {
		if state == known && bullets == 0 {
			bad(headingLine, "### %s has no `- ` bullet under it", current)
		}
	}
	for i, line := range strings.Split(text, "\n") {
		n := i + 1
		line = strings.TrimRight(line, " \t\r")
		switch {
		case line == "":
		case strings.HasPrefix(line, "### "):
			closeHeading()
			current, headingLine, bullets = strings.TrimSpace(strings.TrimPrefix(line, "### ")), n, 0
			state = known
			if categoryIndex(current) < 0 {
				bad(n, "unknown heading %q; use one of ### %s", line, strings.Join(categories, ", ### "))
				state = unknown
			}
		case strings.HasPrefix(line, "#"):
			bad(n, "only `### <Category>` headings belong in a fragment; the release heading comes from CHANGELOG.md")
		case strings.HasPrefix(line, "- "):
			bullets++
			switch state {
			case noHeading:
				bad(n, "a bullet needs a `### <Category>` heading above it")
			case known:
				f.entries[current] = append(f.entries[current], line)
			}
		case line[0] == ' ' || line[0] == '\t':
			switch {
			case bullets == 0:
				bad(n, "an indented line must continue a `- ` bullet")
			case state == known:
				f.entries[current] = append(f.entries[current], line)
			}
		default:
			bad(n, "write each entry as a `- ` bullet; indent its continuation lines")
		}
	}
	closeHeading()
	if len(problems) == 0 && len(f.entries) == 0 {
		bad(1, "no entries; add a `### <Category>` heading (%s) and at least one `- ` bullet", strings.Join(categories, ", "))
	}
	return f, problems
}

// loadFragments reads and validates every fragment in dir, sorted by fragmentLess. A missing dir has no fragments.
func loadFragments(dir string) ([]fragment, error) {
	ents, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names, problems []string
	for _, e := range ents {
		switch {
		case e.Name() == readmeName:
		case e.IsDir():
			problems = append(problems, fmt.Sprintf("changelog.d/%s: fragments are files directly in changelog.d/, not directories", e.Name()))
		case !strings.HasSuffix(e.Name(), ".md"):
			problems = append(problems, fmt.Sprintf("changelog.d/%s: a fragment is a .md file", e.Name()))
		default:
			names = append(names, e.Name())
		}
	}
	sort.Slice(names, func(i, j int) bool { return fragmentLess(names[i], names[j]) })
	var frags []fragment
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		f, p := parseFragment(name, string(data))
		problems = append(problems, p...)
		frags = append(frags, f)
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("%s\nSee changelog.d/README.md for the fragment format", strings.Join(problems, "\n"))
	}
	return frags, nil
}

// fragmentLess orders fragments by their leading issue number, then by name, so 999-x sorts before 1000-y.
func fragmentLess(a, b string) bool {
	na, ra := leadingNumber(a)
	nb, rb := leadingNumber(b)
	if ra && rb && na != nb {
		return na < nb
	}
	if ra != rb {
		return ra
	}
	return a < b
}

func leadingNumber(s string) (int, bool) {
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	n, err := strconv.Atoi(s[:end])
	return n, err == nil
}
