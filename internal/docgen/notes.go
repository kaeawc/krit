package docgen

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/kaeawc/krit/internal/rules/api"
)

// Rule notes are hand-written prose kept beside the generated pages (#2195):
//
//   - docs/rule-notes/<RuleID>.md is one rule's semantics, divergences and limits,
//     included in that rule's page.
//   - docs/rule-notes/_groups/<slug>.md is shared prose for a port batch or library. Its
//     YAML front matter gives a title, the index section it is listed under and the
//     member rules; it gets its own page under rules/notes/ and is included in each
//     member's page.
//
// Links in a note are written relative to the note file, as on GitHub; docgen rewrites
// them for the generated page. A note for an unregistered rule fails generation.

const (
	groupsDir = "_groups"
	// notesOut is the generated directory, under the docs rules directory, for the group
	// pages and their index.
	notesOut = "notes"
	// notesSrc is the source directory relative to the docs directory.
	notesSrc = "rule-notes"
)

// ruleNote is one rule's own note.
type ruleNote struct {
	body string // markdown, links rewritten relative to the docs directory
}

// groupNote is a note shared by several rules.
type groupNote struct {
	Slug    string   `yaml:"-"` // from the file name, never the front matter
	Title   string   `yaml:"title"`
	Section string   `yaml:"section"`
	Rules   []string `yaml:"rules"`
	body    string
}

type notes struct {
	rules  map[string]ruleNote
	groups []*groupNote            // sorted by section, then title
	byRule map[string][]*groupNote // rule ID -> groups listing it
}

var frontMatter = regexp.MustCompile(`(?s)\A---\n(.*?)\n---\n`)

// loadNotes reads src.Notes and checks every note names a registered rule.
func loadNotes(rs []*api.Rule, fsys fs.FS) (notes, error) {
	n := notes{rules: map[string]ruleNote{}, byRule: map[string][]*groupNote{}}
	if fsys == nil {
		return n, nil
	}
	known := map[string]bool{}
	byID := map[string]*api.Rule{}
	for _, r := range rs {
		known[r.ID] = true
		byID[r.ID] = r
	}
	target := func(p string) string { return generatedPath(p, byID) }
	var errs []error
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && p != groupsDir {
				errs = append(errs, fmt.Errorf("%s/%s: rule notes take no subdirectories besides %s", notesSrc, p, groupsDir))
				return fs.SkipDir
			}
			return nil
		}
		if path.Ext(p) != ".md" {
			errs = append(errs, fmt.Errorf("%s/%s: not a .md note", notesSrc, p))
			return nil
		}
		raw, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		// A Windows checkout with core.autocrlf writes CRLF; the notes are parsed as LF.
		data := strings.ReplaceAll(string(raw), "\r\n", "\n")
		if path.Dir(p) == groupsDir {
			g, err := parseGroup(p, data, known, target)
			if err != nil {
				errs = append(errs, err)
				return nil
			}
			n.groups = append(n.groups, g)
			return nil
		}
		if p == "README.md" {
			return nil // guidance for authors, not a rule
		}
		id := strings.TrimSuffix(p, ".md")
		if !known[id] {
			errs = append(errs, fmt.Errorf("%s/%s: no registered rule %s", notesSrc, p, id))
			return nil
		}
		body := strings.TrimSpace(data)
		if body == "" {
			errs = append(errs, fmt.Errorf("%s/%s: empty note", notesSrc, p))
			return nil
		}
		n.rules[id] = ruleNote{body: rebaseLinks(body, notesSrc, target)}
		return nil
	})
	if err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return n, errors.Join(errs...)
	}
	sort.Slice(n.groups, func(i, j int) bool {
		a, b := n.groups[i], n.groups[j]
		if a.Section != b.Section {
			return a.Section < b.Section
		}
		return strings.ToLower(a.Title) < strings.ToLower(b.Title)
	})
	for _, g := range n.groups {
		for _, id := range g.Rules {
			n.byRule[id] = append(n.byRule[id], g)
		}
	}
	return n, nil
}

func parseGroup(p, text string, known map[string]bool, target func(string) string) (*groupNote, error) {
	m := frontMatter.FindStringSubmatch(text)
	if m == nil {
		return nil, fmt.Errorf("%s/%s: a group note starts with --- front matter (title, section, rules)", notesSrc, p)
	}
	g := &groupNote{Slug: strings.TrimSuffix(path.Base(p), ".md")}
	dec := yaml.NewDecoder(strings.NewReader(m[1]))
	dec.KnownFields(true)
	if err := dec.Decode(g); err != nil {
		return nil, fmt.Errorf("%s/%s: front matter: %w", notesSrc, p, err)
	}
	switch {
	case g.Title == "":
		return nil, fmt.Errorf("%s/%s: front matter needs a title", notesSrc, p)
	case g.Section == "":
		return nil, fmt.Errorf("%s/%s: front matter needs a section", notesSrc, p)
	case len(g.Rules) == 0:
		return nil, fmt.Errorf("%s/%s: front matter lists no rules", notesSrc, p)
	case g.Slug == "index":
		return nil, fmt.Errorf("%s/%s: index is the generated group index", notesSrc, p)
	}
	seen := map[string]bool{}
	for _, id := range g.Rules {
		if !known[id] {
			return nil, fmt.Errorf("%s/%s: no registered rule %s", notesSrc, p, id)
		}
		if seen[id] {
			return nil, fmt.Errorf("%s/%s: rule %s listed twice", notesSrc, p, id)
		}
		seen[id] = true
	}
	g.body = rebaseLinks(strings.TrimSpace(text[len(m[0]):]), notesSrc+"/"+groupsDir, target)
	return g, nil
}

// mdLink matches an inline link or image target: ](target), ](<target>) or
// ](target "title"). Group 1 is an angle-bracketed target without its delimiters,
// group 2 a bare target and group 3 the optional title.
var mdLink = regexp.MustCompile(`\]\((?:<([^<>\n]*)>|([^)\s]+))((?:\s+"[^"]*")?)\)`)

// rebaseLinks rewrites relative link targets written from dir (relative to the docs
// directory) to be relative to the docs directory itself, behind docsRootMark, which
// relink later turns into a path from the output page. target maps a note source
// path to the page generated from it. Links inside code spans and fenced code
// blocks are left alone.
func rebaseLinks(body, dir string, target func(string) string) string {
	rebase := func(t string) (string, bool) {
		if !isRelativeTarget(t) {
			return t, false
		}
		file, frag, _ := strings.Cut(t, "#")
		resolved := target(path.Clean(path.Join(dir, file)))
		if frag != "" {
			resolved += "#" + frag
		}
		return docsRootMark + resolved, true
	}
	inline := func(s string) string {
		return mdLink.ReplaceAllStringFunc(s, func(link string) string {
			m := mdLink.FindStringSubmatch(link)
			dest, open, closing := m[2], "", ""
			if strings.HasPrefix(link, "](<") {
				dest, open, closing = m[1], "<", ">"
			}
			t, ok := rebase(dest)
			if !ok {
				return link
			}
			return "](" + open + t + closing + m[3] + ")"
		})
	}
	var out strings.Builder
	var fence fenceTracker
	for _, ln := range strings.SplitAfter(body, "\n") {
		switch m := refDef.FindStringSubmatchIndex(ln); {
		case fence.inCode(ln):
			out.WriteString(ln)
		case m != nil:
			t, _ := rebase(ln[m[2]:m[3]])
			out.WriteString(ln[:m[2]] + t + ln[m[3]:])
		default:
			out.WriteString(mapOutsideCodeSpans(ln, inline))
		}
	}
	return out.String()
}

// refDef matches a reference-style link definition, `[label]: target`; group 1 is the
// target. Footnote definitions (`[^n]: text`) are excluded, so their text goes through
// the inline-link path instead.
var refDef = regexp.MustCompile(`^ {0,3}\[[^\]^][^\]]*\]:[ \t]*<?([^\s>]+)`)

// fenceTracker tracks fenced code blocks line by line. A block closes only on a fence of
// the same character at least as long as its opener, as CommonMark requires.
type fenceTracker struct {
	ch byte
	n  int
}

// inCode reports whether ln opens, continues or closes a fenced code block.
func (f *fenceTracker) inCode(ln string) bool {
	trimmed := strings.TrimSpace(ln)
	if f.n > 0 {
		if run := fenceRun(trimmed, f.ch); run >= f.n && strings.TrimSpace(trimmed[run:]) == "" {
			f.n = 0
		}
		return true
	}
	for _, ch := range []byte{'`', '~'} {
		if run := fenceRun(trimmed, ch); run >= 3 {
			f.ch, f.n = ch, run
			return true
		}
	}
	return false
}

// fenceRun returns the length of the run of ch at the start of s.
func fenceRun(s string, ch byte) int {
	n := 0
	for n < len(s) && s[n] == ch {
		n++
	}
	return n
}

// generatedPath maps a note source file (relative to the docs directory) to the
// page docgen writes for it; any other path is returned unchanged.
func generatedPath(p string, byID map[string]*api.Rule) string {
	dir, file := path.Split(p)
	name := strings.TrimSuffix(file, ".md")
	if path.Ext(file) != ".md" {
		return p
	}
	switch dir {
	case notesSrc + "/" + groupsDir + "/":
		return "rules/" + notesOut + "/" + name + ".md"
	case notesSrc + "/":
		if r, ok := byID[name]; ok {
			return ruleRelPath(r)
		}
	}
	return p
}

// docsRootMark prefixes a link target that rebaseLinks resolved against the docs directory.
const docsRootMark = "\x00docs/"

// relink turns rebased targets into paths relative to an output page dir (relative to
// the docs directory).
func relink(body, pageDir string) string {
	depth := strings.Count(path.Clean(pageDir), "/") + 1
	if path.Clean(pageDir) == "." {
		depth = 0
	}
	return strings.ReplaceAll(body, docsRootMark, strings.Repeat("../", depth))
}

func isRelativeTarget(t string) bool {
	if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "/") {
		return false
	}
	if i := strings.Index(t, ":"); i >= 0 && !strings.ContainsAny(t[:i], "/#") {
		return false // a scheme: https:, mailto:
	}
	return true
}

func mapOutsideCodeSpans(s string, f func(string) string) string {
	var b strings.Builder
	start := 0
	for i := 0; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		run := backtickRun(s, i)
		end := closingBacktickRun(s, i+run, run)
		if end < 0 {
			i += run
			continue
		}
		b.WriteString(f(s[start:i]))
		b.WriteString(s[i:end])
		i, start = end, end
	}
	b.WriteString(f(s[start:]))
	return b.String()
}

// demoteHeadings shifts ATX headings outside code so the shallowest becomes level top.
func demoteHeadings(body string, top int) string {
	lines := strings.Split(body, "\n")
	shallowest := 0
	forEachHeading(lines, func(_, level int) {
		if shallowest == 0 || level < shallowest {
			shallowest = level
		}
	})
	if shallowest == 0 || shallowest >= top {
		return body
	}
	shift := top - shallowest
	forEachHeading(lines, func(i, level int) {
		// Markdown has six heading levels; deeper ones stay at six.
		lines[i] = strings.Repeat("#", min(level+shift, 6)) + lines[i][level:]
	})
	return strings.Join(lines, "\n")
}

var atxHeading = regexp.MustCompile(`^(#{1,6})\s`)

func forEachHeading(lines []string, f func(i, level int)) {
	var fence fenceTracker
	for i, ln := range lines {
		if fence.inCode(ln) {
			continue
		}
		if m := atxHeading.FindStringSubmatch(ln); m != nil {
			f(i, len(m[1]))
		}
	}
}

// ruleRelPath is a rule page's path relative to the docs directory.
func ruleRelPath(r *api.Rule) string {
	return "rules/" + api.DocsSlug(r.Category) + "/" + api.DocsSlug(r.ID) + ".md"
}

// writeNotes writes the rule's own note and the groups that list it.
func (v ruleView) writeNotes(b *strings.Builder) {
	pageDir := path.Dir(ruleRelPath(v.rule))
	if note, ok := v.notes.rules[v.rule.ID]; ok {
		b.WriteString("## Notes\n\n")
		b.WriteString(relink(demoteHeadings(note.body, 3), pageDir))
		b.WriteString("\n\n")
	}
	for _, g := range v.notes.byRule[v.rule.ID] {
		fmt.Fprintf(b, "## %s\n\n", g.Title)
		fmt.Fprintf(b, "Shared notes for the [%s](../%s/%s.md) rules.\n\n", g.Title, notesOut, g.Slug)
		b.WriteString(relink(demoteHeadings(g.body, 3), pageDir))
		b.WriteString("\n\n")
	}
}

// renderGroup returns a group's page under rules/notes/.
func renderGroup(g *groupNote, byID map[string]*api.Rule) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", g.Title)
	b.WriteString(relink(demoteHeadings(g.body, 2), "rules/"+notesOut))
	b.WriteString("\n\n## Rules\n\n")
	for _, id := range g.Rules {
		r := byID[id]
		fmt.Fprintf(&b, "- [`%s`](../%s/%s.md)\n", id, api.DocsSlug(r.Category), api.DocsSlug(id))
	}
	return b.String()
}

// renderNotesIndex lists the groups by section.
func renderNotesIndex(n notes) string {
	var b strings.Builder
	b.WriteString("# Rule notes\n\n")
	b.WriteString("Shared notes for groups of rules, such as the checks ported from one Lint library. ")
	b.WriteString("Each group's notes also appear on its rules' pages. ")
	b.WriteString("The sources are in `docs/rule-notes/_groups/`.\n\n")
	section := ""
	for _, g := range n.groups {
		if g.Section != section {
			if section != "" {
				b.WriteString("\n")
			}
			section = g.Section
			fmt.Fprintf(&b, "## %s\n\n| Group | Rules |\n|---|---|\n", section)
		}
		fmt.Fprintf(&b, "| [%s](%s.md) | %d |\n", cell(g.Title), g.Slug, len(g.Rules))
	}
	if len(n.groups) == 0 {
		b.WriteString("No group notes yet.\n")
	}
	return b.String()
}
