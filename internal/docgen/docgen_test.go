package docgen

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/kaeawc/krit/config"
	_ "github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/rules/api"
)

const repoRoot = "../.."

func realSources(t *testing.T) Sources {
	t.Helper()
	migration, err := os.ReadFile(filepath.Join(repoRoot, "docs", "detekt-migration.md"))
	if err != nil {
		t.Fatal(err)
	}
	return Sources{
		Fixtures:       os.DirFS(filepath.Join(repoRoot, "tests", "fixtures")),
		DetektDefaults: config.DetektDefaults(),
		Migration:      string(migration),
		Notes:          os.DirFS(filepath.Join(repoRoot, "docs", "rule-notes")),
	}
}

func generate(t *testing.T) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "rules")
	if err := Generate(api.Registry, realSources(t), out); err != nil {
		t.Fatal(err)
	}
	return out
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestGeneratePagesMatchDocsURLs(t *testing.T) {
	out := generate(t)
	for _, r := range api.Registry {
		// RuleDocsPath is "rules/<cat>/<slug>/"; the page is <cat>/<slug>.md.
		rel := strings.TrimSuffix(strings.TrimPrefix(api.RuleDocsPath(r.Category, r.ID), "rules/"), "/") + ".md"
		if _, err := os.Stat(filepath.Join(out, rel)); err != nil {
			t.Fatalf("no page for %s at %s: %v", r.ID, rel, err)
		}
	}
}

func TestGenerateMagicNumberPage(t *testing.T) {
	page := read(t, filepath.Join(generate(t), "style", "magic-number.md"))
	for _, want := range []string{
		"# MagicNumber",
		"| Active by default | yes |",
		"style:\n  MagicNumber:\n    active: true",
		"`ignoreNumbers`",
		"Mirrors detekt 1.23.8 [`MagicNumber`](https://detekt.dev/docs/rules/style/#magicnumber)",
		"**Non-compliant (reported)**",
		"**Compliant (not reported)**",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("MagicNumber page lacks %q", want)
		}
	}
}

func TestGenerateRenamedRuleAndFixable(t *testing.T) {
	out := generate(t)
	page := read(t, filepath.Join(out, "style", "braces-on-if-statements.md"))
	if !strings.Contains(page, "Replaces detekt `MandatoryBracesIfStatements`") {
		t.Errorf("rename note missing:\n%s", page)
	}
	page = read(t, filepath.Join(out, "style", "unused-import.md"))
	if !strings.Contains(page, "| Auto-fixable | yes (") {
		t.Errorf("fixable rule not marked:\n%s", page)
	}
}

func TestGenerateParityNoteAndAndroidLint(t *testing.T) {
	out := generate(t)
	page := read(t, filepath.Join(out, "style", "serial-version-uid-in-serializable-class.md"))
	if !strings.Contains(page, "Parity note:") || !strings.Contains(page, "does not report enum classes") {
		t.Errorf("parity note missing:\n%s", page)
	}
	page = read(t, filepath.Join(out, "android-lint", "accepts-user-certificates.md"))
	if !strings.Contains(page, "Android Lint") {
		t.Errorf("android lint note missing:\n%s", page)
	}
}

func TestGenerateWithoutFixturesOmitsExamples(t *testing.T) {
	src := realSources(t)
	src.Fixtures = nil
	out := t.TempDir()
	if err := Generate(api.Registry, src, out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(t, filepath.Join(out, "style", "magic-number.md")), "## Examples") {
		t.Error("examples written without fixtures")
	}
}

func TestGeneratedLinksResolve(t *testing.T) {
	out := generate(t)
	link := regexp.MustCompile(`\]\(([^)#:]+\.md)\)`)
	err := filepath.WalkDir(out, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		for _, m := range link.FindAllStringSubmatch(read(t, p), -1) {
			target := filepath.Join(filepath.Dir(p), m[1])
			// out stands in for docs/rules; a link out of it (a rule note's link to a
			// hand-written page) resolves against the checked-in docs directory.
			if rel, relErr := filepath.Rel(filepath.Dir(out), target); relErr == nil && !strings.HasPrefix(rel, "rules"+string(filepath.Separator)) {
				target = filepath.Join(repoRoot, "docs", rel)
			}
			if _, statErr := os.Stat(target); statErr != nil {
				t.Errorf("%s: broken link %s", p, m[1])
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

var (
	inlineLinkDest = regexp.MustCompile(`\]\(\s*(?:<([^>]+)>|([^)\s]+))`)
	refLinkDest    = regexp.MustCompile(`(?m)^ {0,3}\[[^\]]+\]:\s*(?:<([^>]+)>|(\S+))`)
	codeFence      = regexp.MustCompile("(?ms)^\\s*```.*?^\\s*```")
)

// linksLeavingDir returns relative link destinations in body that resolve outside dir.
func linksLeavingDir(dir, file, body string) []string {
	body = codeFence.ReplaceAllString(body, "")
	var out []string
	for _, re := range []*regexp.Regexp{inlineLinkDest, refLinkDest} {
		for _, m := range re.FindAllStringSubmatch(body, -1) {
			target := m[1] + m[2]
			if i := strings.IndexByte(target, '#'); i >= 0 {
				target = target[:i]
			}
			if target == "" || strings.Contains(target, ":") || strings.HasPrefix(target, "/") {
				continue
			}
			resolved := filepath.Join(filepath.Dir(file), filepath.FromSlash(target))
			if rel, err := filepath.Rel(dir, resolved); err != nil || strings.HasPrefix(rel, "..") {
				out = append(out, target)
			}
		}
	}
	return out
}

func TestLinksLeavingDir(t *testing.T) {
	dir := filepath.FromSlash("/repo/docs")
	file := filepath.Join(dir, "page.md")
	body := strings.Join([]string{
		"[a](../pkg/a.go) [b](<../pkg/b.go>) [c](sub/c.md#x) [d](#anchor) [e](https://x.dev/../y)",
		"[f][ref] [g][angle]",
		"[ref]: ../pkg/f.go",
		"[angle]: <../pkg/g.go>",
		"[ok]: other.md",
		"```",
		"[h](../in-code-block.md)",
		"```",
	}, "\n")
	got := strings.Join(linksLeavingDir(dir, file, body), ",")
	if want := "../pkg/a.go,../pkg/b.go,../pkg/f.go,../pkg/g.go"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// mkdocs --strict fails on relative links that leave docs/, so those must be absolute URLs.
func TestHandwrittenDocLinksStayInsideDocs(t *testing.T) {
	docs, err := filepath.Abs(filepath.Join(repoRoot, "docs"))
	if err != nil {
		t.Fatal(err)
	}
	err = filepath.WalkDir(docs, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p == filepath.Join(docs, "rules") {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(p) != ".md" {
			return nil
		}
		for _, target := range linksLeavingDir(docs, p, read(t, p)) {
			t.Errorf("%s: link %s leaves docs/; use a GitHub URL", strings.TrimPrefix(p, docs+string(filepath.Separator)), target)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMkdocsNavCoversEveryCategory(t *testing.T) {
	nav := read(t, filepath.Join(repoRoot, "mkdocs.yml"))
	for _, r := range api.Registry {
		want := "rules/" + api.DocsSlug(r.Category) + "/index.md"
		if !strings.Contains(nav, want) {
			t.Errorf("mkdocs.yml nav lacks %s (category %s)", want, r.Category)
		}
	}
	if !strings.Contains(nav, "rules/categories.md") {
		t.Error("mkdocs.yml nav lacks rules/categories.md")
	}
}

func TestCheckSlugsRejectsCollisions(t *testing.T) {
	rs := []*api.Rule{{ID: "FooBar", Category: "x"}, {ID: "FOOBar", Category: "x"}}
	if err := checkSlugs(rs); err == nil {
		t.Error("expected collision error")
	}
	if err := checkSlugs([]*api.Rule{{ID: "Index", Category: "x"}}); err == nil {
		t.Error("expected index collision error")
	}
}

func TestBulletsJoinsContinuations(t *testing.T) {
	got := bullets([]string{"- `A` does x", "  and y", "", "- `B` z"})
	if len(got) != 2 || got[0] != "`A` does x and y" {
		t.Errorf("got %q", got)
	}
}

// A rule's KnownLimitations, the caveats MCP explain reports, are on its page:
// OnClick's module scoping (#1908).
func TestGenerateKnownLimitations(t *testing.T) {
	page := read(t, filepath.Join(generate(t), "android-lint", "on-click.md"))
	for _, want := range []string{"## Known limitations", "inflates a library module's layout"} {
		if !strings.Contains(page, want) {
			t.Errorf("OnClick page lacks %q:\n%s", want, page)
		}
	}
}

// Markdown passes a bare `<` through as HTML, so `List<WorkRequest>` in a
// limitation would render as a hidden tag; inside backticks it is shown as
// written (#1914 review).
func TestKnownLimitationsEscapeHTMLOutsideCodeSpans(t *testing.T) {
	v := ruleView{meta: api.RuleDescriptor{KnownLimitations: []string{
		"Returns List<T> & ignores <meta-data>, but `List<T> & x` is code.",
	}}}
	var b strings.Builder
	v.writeLimitations(&b)
	want := "- Returns List&lt;T&gt; &amp; ignores &lt;meta-data&gt;, but `List<T> & x` is code.\n"
	if !strings.Contains(b.String(), want) {
		t.Fatalf("limitations section:\n%s\nwant line:\n%s", b.String(), want)
	}
}

// Code spans are found the way CommonMark finds them, and everything outside
// them is escaped (#1927).
func TestEscapeOutsideCodeSpansPairsBacktickRuns(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"bare angle brackets", "Provider<T> & <meta-data>", "Provider&lt;T&gt; &amp; &lt;meta-data&gt;"},
		{"single-backtick span", "use `List<T>` here", "use `List<T>` here"},
		{"double-backtick span", "use ``List<T>`` here", "use ``List<T>`` here"},
		{"double-backtick span holding a backtick", "``a ` <b>`` and <c>", "``a ` <b>`` and &lt;c&gt;"},
		{"unmatched backtick is literal", "` then List<T>", "` then List&lt;T&gt;"},
		{"runs of different lengths do not pair", "``x` <y>", "``x` &lt;y&gt;"},
		{"escaped backtick opens nothing", "\\` then List<T> `code<a>`", "\\` then List&lt;T&gt; `code<a>`"},
		{"backslash-escaped angle bracket stays", "\\<b>", "\\<b&gt;"},
	} {
		if got := escapeOutsideCodeSpans(tc.in); got != tc.want {
			t.Errorf("%s: escapeOutsideCodeSpans(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

// Rule descriptions are escaped too: ProviderInsteadOfLazy's names
// Provider<T>, which mkdocs dropped as an HTML tag (#1927).
func TestGenerateEscapesRuleDescription(t *testing.T) {
	page := read(t, filepath.Join(generate(t), "di-hygiene", "provider-instead-of-lazy.md"))
	if want := "Detects Provider&lt;T&gt; constructor params"; !strings.Contains(page, want) {
		t.Errorf("provider-instead-of-lazy page lacks %q:\n%s", want, page)
	}
	// The category index lists the same description.
	if index := read(t, filepath.Join(generate(t), "di-hygiene", "index.md")); !strings.Contains(index, "Detects Provider&lt;T&gt; constructor params") {
		t.Errorf("di-hygiene index lists the description unescaped")
	}
}

// Option descriptions are escaped inside the configuration table.
func TestWriteConfigEscapesOptionDescriptions(t *testing.T) {
	v := ruleView{
		rule: &api.Rule{ID: "R", Category: "style"},
		meta: api.RuleDescriptor{Options: []api.ConfigOption{{Name: "types", Description: "Types such as List<T> | `Map<K, V>`"}}},
	}
	var b strings.Builder
	v.writeConfig(&b)
	if want := "Types such as List&lt;T&gt; \\| `Map<K, V>`"; !strings.Contains(b.String(), want) {
		t.Fatalf("configuration table:\n%s\nwant a cell with %q", b.String(), want)
	}
}
