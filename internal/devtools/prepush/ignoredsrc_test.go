package prepush

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// ignoredSrcRepo builds a throwaway repository whose .gitignore has the
// root's **/build/ rule plus extra lines, with the given files on disk and a
// committed Uses.java, and returns its path (#1986).
func ignoredSrcRepo(t *testing.T, gitignore string, files ...string) string {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@localhost",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@localhost",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(rel, content string) {
		t.Helper()
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script, err := os.ReadFile(filepath.Join(repoRoot(t), "scripts", "pre-push.sh"))
	if err != nil {
		t.Fatal(err)
	}
	git("init", "-q", "-b", "main")
	write("scripts/pre-push.sh", string(script))
	write(".gitignore", "**/build/\n"+gitignore)
	write("plugin/src/test/java/Uses.java", "class Uses {}\n")
	git("add", ".")
	git("commit", "-q", "-m", "base")
	for _, f := range files {
		write(f, "// stand-in\n")
	}
	return dir
}

// runIgnoredSrcOnly runs the hook with every check but ignoredsrc skipped,
// as if a branch changed one Java test file.
func runIgnoredSrcOnly(t *testing.T, dir string) (string, error) {
	t.Helper()
	return runIgnoredSrcFor(t, dir, "plugin/src/test/java/Uses.java")
}

// runIgnoredSrcFor runs the hook with every check but ignoredsrc skipped,
// as if a branch changed the given file.
func runIgnoredSrcFor(t *testing.T, dir, changed string) (string, error) {
	t.Helper()
	cmd := exec.Command("bash", "scripts/pre-push.sh")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"KRIT_PREPUSH_FILES="+changed,
		"KRIT_PREPUSH_SKIP="+strings.Join(checksExcept(t, "ignoredsrc"), ","),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// TestIgnoredSrcCatchesIgnoredSourceFile is #1981's case: AGP stand-ins in a
// com.android.build package matched **/build/, so the commit left them out
// and CI failed at :compileTestJava while every local build passed.
func TestIgnoredSrcCatchesIgnoredSourceFile(t *testing.T) {
	requireBashAndGit(t)
	for name, tc := range map[string]struct{ gitignore, file string }{
		"java": {"", "plugin/src/test/java/com/android/build/api/dsl/ApplicationExtension.java"},
		// A new source set: src/main/ is untracked and holds only ignored
		// files, which `git ls-files -o -i --directory` reports as src/main/.
		"kotlin": {"", "plugin/src/main/kotlin/com/example/build/Tool.kt"},
		// The root .gitignore's coverage/ rule hides a coverage package too.
		"coverage": {"coverage/\n", "plugin/src/main/kotlin/com/example/coverage/Report.kt"},
		// A single ignored file, not a directory.
		"file": {"*.gen.kt\n", "plugin/src/main/kotlin/com/example/Api.gen.kt"},
		// A Kotlin script inside a source root.
		"kts": {"", "plugin/src/main/kotlin/com/example/build/Config.kts"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := ignoredSrcRepo(t, tc.gitignore, tc.file)
			out, err := runIgnoredSrcOnly(t, dir)
			if err == nil {
				t.Fatalf("ignoredsrc passed a git-ignored source file:\n%s", out)
			}
			for _, want := range []string{tc.file, ".gitignore", "!", "rename the package"} {
				if !strings.Contains(out, want) {
					t.Errorf("output is missing %q:\n%s", want, out)
				}
			}
		})
	}
}

func TestIgnoredSrcPassesNegatedOrNonSourceFiles(t *testing.T) {
	requireBashAndGit(t)
	dir := ignoredSrcRepo(t,
		// The fix #1981 shipped: re-include the package's build/ directory.
		"!plugin/src/test/java/com/android/build/\n",
		"plugin/src/test/java/com/android/build/api/dsl/ApplicationExtension.java",
		// Build output and generated sources are not source roots.
		"plugin/build/generated/source/kapt/main/com/example/Gen.java",
		"plugin/build/tmp/kotlin/src/main/kotlin/Copied.kt",
		"build/classes/java/main/Main.java",
		// An ignored directory inside a source root with no Kotlin or Java.
		"plugin/src/main/java/com/example/build/notes.txt",
	)
	if out, err := runIgnoredSrcOnly(t, dir); err != nil {
		t.Fatalf("ignoredsrc failed on a tree with no ignored sources: %v\n%s", err, out)
	}
}

// TestIgnoredSrcRunsOnGoOnlyPush: an ignored file is never in the diff, and
// Go tests read the Kotlin and Java fixtures under tests/fixtures/ and
// internal/rules/, so a push that changes only Go files must still run the
// check (#2044 review).
func TestIgnoredSrcRunsOnGoOnlyPush(t *testing.T) {
	requireBashAndGit(t)
	file := "tests/fixtures/positive/android/src/main/kotlin/com/x/build/Foo.kt"
	dir := ignoredSrcRepo(t, "", file)
	out, err := runIgnoredSrcFor(t, dir, "internal/rules/android_test.go")
	if err == nil || !strings.Contains(out, file) {
		t.Fatalf("a Go-only push passed with %s git-ignored (err=%v):\n%s", file, err, out)
	}
}

// TestIgnoredSrcWithUntrackedFilesOff: status.showUntrackedFiles=no makes
// git status default to -uno, which git refuses with --ignored=matching, so
// the check passes -unormal itself.
func TestIgnoredSrcWithUntrackedFilesOff(t *testing.T) {
	requireBashAndGit(t)
	file := "plugin/src/test/java/com/android/build/api/dsl/ApplicationExtension.java"
	dir := ignoredSrcRepo(t, "", file)
	cmd := exec.Command("git", "config", "status.showUntrackedFiles", "no")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git config: %v\n%s", err, out)
	}
	out, err := runIgnoredSrcOnly(t, dir)
	if err == nil || !strings.Contains(out, file) {
		t.Fatalf("ignoredsrc missed %s with status.showUntrackedFiles=no (err=%v):\n%s", file, err, out)
	}
}
