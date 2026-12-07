package main

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// storeCacheProject writes a small git-tracked project whose files carry findings.
func storeCacheProject(t *testing.T) string {
	t.Helper()
	root := filepath.Join(neutralTempDir(t), "proj")
	files := map[string]string{
		"src/main/kotlin/demo/A.kt": "package demo\n\nclass A {\n    fun a() = B().b()\n}\n",
		"src/main/kotlin/demo/B.kt": "package demo\n\nclass B {\n    fun b() = 1\n}\n",
		"src/main/kotlin/demo/C.kt": "package demo\n\nprivate fun unused() = 2\n",
	}
	for rel, content := range files {
		writeRepoFile(t, root, rel, content)
	}
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "add", ".")
	gitIn(t, root, "commit", "-q", "-m", "seed")
	return root
}

// storeCacheScan runs krit in root with KRIT_STORE_CACHE set to storeCache
// ("" unsets it) and returns the JSON report and stderr.
func storeCacheScan(t *testing.T, root, storeCache string, extra ...string) (string, string) {
	t.Helper()
	args := append([]string{"--no-daemon", "--no-fir", "--no-type-oracle", "-f", "json", "-v"}, extra...)
	args = append(args, ".")
	cmd := exec.Command(binPath, args...)
	cmd.Dir = root
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "KRIT_STORE_CACHE=") {
			env = append(env, kv)
		}
	}
	if storeCache != "" {
		env = append(env, "KRIT_STORE_CACHE="+storeCache)
	}
	cmd.Env = env
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() > 1 {
			t.Fatalf("krit %v: %v\nstderr=%s", args, err, stderr.String())
		}
	}
	return stdout.String(), stderr.String()
}

func storeCacheHits(t *testing.T, stderr string) string {
	t.Helper()
	m := cachedFilesRE.FindStringSubmatch(stderr)
	if m == nil {
		t.Fatalf("no cache summary in -v output:\n%s", stderr)
	}
	return m[1] + "/" + m[2]
}

// storeEntryCount counts the entry files under dir; 0 when dir is missing.
func storeEntryCount(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			n++
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return n
}

// With KRIT_STORE_CACHE=1 the unified store is the per-file cache backend:
// warm runs and the run after an edit are served from it, and every run
// reports the findings a fresh --no-cache scan reports (#2243).
func TestStoreCacheFindingsMatchFreshScan(t *testing.T) {
	root := storeCacheProject(t)
	storeDir := filepath.Join(neutralTempDir(t), "store")
	scan := func() (string, string) {
		t.Helper()
		return storeCacheScan(t, root, "1", "--store-dir", storeDir)
	}
	assertFresh := func(label, report string) {
		t.Helper()
		fresh, _ := storeCacheScan(t, root, "", "--no-cache")
		if len(findingKeys(t, fresh)) == 0 {
			t.Fatal("--no-cache reported no findings; the test project no longer exercises the cache")
		}
		if got, want := findingKeys(t, report), findingKeys(t, fresh); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("%s findings differ from --no-cache:\nstore: %v\nfresh: %v", label, got, want)
		}
	}

	cold, stderr := scan()
	if got := storeCacheHits(t, stderr); got != "0/3" {
		t.Fatalf("cold run: cache %s, want 0/3", got)
	}
	assertFresh("cold", cold)
	if n := storeEntryCount(t, storeDir); n != 3 {
		t.Fatalf("store holds %d entries after the cold run, want 3", n)
	}

	warm, stderr := scan()
	if got := storeCacheHits(t, stderr); got != "3/3" {
		t.Fatalf("warm run: cache %s, want 3/3", got)
	}
	assertFresh("warm", warm)

	writeRepoFile(t, root, "src/main/kotlin/demo/B.kt", "package demo\n\nclass B {\n    fun b() = 1\n}\n\nprivate fun alsoUnused() = 3\n")
	edited, stderr := scan()
	if got := storeCacheHits(t, stderr); got != "2/3" {
		t.Fatalf("run after the edit: cache %s, want 2/3 (two unchanged files served from the store)", got)
	}
	assertFresh("after the edit", edited)

	again, stderr := scan()
	if got := storeCacheHits(t, stderr); got != "3/3" {
		t.Fatalf("second run after the edit: cache %s, want 3/3", got)
	}
	assertFresh("second run after the edit", again)
}

// Without KRIT_STORE_CACHE the cache file stays the only per-file backend: an
// explicit --store-dir is never written by a scan without the type oracle.
func TestStoreCacheOffNeverTouchesStoreDir(t *testing.T) {
	root := storeCacheProject(t)
	storeDir := filepath.Join(neutralTempDir(t), "store")
	for _, value := range []string{"", "0"} {
		storeCacheScan(t, root, value, "--store-dir", storeDir)
		_, stderr := storeCacheScan(t, root, value, "--store-dir", storeDir)
		if got := storeCacheHits(t, stderr); got != "3/3" {
			t.Fatalf("KRIT_STORE_CACHE=%q warm run: cache %s, want 3/3 from the cache file", value, got)
		}
		if _, err := os.Stat(storeDir); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("KRIT_STORE_CACHE=%q: store dir exists after the scans (err %v)", value, err)
		}
	}
}

// With the store as the backend, a classpath change in the Gradle model must miss the per-file entries the cache
// file would also miss, so the warm run reports what a cache-free run reports (#2243). A rule hash that carries the
// library scope as a suffix is covered by TestAttachAnalysisStoreKeysOnTheWholeRuleHash.
func TestStoreCacheMissesOnClasspathChange(t *testing.T) {
	t.Setenv("KRIT_STORE_CACHE", "1")
	for _, family := range libraryScopeFamilies() {
		t.Run(family.name, func(t *testing.T) { storeCacheClasspathChange(t, family) })
	}
}

func storeCacheClasspathChange(t *testing.T, family libraryScopeFamily) {
	home := filepath.Join(t.TempDir(), "gradle-home")
	project := filepath.Join(neutralTempDir(t), "project")
	storeDir := filepath.Join(neutralTempDir(t), "store")
	jvmBuild := func(deps ...string) string {
		s := "plugins {\n    kotlin(\"jvm\")\n}\n\ndependencies {\n"
		for _, d := range deps {
			s += "    " + d + "\n"
		}
		return s + "}\n"
	}
	libJars := libraryScopeAarJars(home, family.libs...)
	unrelated := libraryScopeCacheJar(home, "androidx.annotation:annotation:1.9.1")
	p := libraryScopeProject{
		featureBuild: jvmBuild(libraryScopeDeclared(family.libs...)...),
		libBuild:     jvmBuild(),
		classpaths:   map[string][]string{"feature": append([]string{unrelated}, libJars...), "lib": {unrelated}},
	}
	p.write(t, project, family)
	scan := func(extra ...string) int {
		t.Helper()
		return libraryScopeFindings(t, project, family, append([]string{"--store-dir", storeDir}, extra...)...)
	}
	cold, warm := scan(), scan()
	uncached := scan("--no-cache", "--no-cross-file-cache")
	if cold != uncached || warm != uncached {
		t.Fatalf("library off :lib's classpath: cold %d, warm %d, cache-free %d", cold, warm, uncached)
	}
	p.classpaths["lib"] = append([]string{unrelated}, libJars...)
	p.write(t, project, family)
	warm = scan()
	changed := scan("--no-cache", "--no-cross-file-cache")
	if changed == uncached {
		t.Fatalf("the classpath change left the cache-free findings at %d; the test no longer exercises the key", changed)
	}
	if warm != changed {
		t.Fatalf("library on :lib's classpath: warm run %d, cache-free %d", warm, changed)
	}
}
