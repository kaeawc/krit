package docgen

import (
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/kaeawc/krit/internal/rules/api"
)

func notesRules() []*api.Rule {
	return []*api.Rule{
		{ID: "FooCheck", Category: "style", Description: "Foo."},
		{ID: "BarCheck", Category: "android-lint", Description: "Bar."},
	}
}

func generateNotes(t *testing.T, notesFS fstest.MapFS) (string, error) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "rules")
	return out, Generate(notesRules(), Sources{Notes: notesFS}, out)
}

const fooBarGroup = "---\ntitle: \"Foo ports\"\nsection: \"Test ports\"\nrules:\n  - FooCheck\n  - BarCheck\n---\n\n"

func TestRuleNoteForUnknownRuleFailsGeneration(t *testing.T) {
	_, err := generateNotes(t, fstest.MapFS{"NoSuchRule.md": {Data: []byte("text\n")}})
	if err == nil || !strings.Contains(err.Error(), "no registered rule NoSuchRule") {
		t.Fatalf("err = %v, want unknown-rule error", err)
	}
}

func TestGroupNoteValidation(t *testing.T) {
	for name, text := range map[string]string{
		"unknown rule":    "---\ntitle: \"G\"\nsection: \"S\"\nrules:\n  - NoSuchRule\n---\n\nx\n",
		"no front matter": "# G\n\nx\n",
		"no rules":        "---\ntitle: \"G\"\nsection: \"S\"\nrules: []\n---\n\nx\n",
		"no title":        "---\nsection: \"S\"\nrules:\n  - FooCheck\n---\n\nx\n",
		"unknown key":     "---\ntitle: \"G\"\nsection: \"S\"\nmembers: [FooCheck]\nrules:\n  - FooCheck\n---\n\nx\n",
		"duplicate rule":  "---\ntitle: \"G\"\nsection: \"S\"\nrules:\n  - FooCheck\n  - FooCheck\n---\n\nx\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := generateNotes(t, fstest.MapFS{"_groups/g.md": {Data: []byte(text)}}); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestStrayNoteFilesFailGeneration(t *testing.T) {
	for name, fsys := range map[string]fstest.MapFS{
		"subdirectory": {"other/FooCheck.md": {Data: []byte("x\n")}},
		"not markdown": {"FooCheck.txt": {Data: []byte("x\n")}},
		"empty note":   {"FooCheck.md": {Data: []byte("\n")}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := generateNotes(t, fsys); err == nil {
				t.Fatal("expected an error")
			}
		})
	}
}

func TestNotesRenderOnRuleAndGroupPages(t *testing.T) {
	out, err := generateNotes(t, fstest.MapFS{
		"README.md": {Data: []byte("# Authoring guide\n")},
		"FooCheck.md": {Data: []byte("# Semantics\n\nFoo reports [x](../rules.md#a), not `[y](z.md)`; " +
			"see [Bar](BarCheck.md) and [the group](_groups/foo.md) or [web](https://x.dev/a.md).\n")},
		"BarCheck.md":    {Data: []byte("Bar note.\n")},
		"_groups/foo.md": {Data: []byte(fooBarGroup + "## Shared\n\nShared text, see [Foo](../FooCheck.md) and [ports](../../androidx-lint-ports.md).\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	foo := read(t, filepath.Join(out, "style", "foo-check.md"))
	for _, want := range []string{
		"## Notes\n\n### Semantics\n",
		"[x](../../rules.md#a)",
		"`[y](z.md)`",
		"[Bar](../../rules/android-lint/bar-check.md)",
		"[the group](../../rules/notes/foo.md)",
		"[web](https://x.dev/a.md)",
		"## Foo ports\n\nShared notes for the [Foo ports](../notes/foo.md) rules.",
		"### Shared\n\nShared text, see [Foo](../../rules/style/foo-check.md) and [ports](../../androidx-lint-ports.md).",
	} {
		if !strings.Contains(foo, want) {
			t.Errorf("FooCheck page lacks %q:\n%s", want, foo)
		}
	}
	group := read(t, filepath.Join(out, "notes", "foo.md"))
	for _, want := range []string{
		"# Foo ports\n\n## Shared\n",
		"[ports](../../androidx-lint-ports.md)",
		"- [`FooCheck`](../style/foo-check.md)\n- [`BarCheck`](../android-lint/bar-check.md)\n",
	} {
		if !strings.Contains(group, want) {
			t.Errorf("group page lacks %q:\n%s", want, group)
		}
	}
	index := read(t, filepath.Join(out, "notes", "index.md"))
	if !strings.Contains(index, "## Test ports\n\n| Group | Rules |\n|---|---|\n| [Foo ports](foo.md) | 2 |\n") {
		t.Errorf("index:\n%s", index)
	}
}

func TestDemoteHeadingsSkipsCodeFences(t *testing.T) {
	got := demoteHeadings("# A\n\n```kotlin\n# not a heading\n```\n\n## B", 3)
	if want := "### A\n\n```kotlin\n# not a heading\n```\n\n#### B"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// The checked-in notes must name registered rules; this is the gate the docs build relies on.
func TestCheckedInRuleNotesLoad(t *testing.T) {
	n, err := loadNotes(api.Registry, realSources(t).Notes)
	if err != nil {
		t.Fatal(err)
	}
	if len(n.groups) == 0 || len(n.rules) == 0 {
		t.Fatalf("expected checked-in rule notes and groups, got %d notes and %d groups", len(n.rules), len(n.groups))
	}
}

func TestGenerateIncludesCheckedInNotes(t *testing.T) {
	out := generate(t)
	page := read(t, filepath.Join(out, "android-lint", "ensure-initializer-metadata.md"))
	if !strings.Contains(page, "## AndroidX Startup\n") || !strings.Contains(page, "`androidx.startup:startup-runtime` 1.2.0") {
		t.Errorf("EnsureInitializerMetadata page lacks its group notes:\n%s", page)
	}
	if !strings.Contains(read(t, filepath.Join(out, "notes", "index.md")), "[AndroidX Startup](androidx-startup.md)") {
		t.Error("notes index lacks the AndroidX Startup group")
	}
}

func TestRebaseLinksReferenceDefinitionsAndLongFences(t *testing.T) {
	body := strings.Join([]string{
		"[guide][g] and [inline](../rules.md)",
		"[g]: ../rules.md#x",
		"[web]: https://x.dev/a.md",
		"````markdown",
		"```",
		"[kept](../rules.md)",
		"```",
		"````",
		"[after](../rules.md)",
		"[angle](<../rules.md#y>) and [titled](<../rules.md> \"T\")",
		"[^n]: Explanation here, see [rules](../rules.md).",
	}, "\n")
	got := relink(rebaseLinks(body, notesSrc, func(p string) string { return p }), "rules/style")
	want := strings.Join([]string{
		"[guide][g] and [inline](../../rules.md)",
		"[g]: ../../rules.md#x",
		"[web]: https://x.dev/a.md",
		"````markdown",
		"```",
		"[kept](../rules.md)",
		"```",
		"````",
		"[after](../../rules.md)",
		"[angle](<../../rules.md#y>) and [titled](<../../rules.md> \"T\")",
		"[^n]: Explanation here, see [rules](../../rules.md).",
	}, "\n")
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestDemoteHeadingsCapsAtSixAndHonorsLongFences(t *testing.T) {
	got := demoteHeadings("# A\n\n##### Deep\n\n````\n```\n# code\n```\n````\n## B", 3)
	if want := "### A\n\n###### Deep\n\n````\n```\n# code\n```\n````\n#### B"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestGroupNoteRejectsSlugAndAcceptsCRLF(t *testing.T) {
	slug := "---\ntitle: \"G\"\nsection: \"S\"\nslug: ../style/foo-check\nrules:\n  - FooCheck\n---\n\nx\n"
	if _, err := generateNotes(t, fstest.MapFS{"_groups/g.md": {Data: []byte(slug)}}); err == nil {
		t.Error("a slug key in front matter must be rejected; the file name is the slug")
	}
	crlf := strings.ReplaceAll(fooBarGroup+"Shared.\n", "\n", "\r\n")
	out, err := generateNotes(t, fstest.MapFS{"_groups/foo.md": {Data: []byte(crlf)}})
	if err != nil {
		t.Fatalf("CRLF group note: %v", err)
	}
	if page := read(t, filepath.Join(out, "notes", "foo.md")); !strings.Contains(page, "# Foo ports\n\nShared.\n") {
		t.Errorf("CRLF group page:\n%q", page)
	}
}
