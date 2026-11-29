package devjar

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeJarRepo lays out scripts/build-dev-jar.sh with a fake `go` (printing a
// fixed source hash) and a fake tools/krit-fir/gradlew that logs its
// arguments and writes the jar. It returns the repo, the jar dir and the log.
func fakeJarRepo(t *testing.T) (repo, jars, log string) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	tmp := t.TempDir()
	repo, jars, log = filepath.Join(tmp, "repo"), filepath.Join(tmp, "jars"), filepath.Join(tmp, "gradlew.log")
	script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "build-dev-jar.sh"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"scripts/build-dev-jar.sh": string(script),
		"bin/go":                   "#!/usr/bin/env bash\necho fakehash0123456789ab\n",
		"tools/krit-fir/gradlew": "#!/usr/bin/env bash\necho \"$*\" >> " + log + "\n" +
			"mkdir -p build/libs && echo jar > build/libs/krit-fir.jar\n",
	}
	for rel, content := range files {
		path := filepath.Join(repo, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return repo, jars, log
}

func runBuildDevJar(t *testing.T, repo, jars string, env ...string) string {
	t.Helper()
	cmd := exec.Command("bash", "scripts/build-dev-jar.sh", "krit-fir")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(),
		"PATH="+filepath.Join(repo, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"KRIT_DEV_JAR_DIR="+jars,
		"KRIT_DEV_JAR_GRADLE_ARGS=",
	)
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build-dev-jar.sh: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// TestBuildDevJarPassesGradleArgs: perf-guard builds its jars with
// KRIT_DEV_JAR_GRADLE_ARGS=--no-daemon, so the build leaves no Gradle or
// Kotlin daemon to share the CPU with the timed runs, and it needs no
// `gradlew --stop`, which stopped every daemon of that Gradle version for
// the user (#1980).
func TestBuildDevJarPassesGradleArgs(t *testing.T) {
	repo, jars, log := fakeJarRepo(t)
	out := runBuildDevJar(t, repo, jars, "KRIT_DEV_JAR_GRADLE_ARGS=--no-daemon --quiet")
	if want := filepath.Join(jars, "fakehash0123456789ab", "krit-fir.jar"); !strings.HasSuffix(out, want) {
		t.Fatalf("build-dev-jar.sh printed %q, want the jar path %s", out, want)
	}
	got, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "--no-daemon --quiet shadowJar" {
		t.Errorf("gradlew ran with %q, want %q", strings.TrimSpace(string(got)), "--no-daemon --quiet shadowJar")
	}
	// The jar is cached now: no Gradle runs, so nothing is left to stop.
	runBuildDevJar(t, repo, jars, "KRIT_DEV_JAR_GRADLE_ARGS=--no-daemon")
	if again, _ := os.ReadFile(log); string(again) != string(got) {
		t.Errorf("a cached jar ran gradlew again:\n%s", again)
	}
}

// TestBuildDevJarBuildsAnotherRoot: perf-guard builds the base tree's jar
// with the head's script (KRIT_DEV_JAR_ROOT), since a base's own script may
// predate KRIT_DEV_JAR_GRADLE_ARGS.
func TestBuildDevJarBuildsAnotherRoot(t *testing.T) {
	repo, jars, log := fakeJarRepo(t)
	other, _, _ := fakeJarRepo(t)
	cmd := exec.Command("bash", filepath.Join(other, "scripts", "build-dev-jar.sh"), "krit-fir")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(),
		"PATH="+filepath.Join(repo, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"KRIT_DEV_JAR_DIR="+jars,
		"KRIT_DEV_JAR_ROOT="+repo,
		"KRIT_DEV_JAR_GRADLE_ARGS=--no-daemon",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build-dev-jar.sh: %v\n%s", err, out)
	}
	if got, err := os.ReadFile(log); err != nil || strings.TrimSpace(string(got)) != "--no-daemon shadowJar" {
		t.Errorf("KRIT_DEV_JAR_ROOT's gradlew ran with %q (err %v), want --no-daemon shadowJar", got, err)
	}
	if _, err := os.Stat(filepath.Join(repo, "tools", "krit-fir", "build", "libs", "krit-fir.jar")); err != nil {
		t.Errorf("the jar was not built under KRIT_DEV_JAR_ROOT: %v", err)
	}
}

// TestPerfGuardBuildsJarsWithoutDaemons pins perf-guard.sh to the
// daemon-free builds above, instead of `gradlew --stop` after each one.
func TestPerfGuardBuildsJarsWithoutDaemons(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "perf-guard.sh"))
	if err != nil {
		t.Fatal(err)
	}
	var builds int
	for _, line := range strings.Split(string(data), "\n") {
		code := strings.TrimSpace(line)
		if strings.HasPrefix(code, "#") {
			continue
		}
		if strings.Contains(code, "gradlew") && strings.Contains(code, "--stop") {
			t.Errorf("perf-guard.sh stops Gradle daemons, which also stops other worktrees' builds:\n%s", code)
		}
		if strings.Contains(code, "build-dev-jar.sh") {
			builds++
			if !strings.Contains(code, "KRIT_DEV_JAR_GRADLE_ARGS=--no-daemon") {
				t.Errorf("perf-guard.sh builds a jar without KRIT_DEV_JAR_GRADLE_ARGS=--no-daemon:\n%s", code)
			}
		}
	}
	if builds != 2 {
		t.Fatalf("found %d build-dev-jar.sh calls in perf-guard.sh, want 2 (base and head); update this test", builds)
	}
}
