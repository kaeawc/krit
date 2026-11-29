package main

import (
	"fmt"
	"strings"
)

const unreleasedHeading = "## [Unreleased]"

// sectionStart returns the index of the `## [name]` heading line, or -1.
func sectionStart(lines []string, name string) int {
	prefix := "## [" + name + "]"
	for i, line := range lines {
		if line == prefix || strings.HasPrefix(line, prefix+" ") {
			return i
		}
	}
	return -1
}

// sectionEnd returns the index of the first `## ` heading after start, or len(lines).
func sectionEnd(lines []string, start int) int {
	for i := start + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "## ") {
			return i
		}
	}
	return len(lines)
}

// assemble folds frags into changelog and returns the new text. With version empty the target is `## [Unreleased]`.
// With a version, an existing `## [version]` section is the target; otherwise `## [Unreleased]` is renamed to
// `## [version] - date` and a new empty `## [Unreleased]` goes above it. Each fragment's entries go at the top of the
// target's first heading of their category, in fragment order, so a later run with no fragments changes nothing. A
// category the target lacks gets its heading where Keep a Changelog's order puts it. Folding fragments into a
// `## [version]` that already exists, a released section, takes force, so a mistyped version fails instead.
func assemble(changelog string, frags []fragment, version, date string, force bool) (string, error) {
	lines := strings.Split(changelog, "\n")
	target := -1
	if version != "" {
		target = sectionStart(lines, version)
		if target >= 0 && len(frags) > 0 && !force {
			return "", fmt.Errorf("CHANGELOG.md already has a released %s section; check the version, or pass "+
				"-force (scripts/changelog-assemble.sh --force %s) to add these fragments to it", lines[target], version)
		}
	}
	if target < 0 {
		u := sectionStart(lines, "Unreleased")
		if u < 0 {
			return "", fmt.Errorf("CHANGELOG.md has no %q heading", unreleasedHeading)
		}
		target = u
		if version != "" {
			lines[u] = fmt.Sprintf("## [%s] - %s", version, date)
			lines = insertLines(lines, u, unreleasedHeading, "")
			target = u + 2
		}
	}
	for _, category := range categories {
		var entries []string
		for _, f := range frags {
			entries = append(entries, f.entries[category]...)
		}
		if len(entries) > 0 {
			lines = insertEntries(lines, target, category, entries)
		}
	}
	return strings.Join(lines, "\n"), nil
}

// insertEntries puts entries under the target section's first `### category` heading, creating the heading when the
// section has none.
func insertEntries(lines []string, target int, category string, entries []string) []string {
	end := sectionEnd(lines, target)
	heading := "### " + category
	for i := target + 1; i < end; i++ {
		if strings.TrimRight(lines[i], " \t") != heading {
			continue
		}
		at := i + 1
		for at < end && strings.TrimSpace(lines[at]) == "" {
			at++
		}
		block := entries
		if at == end || strings.HasPrefix(lines[at], "#") {
			// An empty heading: keep a blank line before what follows it.
			at = i + 1
			if at < len(lines) && strings.TrimSpace(lines[at]) != "" {
				block = append(append([]string{}, entries...), "")
			}
		}
		return insertLines(lines, at, block...)
	}
	// No such heading: put it before the first later category's heading, else after the section's last content.
	rank := categoryIndex(category)
	for i := target + 1; i < end; i++ {
		if name, ok := strings.CutPrefix(lines[i], "### "); ok && categoryIndex(strings.TrimSpace(name)) > rank {
			block := append([]string{heading}, entries...)
			block = append(block, "")
			if strings.TrimSpace(lines[i-1]) != "" {
				block = append([]string{""}, block...)
			}
			return insertLines(lines, i, block...)
		}
	}
	at := end
	for at > target+1 && strings.TrimSpace(lines[at-1]) == "" {
		at--
	}
	block := append([]string{"", heading}, entries...)
	if at == end && end < len(lines) {
		block = append(block, "")
	}
	return insertLines(lines, at, block...)
}

func insertLines(lines []string, at int, add ...string) []string {
	out := make([]string, 0, len(lines)+len(add))
	out = append(out, lines[:at]...)
	out = append(out, add...)
	return append(out, lines[at:]...)
}
