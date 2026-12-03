package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestParseFragment(t *testing.T) {
	cases := []struct {
		name, file, text string
		want             map[string][]string
		problems         []string
	}{
		{
			name: "valid", file: "1807-fragments.md",
			text: "### Fixed\n\n- `Foo` no longer reports bar (#1).\n  It reads the receiver.\n\n### Added\n- New flag (#2).\n",
			want: map[string][]string{
				"Fixed": {"- `Foo` no longer reports bar (#1).", "  It reads the receiver."},
				"Added": {"- New flag (#2)."},
			},
		},
		{
			name: "unknown heading", file: "1-x.md", text: "### Fixes\n- a\n",
			problems: []string{`changelog.d/1-x.md:1: unknown heading "### Fixes"; use one of ### Added, ### Changed, ### Deprecated, ### Removed, ### Fixed, ### Security`},
		},
		{
			name: "empty heading", file: "1-x.md", text: "### Added\n\n### Fixed\n- a\n",
			problems: []string{"changelog.d/1-x.md:1: ### Added has no `- ` bullet under it"},
		},
		{
			name: "bullet before heading", file: "1-x.md", text: "- a\n### Fixed\n- b\n",
			problems: []string{"changelog.d/1-x.md:1: a bullet needs a `### <Category>` heading above it"},
		},
		{
			name: "release heading", file: "1-x.md", text: "## [Unreleased]\n### Fixed\n- b\n",
			problems: []string{"changelog.d/1-x.md:1: only `### <Category>` headings belong in a fragment; the release heading comes from CHANGELOG.md"},
		},
		{
			name: "prose", file: "1-x.md", text: "### Fixed\nFixed a thing.\n",
			problems: []string{
				"changelog.d/1-x.md:1: ### Fixed has no `- ` bullet under it",
				"changelog.d/1-x.md:2: write each entry as a `- ` bullet; indent its continuation lines",
			},
		},
		{
			name: "indented line without bullet", file: "1-x.md", text: "### Fixed\n  stray\n- a\n",
			problems: []string{"changelog.d/1-x.md:2: an indented line must continue a `- ` bullet"},
		},
		{
			name: "empty file", file: "1-x.md", text: "\n",
			problems: []string{"changelog.d/1-x.md:1: no entries; add a `### <Category>` heading (Added, Changed, Deprecated, Removed, Fixed, Security) and at least one `- ` bullet"},
		},
		{
			name: "bad name", file: "-x.md", text: "### Fixed\n- a\n",
			problems: []string{"changelog.d/-x.md:1: name it <issue>-<slug>.md, such as 1807-changelog-fragments.md"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f, ps := parseFragment(c.file, c.text)
			var problems []string
			for _, p := range ps {
				problems = append(problems, p.String())
			}
			if !reflect.DeepEqual(problems, c.problems) {
				t.Fatalf("problems\n got %q\nwant %q", problems, c.problems)
			}
			if c.want != nil && !reflect.DeepEqual(f.entries, c.want) {
				t.Errorf("entries\n got %q\nwant %q", f.entries, c.want)
			}
		})
	}
}

func TestFragmentLess(t *testing.T) {
	names := []string{"readme-typo.md", "1000-b.md", "999-z.md", "1000-a.md", "abc.md"}
	sort.Slice(names, func(i, j int) bool { return fragmentLess(names[i], names[j]) })
	want := []string{"999-z.md", "1000-a.md", "1000-b.md", "abc.md", "readme-typo.md"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("got %q, want %q", names, want)
	}
}

const sampleChangelog = `# Changelog

## [Unreleased]

### Added
- Old added (#1).

### Fixed
- Old fixed (#2).
  Continued.

## [0.5.0] - 2026-11-24

### Added
- Released (#0).
`

func frag(t *testing.T, name, text string) fragment {
	t.Helper()
	f, problems := parseFragment(name, text)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	return f
}

func TestAssemble(t *testing.T) {
	frags := []fragment{
		frag(t, "10-a.md", "### Fixed\n- A fixed (#10).\n### Changed\n- A changed (#10).\n"),
		frag(t, "11-b.md", "### Fixed\n- B fixed (#11).\n  More.\n### Security\n- B security (#11).\n"),
	}
	cases := []struct {
		name, in, version, want string
	}{
		{
			name: "unreleased",
			in:   sampleChangelog,
			want: `# Changelog

## [Unreleased]

### Added
- Old added (#1).

### Changed
- A changed (#10).

### Fixed
- A fixed (#10).
- B fixed (#11).
  More.
- Old fixed (#2).
  Continued.

### Security
- B security (#11).

## [0.5.0] - 2026-11-24

### Added
- Released (#0).
`,
		},
		{
			name:    "release renames unreleased",
			in:      sampleChangelog,
			version: "0.6.0",
			want: `# Changelog

## [Unreleased]

## [0.6.0] - 2026-12-01

### Added
- Old added (#1).

### Changed
- A changed (#10).

### Fixed
- A fixed (#10).
- B fixed (#11).
  More.
- Old fixed (#2).
  Continued.

### Security
- B security (#11).

## [0.5.0] - 2026-11-24

### Added
- Released (#0).
`,
		},
		{
			name: "empty unreleased at end of file",
			in:   "# Changelog\n\n## [Unreleased]\n",
			want: "# Changelog\n\n## [Unreleased]\n\n### Changed\n- A changed (#10).\n\n### Fixed\n- A fixed (#10).\n- B fixed (#11).\n  More.\n\n### Security\n- B security (#11).\n",
		},
		{
			name: "empty heading followed by another",
			in:   "## [Unreleased]\n\n### Fixed\n\n### Security\n- Old (#1).\n\n## [0.1.0]\n",
			want: "## [Unreleased]\n\n### Changed\n- A changed (#10).\n\n### Fixed\n- A fixed (#10).\n- B fixed (#11).\n  More.\n\n### Security\n- B security (#11).\n- Old (#1).\n\n## [0.1.0]\n",
		},
		{
			name: "duplicate headings use the first",
			in:   "## [Unreleased]\n\n### Fixed\n- one\n\n### Fixed\n- two\n\n### Changed\n- c\n",
			want: "## [Unreleased]\n\n### Fixed\n- A fixed (#10).\n- B fixed (#11).\n  More.\n- one\n\n### Fixed\n- two\n\n### Changed\n- A changed (#10).\n- c\n\n### Security\n- B security (#11).\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := assemble(c.in, frags, c.version, "2026-12-01", false)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Fatalf("got\n%s\nwant\n%s", got, c.want)
			}
			// Assembled fragments are deleted, so the next run sees none and changes nothing.
			again, err := assemble(got, nil, c.version, "2026-12-02", false)
			if err != nil || again != got {
				t.Errorf("second run changed the changelog (err %v):\n%s", err, again)
			}
		})
	}
}

func TestAssembleWithoutUnreleased(t *testing.T) {
	if _, err := assemble("# Changelog\n\n## [0.5.0]\n", nil, "", "", false); err == nil {
		t.Fatal("want an error for a changelog without ## [Unreleased]")
	}
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRunAssembleDeletesFragmentsAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"CHANGELOG.md":           "# Changelog\n\n## [Unreleased]\n\n### Fixed\n- Old (#1).\n",
		"changelog.d/README.md":  "# not a fragment\n",
		"changelog.d/2-later.md": "### Fixed\n- Second (#2).\n",
		"changelog.d/1-first.md": "### Fixed\n- First (#1).\n",
	})
	if err := run([]string{"assemble"}, root); err != nil {
		t.Fatal(err)
	}
	want := "# Changelog\n\n## [Unreleased]\n\n### Fixed\n- First (#1).\n- Second (#2).\n- Old (#1).\n"
	if got := readFile(t, filepath.Join(root, "CHANGELOG.md")); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	ents, _ := os.ReadDir(filepath.Join(root, "changelog.d"))
	if len(ents) != 1 || ents[0].Name() != readmeName {
		t.Fatalf("changelog.d after assembly: %v, want only README.md", ents)
	}
	if err := run([]string{"assemble"}, root); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(root, "CHANGELOG.md")); got != want {
		t.Errorf("second run changed CHANGELOG.md:\n%s", got)
	}
}

func TestRunAssembleWithoutFragmentDir(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"CHANGELOG.md": "## [Unreleased]\n"})
	if err := run([]string{"assemble"}, root); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(root, "CHANGELOG.md")); got != "## [Unreleased]\n" {
		t.Errorf("CHANGELOG.md changed: %q", got)
	}
}

func TestRunAssembleInvalidFragmentChangesNothing(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"CHANGELOG.md":         "## [Unreleased]\n",
		"changelog.d/1-ok.md":  "### Fixed\n- ok\n",
		"changelog.d/2-bad.md": "### Fixes\n- bad\n",
		"changelog.d/notes":    "x",
	})
	err := run([]string{"assemble"}, root)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, want := range []string{"changelog.d/2-bad.md:1: unknown heading", "changelog.d/notes: a fragment is a .md file", "See changelog.d/README.md"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if got := readFile(t, filepath.Join(root, "CHANGELOG.md")); got != "## [Unreleased]\n" {
		t.Errorf("CHANGELOG.md changed: %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "changelog.d", "1-ok.md")); err != nil {
		t.Errorf("valid fragment deleted: %v", err)
	}
}

func TestRepoFragmentsAreValid(t *testing.T) {
	if _, err := loadFragments(filepath.Join("..", "..", "..", "changelog.d")); err != nil {
		t.Fatal(err)
	}
}

func TestAddedLines(t *testing.T) {
	diff := "diff --git a/CHANGELOG.md b/CHANGELOG.md\n@@ -5,0 +6,3 @@ x\n+a\n+b\n+c\n@@ -20 +23 @@\n-x\n+y\n@@ -30,2 +32,0 @@\n-z\n"
	if got, want := addedLines(diff), []int{6, 7, 8, 23}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestDirectEdits(t *testing.T) {
	changelog := "# Changelog\n\n## [Unreleased]\n\n### Fixed\n- direct (#3).\n- assembled (#4).\n\n## [0.5.0]\n- released\n"
	got := directEdits(changelog, []int{3, 4, 5, 6, 7, 8, 9, 10}, map[string]bool{"- assembled (#4).": true})
	want := []directEdit{{line: 6, text: "- direct (#3)."}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// fixtureRepo is a throwaway git repository for check.
type fixtureRepo struct {
	t   *testing.T
	dir string
}

func newFixtureRepo(t *testing.T) *fixtureRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	r := &fixtureRepo{t: t, dir: t.TempDir()}
	r.git("", "init", "-q", "-b", "main")
	return r
}

// git runs git with the author and committer date set to date ("" keeps git's).
func (r *fixtureRepo) git(date string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@localhost",
		"-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if date != "" {
		cmd.Env = append(cmd.Env, "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *fixtureRepo) commit(date, msg string, files map[string]string, remove ...string) {
	r.t.Helper()
	writeFiles(r.t, r.dir, files)
	for _, f := range remove {
		r.git("", "rm", "-q", f)
	}
	r.git("", "add", "-A")
	r.git(date, "commit", "-q", "-m", msg)
}

const (
	beforeCutover = "2026-11-27T10:00:00Z"
	cutover       = "2026-11-28T10:00:00Z"
	afterCutover  = "2026-11-28T12:00:00Z"
)

var baseChangelog = "# Changelog\n\n## [Unreleased]\n\n### Fixed\n- Old (#1).\n\n## [0.5.0] - 2026-11-24\n\n### Added\n- Released.\n"

func withEntry(entry string) string {
	return strings.Replace(baseChangelog, "### Fixed\n", "### Fixed\n"+entry+"\n", 1)
}

// TestCheck is the fixture for the mechanical check: on a main that has changelog.d/, a branch that edits
// CHANGELOG.md's Unreleased section fails, and one that adds a fragment passes.
func TestCheck(t *testing.T) {
	cases := []struct {
		name    string
		branch  func(r *fixtureRepo)
		wantErr []string
		note    string
	}{
		{
			name: "direct edit fails",
			branch: func(r *fixtureRepo) {
				r.commit(afterCutover, "direct", map[string]string{"CHANGELOG.md": withEntry("- Direct (#3).\n  More.")})
			},
			wantErr: []string{
				"CHANGELOG.md:6: - Direct (#3).", "CHANGELOG.md:7:   More.",
				"Add a changelog.d/ fragment instead; see changelog.d/README.md",
			},
		},
		{
			name: "fragment passes",
			branch: func(r *fixtureRepo) {
				r.commit(afterCutover, "fragment", map[string]string{"changelog.d/3-x.md": "### Fixed\n- Fragment (#3).\n"})
			},
		},
		{
			name: "removing an entry passes",
			branch: func(r *fixtureRepo) {
				r.commit(afterCutover, "remove", map[string]string{"CHANGELOG.md": strings.Replace(baseChangelog, "- Old (#1).\n", "", 1)})
			},
		},
		{
			name: "rewording an entry fails",
			branch: func(r *fixtureRepo) {
				r.commit(afterCutover, "reword", map[string]string{"CHANGELOG.md": strings.Replace(baseChangelog, "Old (#1)", "Older (#1)", 1)})
			},
			wantErr: []string{"CHANGELOG.md:6: - Older (#1)."},
		},
		{
			name: "editing a released section passes",
			branch: func(r *fixtureRepo) {
				r.commit(afterCutover, "release fix", map[string]string{"CHANGELOG.md": baseChangelog + "- Released typo fix.\n"})
			},
		},
		{
			name: "lines a commit authored before the cut-over added stay",
			branch: func(r *fixtureRepo) {
				r.commit(beforeCutover, "old entry", map[string]string{"CHANGELOG.md": withEntry("- Old PR (#3).")})
				r.commit(afterCutover, "more work", map[string]string{"x.go": "package x\n"})
			},
			note: "1 line(s) under ## [Unreleased] come from commits authored before changelog.d/ landed",
		},
		{
			// A cherry-picked old commit keeps its author date, but exempts only the lines it added itself.
			name: "an unrelated commit from before the cut-over exempts nothing else",
			branch: func(r *fixtureRepo) {
				r.commit(beforeCutover, "old work", map[string]string{"x.go": "package x\n"})
				r.commit(afterCutover, "direct", map[string]string{"CHANGELOG.md": withEntry("- Direct (#3).")})
			},
			wantErr: []string{"adds 1 line(s)", "CHANGELOG.md:6: - Direct (#3)."},
		},
		{
			name: "a new line next to an old PR's line fails alone",
			branch: func(r *fixtureRepo) {
				r.commit(beforeCutover, "old entry", map[string]string{"CHANGELOG.md": withEntry("- Old PR (#3).")})
				r.commit(afterCutover, "new entry", map[string]string{"CHANGELOG.md": withEntry("- Old PR (#3).\n- New (#4).")})
			},
			wantErr: []string{"adds 1 line(s)", "CHANGELOG.md:7: - New (#4)."},
		},
		{
			name: "assembly passes",
			branch: func(r *fixtureRepo) {
				r.commit(afterCutover, "assemble", map[string]string{"CHANGELOG.md": withEntry("- Queued (#2).")},
					"changelog.d/2-queued.md")
			},
		},
		{
			name: "release assembly passes",
			branch: func(r *fixtureRepo) {
				released := strings.Replace(withEntry("- Queued (#2)."), "## [Unreleased]\n",
					"## [Unreleased]\n\n## [0.6.0] - 2026-12-01\n", 1)
				r.commit(afterCutover, "release", map[string]string{"CHANGELOG.md": released}, "changelog.d/2-queued.md")
			},
		},
		{
			name: "assembly with an extra direct line fails",
			branch: func(r *fixtureRepo) {
				r.commit(afterCutover, "assemble", map[string]string{"CHANGELOG.md": withEntry("- Queued (#2).\n- Sneaked (#9).")},
					"changelog.d/2-queued.md")
			},
			wantErr: []string{"CHANGELOG.md:7: - Sneaked (#9)."},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newFixtureRepo(t)
			r.commit(beforeCutover, "base", map[string]string{"CHANGELOG.md": baseChangelog})
			r.commit(cutover, "fragments (#1807)", map[string]string{
				"changelog.d/README.md":   "# Fragments\n",
				"changelog.d/2-queued.md": "### Fixed\n- Queued (#2).\n",
			})
			r.git("", "checkout", "-q", "-b", "work")
			c.branch(r)
			note, err := check(gitRepo{dir: r.dir}, "main", "HEAD")
			if len(c.wantErr) > 0 {
				if err == nil {
					t.Fatalf("want an error, got none (note %q)", note)
				}
				for _, want := range c.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error lacks %q:\n%s", want, err)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(note, c.note) || (c.note == "" && note != "") {
				t.Errorf("note %q, want %q", note, c.note)
			}
		})
	}
}

// TestCheckBeforeCutover: until changelog.d/ is on main, branches may still edit CHANGELOG.md.
func TestCheckBeforeCutover(t *testing.T) {
	r := newFixtureRepo(t)
	r.commit(beforeCutover, "base", map[string]string{"CHANGELOG.md": baseChangelog})
	r.git("", "checkout", "-q", "-b", "work")
	r.commit(afterCutover, "direct", map[string]string{"CHANGELOG.md": withEntry("- Direct (#3).")})
	note, err := check(gitRepo{dir: r.dir}, "main", "HEAD")
	if err != nil || !strings.Contains(note, "predates changelog.d/") {
		t.Errorf("note %q, err %v", note, err)
	}
}

// newCutoverRepo is TestCheck's base: main with a CHANGELOG.md, then the cut-over commit, and branch work checked out.
func newCutoverRepo(t *testing.T) *fixtureRepo {
	t.Helper()
	r := newFixtureRepo(t)
	r.commit(beforeCutover, "base", map[string]string{"CHANGELOG.md": baseChangelog})
	r.commit(cutover, "fragments (#1807)", map[string]string{"changelog.d/README.md": "# Fragments\n"})
	r.git("", "checkout", "-q", "-b", "work")
	return r
}

// TestCheckIgnoresDiffConfig: colored or external diffs hide the hunk headers, which made a direct edit pass.
func TestCheckIgnoresDiffConfig(t *testing.T) {
	r := newCutoverRepo(t)
	r.commit(afterCutover, "direct", map[string]string{"CHANGELOG.md": withEntry("- Direct (#3).")})
	t.Setenv("GIT_CONFIG_COUNT", "3")
	t.Setenv("GIT_CONFIG_KEY_0", "color.diff")
	t.Setenv("GIT_CONFIG_VALUE_0", "always")
	t.Setenv("GIT_CONFIG_KEY_1", "color.ui")
	t.Setenv("GIT_CONFIG_VALUE_1", "always")
	t.Setenv("GIT_CONFIG_KEY_2", "diff.external")
	t.Setenv("GIT_CONFIG_VALUE_2", "true")
	_, err := check(gitRepo{dir: r.dir}, "main", "HEAD")
	if err == nil || !strings.Contains(err.Error(), "CHANGELOG.md:6: - Direct (#3).") {
		t.Fatalf("want the direct edit reported, got %v", err)
	}
}

// TestCheckRebasedOldBranchKeepsItsLines: a PR opened before the cut-over and rebased onto it keeps its entry,
// because a rebase keeps author dates.
func TestCheckRebasedOldBranchKeepsItsLines(t *testing.T) {
	r := newFixtureRepo(t)
	r.commit(beforeCutover, "base", map[string]string{"CHANGELOG.md": baseChangelog})
	r.git("", "checkout", "-q", "-b", "work")
	r.commit(beforeCutover, "old entry", map[string]string{"CHANGELOG.md": withEntry("- Old PR (#3).")})
	r.git("", "checkout", "-q", "main")
	r.commit(cutover, "fragments (#1807)", map[string]string{"changelog.d/README.md": "# Fragments\n"})
	r.git("", "checkout", "-q", "work")
	r.git(afterCutover, "rebase", "-q", "main")
	note, err := check(gitRepo{dir: r.dir}, "main", "HEAD")
	if err != nil || !strings.Contains(note, "authored before changelog.d/ landed") {
		t.Errorf("note %q, err %v", note, err)
	}
}

// TestCheckCutoverIsWhenTheReadmeLandedOnMain: when changelog.d/README.md reaches main through a merge commit, the
// cut-over is the merge (main's first parent), not the side-branch commit that added it earlier.
func TestCheckCutoverIsWhenTheReadmeLandedOnMain(t *testing.T) {
	r := newFixtureRepo(t)
	r.commit(beforeCutover, "base", map[string]string{"CHANGELOG.md": baseChangelog})
	r.git("", "checkout", "-q", "-b", "side")
	r.commit("2026-11-28T00:00:00Z", "fragments (#1807)", map[string]string{"changelog.d/README.md": "# Fragments\n"})
	r.git("", "checkout", "-q", "main")
	r.commit("2026-11-28T01:00:00Z", "other", map[string]string{"y.go": "package y\n"})
	r.git(cutover, "merge", "-q", "--no-ff", "-m", "merge fragments", "side")
	r.git("", "checkout", "-q", "-b", "work")
	// Authored after the side commit, before the merge landed: an open PR from before fragments reached main.
	r.commit("2026-11-28T05:00:00Z", "entry", map[string]string{"CHANGELOG.md": withEntry("- Open PR (#3).")})
	note, err := check(gitRepo{dir: r.dir}, "main", "HEAD")
	if err != nil || !strings.Contains(note, "authored before changelog.d/ landed") {
		t.Errorf("note %q, err %v", note, err)
	}
}

func TestCheckShallowCloneSaysToUnshallow(t *testing.T) {
	r := newCutoverRepo(t)
	r.commit(afterCutover, "fragment", map[string]string{"changelog.d/3-x.md": "### Fixed\n- x\n"})
	clone := filepath.Join(t.TempDir(), "clone")
	r.git("", "clone", "-q", "--depth", "1", "--no-single-branch", "file://"+r.dir, clone)
	_, err := check(gitRepo{dir: clone}, "origin/main", "HEAD")
	if err == nil || !strings.Contains(err.Error(), "git fetch --unshallow") {
		t.Fatalf("want a git fetch --unshallow hint, got %v", err)
	}
}

func (g gitRepo) mustRun(t *testing.T, args ...string) string {
	t.Helper()
	out, err := g.run(args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A shallow clone is refused only when its history stops before what the check needs: a deep enough one is checked
// like any other, and the refusal says to unshallow and nothing else (#2060).
func TestCheckShallowCloneNeedsHistoryOnlyToTheCutover(t *testing.T) {
	build := func() *fixtureRepo {
		r := newFixtureRepo(t)
		r.commit(beforeCutover, "ancient", map[string]string{"ancient.txt": "x\n"})
		r.commit(beforeCutover, "base", map[string]string{"CHANGELOG.md": baseChangelog})
		r.commit(cutover, "fragments (#1807)", map[string]string{"changelog.d/README.md": "# Fragments\n"})
		for i := 0; i < 12; i++ {
			r.commit(afterCutover, "filler", map[string]string{"filler.txt": strings.Repeat("x\n", i+1)})
		}
		r.git("", "checkout", "-q", "-b", "feature")
		return r
	}
	for _, tc := range []struct {
		name      string
		depth     string
		direct    bool
		wantHint  bool
		wantFresh bool
	}{
		// main holds an ancient commit, base, the README commit and 12 fillers (15 commits): depth 14 cuts only the
		// ancient commit, so the clone is shallow with the README commit and its parent visible; depth 5 cuts the
		// README commit itself.
		{name: "deep enough passes", depth: "14"},
		{name: "deep enough still catches a direct edit", depth: "14", direct: true, wantFresh: true},
		{name: "cut before the README commit", depth: "5", wantHint: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := build()
			if tc.direct {
				r.commit(afterCutover, "direct", map[string]string{"CHANGELOG.md": withEntry("- Direct (#3).")})
			} else {
				r.commit(afterCutover, "fragment", map[string]string{"changelog.d/3-x.md": "### Fixed\n- x\n"})
			}
			clone := filepath.Join(t.TempDir(), "clone")
			r.git("", "clone", "-q", "--depth", tc.depth, "--no-single-branch", "file://"+r.dir, clone)
			if shallow := strings.TrimSpace(gitRepo{dir: clone}.mustRun(t, "rev-parse", "--is-shallow-repository")); shallow != "true" {
				t.Fatalf("the fixture clone must be shallow, got %q", shallow)
			}
			_, err := check(gitRepo{dir: clone}, "origin/main", "origin/feature")
			switch {
			case tc.wantHint:
				var missing historyMissingError
				if !errors.As(err, &missing) || !strings.Contains(err.Error(), "git fetch --unshallow") {
					t.Fatalf("want a history-missing error with the unshallow hint, got %v", err)
				}
				if strings.Contains(err.Error(), "changelog.d/ fragment") {
					t.Errorf("the unshallow refusal must not suggest a fragment: %v", err)
				}
			case tc.wantFresh:
				if err == nil || !strings.Contains(err.Error(), "CHANGELOG.md:6: - Direct (#3).") {
					t.Fatalf("want the direct edit reported, got %v", err)
				}
			default:
				if err != nil {
					t.Fatalf("a deep enough shallow clone should pass, got %v", err)
				}
			}
		})
	}
}

// A line blame has no branch commit for counts as new, and one authored before the cut-over is exempt (#2060).
func TestFreshEdits(t *testing.T) {
	edits := []directEdit{{line: 6, text: "- old"}, {line: 7, text: "- boundary"}, {line: 8, text: "- new"}}
	authored := map[int]int64{6: 100, 8: 300}
	got := freshEdits(edits, authored, 200)
	if want := []directEdit{{line: 7, text: "- boundary"}, {line: 8, text: "- new"}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("fresh = %v, want %v", got, want)
	}
}

// A user's blame.ignoreRevsFile must not move the credit for a line to another commit: the check blames with
// --ignore-revs-file "" (#2060).
func TestCheckBlameIgnoresConfiguredIgnoreRevs(t *testing.T) {
	r := newCutoverRepo(t)
	r.commit(afterCutover, "direct", map[string]string{"CHANGELOG.md": withEntry("- Direct (#3).")})
	rev := strings.TrimSpace(r.git("", "rev-parse", "HEAD"))
	ignore := filepath.Join(t.TempDir(), "ignore-revs")
	if err := os.WriteFile(ignore, []byte(rev+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "blame.ignoreRevsFile")
	t.Setenv("GIT_CONFIG_VALUE_0", ignore)
	_, err := check(gitRepo{dir: r.dir}, "main", "HEAD")
	if err == nil || !strings.Contains(err.Error(), "CHANGELOG.md:6: - Direct (#3).") {
		t.Fatalf("want the direct edit reported despite the ignore-revs config, got %v", err)
	}
}

func TestParseBlame(t *testing.T) {
	a, b := strings.Repeat("a", 40), strings.Repeat("b", 40)
	out := a + " 1 1 2\nauthor-time 100\nboundary\nfilename CHANGELOG.md\n\tline one\n" +
		a + " 2 2\n\tline two\n" +
		b + " 3 3 1\nauthor-time 200\nsummary x\nfilename CHANGELOG.md\n\tline three\n"
	if got, want := parseBlame(out), map[int]int64{3: 200}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestLoadFragmentsSkipsDotfiles(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"changelog.d/.DS_Store":         "\x00\x01",
		"changelog.d/.1-x.md.swp":       "\x00",
		"changelog.d/1-x.md":            "### Fixed\n- x\n",
		"changelog.d/.hidden-dir/a.txt": "x",
	})
	frags, err := loadFragments(filepath.Join(root, "changelog.d"))
	if err != nil || len(frags) != 1 || frags[0].name != "1-x.md" {
		t.Errorf("frags %v, err %v", frags, err)
	}
}

func TestLoadFragmentsOrdersProblemsByFileThenLine(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"changelog.d/2-b.md": "### Fixed\nprose\n",
		"changelog.d/1-a.md": "### Fixes\n- a\n",
		"changelog.d/3-c":    "x",
	})
	_, err := loadFragments(filepath.Join(root, "changelog.d"))
	if err == nil {
		t.Fatal("want an error")
	}
	got := strings.Split(err.Error(), "\n")
	want := []string{
		`changelog.d/1-a.md:1: unknown heading "### Fixes"`,
		"changelog.d/2-b.md:1: ### Fixed has no `- ` bullet under it",
		"changelog.d/2-b.md:2: write each entry",
		"changelog.d/3-c: a fragment is a .md file",
		"See changelog.d/README.md",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d:\n%s", len(got), len(want), err)
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("line %d: got %q, want prefix %q", i, got[i], want[i])
		}
	}
}

func TestAssembleRefusesAReleasedSectionWithoutForce(t *testing.T) {
	frags := []fragment{frag(t, "10-a.md", "### Fixed\n- A fixed (#10).\n")}
	_, err := assemble(sampleChangelog, frags, "0.5.0", "2026-12-01", false)
	if err == nil || !strings.Contains(err.Error(), "already has a released ## [0.5.0] - 2026-11-24 section") {
		t.Fatalf("want a refusal, got %v", err)
	}
	got, err := assemble(sampleChangelog, frags, "0.5.0", "2026-12-01", true)
	if err != nil {
		t.Fatal(err)
	}
	if want := "## [0.5.0] - 2026-11-24\n\n### Added\n- Released (#0).\n\n### Fixed\n- A fixed (#10).\n"; !strings.HasSuffix(got, want) {
		t.Errorf("-force: got\n%s\nwant suffix\n%s", got, want)
	}
	// With no fragments there is nothing to fold, so an existing section is fine: a rerun is a no-op.
	if again, err := assemble(sampleChangelog, nil, "0.5.0", "2026-12-01", false); err != nil || again != sampleChangelog {
		t.Errorf("rerun with no fragments: err %v, changed %v", err, again != sampleChangelog)
	}
}
