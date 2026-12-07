package parity_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/firchecks"
)

// writeGroupShardsProject writes a project with three kinds of source sets for
// KRIT_MODULE_SHARDS=groups (#2130): :core:main and :legacy:main compile like
// the merged session (the same opt-in; :legacy only at another JVM target), so
// they share the merged-settings unit; :feature:main adds a flag the merged
// session drops, and :core:test uses the compiler defaults and calls an
// internal function of :core:main, so each is a settings group of its own.
// :other:main also uses the defaults and calls the opt-in API without opting
// in, an error its real build reports.
func writeGroupShardsProject(t *testing.T) string {
	t.Helper()
	return writeGroupShardsProjectWith(t, nil)
}

// writeGroupShardsProjectWith is writeGroupShardsProject plus the files in
// extra, relative to the project; a "strict/" file adds the :strict project.
func writeGroupShardsProjectWith(t *testing.T, extra map[string]string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"settings.gradle.kts":                     "rootProject.name = \"fixture\"\ninclude(\":core\", \":feature\", \":legacy\", \":other\")\n",
		"krit.yml":                                "oracle:\n  classpath: []\n",
		"core/src/main/kotlin/core/Api.kt":        "package core\n\n@RequiresOptIn(level = RequiresOptIn.Level.ERROR)\nannotation class Exp\n\n@Exp\nfun risky(): Int = 1\n\nenum class Color { RED, GREEN }\n\ninternal fun secret(): String? = null\n",
		"core/src/test/kotlin/core/SecretTest.kt": "package core\n\nfun secretLength(): Int = secret()!!.length\n",
		"feature/src/main/kotlin/feature/Use.kt":  "package feature\n\nimport core.Color\nimport core.risky\n\nfun score(c: Color): Int = when (c) {\n    RED -> 1\n    GREEN -> 2\n}\n\n@OptIn(core.Exp::class)\nfun useRisky(): Int = risky()\n",
		"legacy/src/main/kotlin/legacy/Pair.kt":   "package legacy\n\n@JvmRecord\ndata class Pair(val a: Int, val b: Int)\n\nfun first(p: Pair?): Int = p!!.a\n",
		"other/src/main/kotlin/other/Bad.kt":      "package other\n\nimport core.risky\n\nfun unchecked(): Int = risky()\n",
	}
	maps.Copy(files, extra)
	for name, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set := func(project, name, kind, target, optIns, args, deps string) string {
		return fmt.Sprintf(`{"name":%[1]q,"kind":%[2]q,"platform":"jvm","sourceDirs":[%[3]q],"jvmTarget":%[4]q,"projectDeps":[%[5]s],"kotlin":{"optIn":[%[6]s],"freeCompilerArgs":[%[7]s]}}`,
			name, kind, filepath.Join(dir, project, "src", name, "kotlin"), target, deps, optIns, args)
	}
	project := func(path string, sets ...string) string {
		return fmt.Sprintf(`{"path":":%s","dir":%q,"sourceSets":[%s]}`, path, filepath.Join(dir, path), strings.Join(sets, ","))
	}
	projects := []string{
		project("core", set("core", "main", "main", "17", `"core.Exp"`, "", ""), set("core", "test", "test", "17", "", "", "")),
		project("feature", set("feature", "main", "main", "17", `"core.Exp"`, `"-Xcontext-sensitive-resolution"`, `":core"`)),
		project("legacy", set("legacy", "main", "main", "11", `"core.Exp"`, "", "")),
		project("other", set("other", "main", "main", "17", "", "", `":core"`)),
	}
	for name := range extra {
		if strings.HasPrefix(name, "strict/") {
			// Kotlin 2.0, so the when guards of its file do not compile.
			strict := strings.Replace(set("strict", "main", "main", "17", `"core.Exp"`, "", ""), `"freeCompilerArgs"`, `"languageVersion":"2.0","apiVersion":"2.0","freeCompilerArgs"`, 1)
			projects = append(projects, project("strict", strict))
			files["settings.gradle.kts"] = strings.Replace(files["settings.gradle.kts"], `":other")`, `":other", ":strict")`, 1)
			if err := os.WriteFile(filepath.Join(dir, "settings.gradle.kts"), []byte(files["settings.gradle.kts"]), 0o644); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	modelDir := filepath.Join(dir, ".krit", "gradle-model")
	if err := os.MkdirAll(modelDir, 0o755); err != nil {
		t.Fatal(err)
	}
	model := `{"schema":2,"projects":[` + strings.Join(projects, ",") + `]}`
	if err := os.WriteFile(filepath.Join(modelDir, "root.json"), []byte(model), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// runGroupShardsKrit runs a --fir scan with the type oracle on and returns its
// findings, one line each, sorted, and its stderr.
func runGroupShardsKrit(t *testing.T, bin, jar, project, shards string) ([]string, string) {
	t.Helper()
	return runGroupShardsKritIn(t, bin, jar, project, shards, "", "--fir", "--no-cache")
}

// runGroupShardsKritIn is runGroupShardsKrit with the state directory state
// (a fresh one when "") and flags in place of --fir --no-cache, so runs can
// share their caches.
func runGroupShardsKritIn(t *testing.T, bin, jar, project, shards, state string, flags ...string) ([]string, string) {
	t.Helper()
	if state == "" {
		state = t.TempDir()
	}
	args := append(slices.Clone(flags), "--no-fir-daemon", "--no-daemon", "--perf", "-f", "json", "-v", project)
	cmd := exec.Command(bin, args...)
	cmd.Dir = project
	cmd.Env = append(os.Environ(), "KRIT_FIR_JAR="+jar, "KRIT_MODULE_SHARDS="+shards, "KRIT_WORKER_AOT=0", "KRIT_STATE_DIR="+state)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() > 1) {
		t.Fatalf("krit %v: %v\nstderr:\n%s", args, err, stderr.String())
	}
	var report struct {
		Findings []struct {
			File    string `json:"file"`
			Line    int    `json:"line"`
			Column  int    `json:"column"`
			Rule    string `json:"rule"`
			Message string `json:"message"`
		} `json:"findings"`
		PerfTiming json.RawMessage `json:"perfTiming"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("krit %v: decode: %v\nstdout:\n%s", args, err, stdout.String())
	}
	var lines []string
	for _, f := range report.Findings {
		lines = append(lines, fmt.Sprintf("%s:%d:%d %s %s", f.File, f.Line, f.Column, f.Rule, f.Message))
	}
	slices.Sort(lines)
	var perfJSON bytes.Buffer
	if len(report.PerfTiming) > 0 {
		if err := json.Compact(&perfJSON, report.PerfTiming); err != nil {
			t.Fatalf("krit %v: compact perf: %v", args, err)
		}
	}
	return lines, stderr.String() + "\nperf: " + perfJSON.String()
}

// KRIT_MODULE_SHARDS=groups compiles one unit per settings group plus one
// with the merged session's settings, takes the type oracle and the FIR check
// from those compiles, and reports the same findings as the default flow, in
// which the merged compile serves the oracle and the settings split rechecks
// the groups (#2130). The default flow is unchanged.
func TestFirGroupShardsMatchTheDefaultFlowEndToEnd(t *testing.T) {
	root := repoRoot(t)
	jar := firchecks.FindFirJar([]string{root})
	if jar == "" || !isExecutableJar(jar) {
		t.Skip("krit-fir executable jar not found; run `cd tools/krit-fir && ./gradlew shadowJar`")
	}
	bin := buildVerdictKrit(t, root)
	project := writeGroupShardsProject(t)
	bad := filepath.Join(project, "other", "src", "main", "kotlin", "other", "Bad.kt")

	want, def := runGroupShardsKrit(t, bin, jar, project, "")
	for _, line := range []string{
		"verbose: Running krit-fir (",
		"verbose: FIR settings: session 2: :core:test, :other:main [(compiler defaults) jvm=17]",
		"verbose: FIR settings: session 3: :feature:main [-opt-in=core.Exp -Xcontext-sensitive-resolution jvm=17]",
		"1 gated files now authoritative, 1 now gated on a missing opt-in",
		"verbose: FIR gated: " + bad + ": This declaration needs opt-in.",
	} {
		if !strings.Contains(def, line) {
			t.Fatalf("default flow: missing %q; stderr:\n%s", line, def)
		}
	}
	if strings.Contains(def, "settings-group shards") || strings.Contains(def, "moduleShardsGroups") {
		t.Fatalf("default flow used the settings-group shards; stderr:\n%s", def)
	}

	got, groups := runGroupShardsKrit(t, bin, jar, project, "groups")
	for _, line := range []string{
		"verbose: module oracle: settings groups: 3 units, 2 with their own settings and 1 with the merged session's (5 source sets)",
		"verbose: fir check: reusing the settings-group shards' check of ",
		"verbose: FIR settings: no recheck: the settings-group shards checked every file with its own group's settings",
		"verbose: FIR gated: " + bad + ": This declaration needs opt-in.",
		`"moduleShardsGroups"`,
		`"oracleJvmLaunched":0`,
		`"order":"groupShards"`,
	} {
		if !strings.Contains(groups, line) {
			t.Fatalf("groups: missing %q; stderr:\n%s", line, groups)
		}
	}
	for _, line := range []string{"verbose: Running krit-fir (", "verbose: FIR settings: rechecked "} {
		if strings.Contains(groups, line) {
			t.Fatalf("groups: %q shows a merged compile or a settings recheck; stderr:\n%s", line, groups)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("groups findings differ from the default flow's\ndefault:\n%s\ngroups:\n%s", strings.Join(want, "\n"), strings.Join(got, "\n"))
	}
	if len(want) == 0 {
		t.Fatal("the fixture reports no findings, so the comparison proves nothing")
	}

	// With no settings group of its own the mode does not apply, and the
	// default flow runs.
	uniform := writeJvmTargetSplitProject(t)
	_, fallback := runGroupShardsKrit(t, bin, jar, uniform, "groups")
	for _, line := range []string{
		"verbose: module oracle: settings-group shards not used (no settings group differs from the merged session (2 groups)); using the whole-repository compile",
		"verbose: Running krit-fir (",
	} {
		if !strings.Contains(fallback, line) {
			t.Fatalf("groups fallback: missing %q; stderr:\n%s", line, fallback)
		}
	}
}

// residualGroupShardsFiles are files the Gradle model's source sets do not
// own, and one the :strict group's own settings cannot compile.
var residualGroupShardsFiles = map[string]string{
	// :core:main gains label() for Extra.kt.
	"core/src/main/kotlin/core/Api.kt": "package core\n\n@RequiresOptIn(level = RequiresOptIn.Level.ERROR)\nannotation class Exp\n\n@Exp\nfun risky(): Int = 1\n\nenum class Color { RED, GREEN }\n\ninternal fun secret(): String? = null\n\nfun label(): String = \"x\"\n",
	// A source root the model does not export; label() is in :core:main.
	"core/src/integrationTest/kotlin/core/Extra.kt": "package core\n\nfun extraLen(): Int = label()!!.length\n",
	// Kotlin under a Java root the model does not export; :other:main does
	// not opt in to core.Exp, the merged session does.
	"other/src/main/java/other/Late.kt": "package other\n\nimport core.risky\n\nfun late(): Int = risky()\n",
	// Outside every Gradle project.
	"tools/src/main/kotlin/tools/Build.kt": "package tools\n\nfun name(): String = \"x\"\n\nfun len(): Int = name()!!.length\n",
	// When guards need Kotlin 2.2; :strict:main is at 2.0.
	"strict/src/main/kotlin/strict/Open.kt": "package strict\n\nfun open(s: Any, t: String?): Int = when (s) {\n    is String if s.isEmpty() -> t!!.length\n    else -> 0\n}\n",
}

// KRIT_MODULE_SHARDS=groups covers the files no model source set owns with
// residual units compiled with the merged session's settings, as the merged
// compile does, so they keep their oracle facts and FIR verdicts (#2130).
//
// It also pins the one class of files whose verdict differs from the default
// flow's: a file its own group's settings gate for a reason other than a
// missing opt-in or the JVM target. The default flow's settings split keeps
// the merged session's verdict for it; groups mode compiles it only with its
// own group's settings, so it is gated and keeps Go's findings.
func TestFirGroupShardsCoverResidualRootsAndPinKeptFiles(t *testing.T) {
	root := repoRoot(t)
	jar := firchecks.FindFirJar([]string{root})
	if jar == "" || !isExecutableJar(jar) {
		t.Skip("krit-fir executable jar not found; run `cd tools/krit-fir && ./gradlew shadowJar`")
	}
	bin := buildVerdictKrit(t, root)
	project := writeGroupShardsProjectWith(t, residualGroupShardsFiles)
	path := func(name string) string { return filepath.Join(project, filepath.FromSlash(name)) }
	// strict/.../Open.kt: gated in groups mode by "when guards" at Kotlin 2.0;
	// the default flow keeps the merged session's authoritative verdict.
	kept := path("strict/src/main/kotlin/strict/Open.kt")

	want, def := runGroupShardsKrit(t, bin, jar, project, "")
	for _, line := range []string{"verbose: Running krit-fir (", "1 kept the merged verdict"} {
		if !strings.Contains(def, line) {
			t.Fatalf("default flow: missing %q; stderr:\n%s", line, def)
		}
	}
	got, groups := runGroupShardsKrit(t, bin, jar, project, "groups")
	for _, line := range []string{
		"verbose: module oracle: settings groups: 4 units, 3 with their own settings and 1 with the merged session's (6 source sets)",
		"verbose: module oracle: 3 residual source roots for 3 uncovered files (3 to analyze)",
		"files covered (0 without facts)",
		"verbose: fir check: reusing the settings-group shards' check of ",
		"verbose: FIR gated: " + kept + ": The feature \"when guards\"",
	} {
		if !strings.Contains(groups, line) {
			t.Fatalf("groups: missing %q; stderr:\n%s", line, groups)
		}
	}
	if strings.Contains(groups, "verbose: Running krit-fir (") {
		t.Fatalf("groups ran the merged compile; stderr:\n%s", groups)
	}
	for _, name := range []string{"core/src/integrationTest/kotlin/core/Extra.kt", "other/src/main/java/other/Late.kt", "tools/src/main/kotlin/tools/Build.kt"} {
		if strings.Contains(groups, "verbose: FIR gated: "+path(name)) || strings.Contains(def, "verbose: FIR gated: "+path(name)) {
			t.Fatalf("%s: gated; want the merged session's verdict in both flows\ndefault:\n%s\ngroups:\n%s", name, def, groups)
		}
	}
	if strings.Contains(def, "verbose: FIR gated: "+kept) {
		t.Fatalf("default flow gated %s; stderr:\n%s", kept, def)
	}
	// The oracle's facts say label() and name() are non-null.
	for _, finding := range []string{
		"core/src/integrationTest/kotlin/core/Extra.kt:3:",
		"tools/src/main/kotlin/tools/Build.kt:5:",
	} {
		if !slices.ContainsFunc(got, func(l string) bool {
			return strings.HasPrefix(l, finding) && strings.Contains(l, " UnnecessaryNotNullOperator ")
		}) {
			t.Fatalf("groups: no UnnecessaryNotNullOperator at %s, which needs oracle facts:\n%s", finding, strings.Join(got, "\n"))
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("groups findings differ from the default flow's\ndefault:\n%s\ngroups:\n%s", strings.Join(want, "\n"), strings.Join(got, "\n"))
	}
}

// An unchanged rerun of KRIT_MODULE_SHARDS=groups takes every unit from the
// cache and starts no merged compile, also when the cached types.json is
// fresh because a run without --fir wrote it (#2130).
func TestFirGroupShardsRerunStartsNoMergedCompile(t *testing.T) {
	root := repoRoot(t)
	jar := firchecks.FindFirJar([]string{root})
	if jar == "" || !isExecutableJar(jar) {
		t.Skip("krit-fir executable jar not found; run `cd tools/krit-fir && ./gradlew shadowJar`")
	}
	bin := buildVerdictKrit(t, root)
	noMergedCompile := func(name, stderr string) {
		t.Helper()
		if !strings.Contains(stderr, "verbose: fir check: reusing the settings-group shards' check of ") {
			t.Fatalf("%s: the check did not ride on the group units; stderr:\n%s", name, stderr)
		}
		for _, line := range []string{"verbose: Running krit-fir (", "verbose: Starting krit-fir daemon", "verbose: FIR settings: rechecked "} {
			if strings.Contains(stderr, line) {
				t.Fatalf("%s: %q shows a merged compile; stderr:\n%s", name, line, stderr)
			}
		}
	}

	project := writeGroupShardsProject(t)
	state := t.TempDir()
	first, _ := runGroupShardsKritIn(t, bin, jar, project, "groups", state, "--fir")
	second, rerun := runGroupShardsKritIn(t, bin, jar, project, "groups", state, "--fir")
	noMergedCompile("rerun", rerun)
	if !strings.Contains(rerun, "verbose: module oracle: 3 modules (3 cached, 0 to analyze)") {
		t.Fatalf("rerun: units not cached; stderr:\n%s", rerun)
	}
	if !slices.Equal(first, second) || len(first) == 0 {
		t.Fatalf("rerun findings differ\nfirst:\n%s\nrerun:\n%s", strings.Join(first, "\n"), strings.Join(second, "\n"))
	}

	project = writeGroupShardsProject(t)
	state = t.TempDir()
	runGroupShardsKritIn(t, bin, jar, project, "", state, "--no-fir")
	_, fresh := runGroupShardsKritIn(t, bin, jar, project, "groups", state, "--fir")
	if !strings.Contains(fresh, "oracle freshness gate") {
		t.Fatalf("after --no-fir: the cached types.json was not fresh; stderr:\n%s", fresh)
	}
	noMergedCompile("after --no-fir", fresh)
}

// A residual file resolves against the request's classpath in groups mode, as
// in the merged compile: here it imports a class only :feature:main's
// classpath holds, which its template, :core:main, lacks (#2130).
func TestFirGroupShardsResidualsUseTheRequestClasspath(t *testing.T) {
	root := repoRoot(t)
	jar := firchecks.FindFirJar([]string{root})
	if jar == "" || !isExecutableJar(jar) {
		t.Skip("krit-fir executable jar not found; run `cd tools/krit-fir && ./gradlew shadowJar`")
	}
	javac := findJavac()
	if javac == "" {
		t.Skip("javac not found (set JAVA_HOME or put a JDK on PATH)")
	}
	libSrc, classes := t.TempDir(), t.TempDir()
	lib := filepath.Join(libSrc, "vendor", "Lib.java")
	if err := os.MkdirAll(filepath.Dir(lib), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lib, []byte("package vendor;\n\npublic final class Lib {\n    public static int size() { return 1; }\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(javac, "-d", classes, lib).CombinedOutput(); err != nil {
		t.Fatalf("javac: %v\n%s", err, out)
	}
	bin := buildVerdictKrit(t, root)
	name := "core/src/extra/kotlin/core/Vendored.kt"
	project := writeGroupShardsProjectWith(t, map[string]string{
		name: "package core\n\nimport vendor.Lib\n\nfun vendored(s: String?): Int = Lib.size() + s!!.length\n",
	})
	modelPath := filepath.Join(project, ".krit", "gradle-model", "root.json")
	model, err := os.ReadFile(modelPath)
	if err != nil {
		t.Fatal(err)
	}
	featureDirs := fmt.Sprintf(`"sourceDirs":[%q]`, filepath.Join(project, "feature", "src", "main", "kotlin"))
	withLib := strings.Replace(string(model), featureDirs, featureDirs+fmt.Sprintf(`,"classpath":[%q]`, classes), 1)
	if withLib == string(model) {
		t.Fatal("model: :feature:main not found")
	}
	if err := os.WriteFile(modelPath, []byte(withLib), 0o644); err != nil {
		t.Fatal(err)
	}
	gated := "verbose: FIR gated: " + filepath.Join(project, filepath.FromSlash(name))

	want, def := runGroupShardsKrit(t, bin, jar, project, "")
	if strings.Contains(def, gated) {
		t.Fatalf("default flow gated %s; stderr:\n%s", name, def)
	}
	got, groups := runGroupShardsKrit(t, bin, jar, project, "groups")
	if !strings.Contains(groups, "verbose: fir check: reusing the settings-group shards' check of ") {
		t.Fatalf("groups: the check did not ride on the group units; stderr:\n%s", groups)
	}
	if strings.Contains(groups, gated) {
		t.Fatalf("groups gated %s; want it resolved against the request classpath; stderr:\n%s", name, groups)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("groups findings differ from the default flow's\ndefault:\n%s\ngroups:\n%s", strings.Join(want, "\n"), strings.Join(got, "\n"))
	}
}

// A file outside every project resolves against the merged-settings unit's own
// sources in groups mode, as in the merged compile: here it calls label(), a
// function of :core:main, which has no built output (#2130).
func TestFirGroupShardsOutsideFilesSeeTheFallbackSources(t *testing.T) {
	root := repoRoot(t)
	jar := firchecks.FindFirJar([]string{root})
	if jar == "" || !isExecutableJar(jar) {
		t.Skip("krit-fir executable jar not found; run `cd tools/krit-fir && ./gradlew shadowJar`")
	}
	bin := buildVerdictKrit(t, root)
	name := "tools/src/main/kotlin/tools/Label.kt"
	project := writeGroupShardsProjectWith(t, map[string]string{
		"core/src/main/kotlin/core/Api.kt": residualGroupShardsFiles["core/src/main/kotlin/core/Api.kt"],
		name:                               "package tools\n\nimport core.label\n\nfun labelLen(): Int = label()!!.length\n",
	})
	gated := "verbose: FIR gated: " + filepath.Join(project, filepath.FromSlash(name))

	want, def := runGroupShardsKrit(t, bin, jar, project, "")
	if strings.Contains(def, gated) {
		t.Fatalf("default flow gated %s; stderr:\n%s", name, def)
	}
	got, groups := runGroupShardsKrit(t, bin, jar, project, "groups")
	if !strings.Contains(groups, "verbose: fir check: reusing the settings-group shards' check of ") {
		t.Fatalf("groups: the check did not ride on the group units; stderr:\n%s", groups)
	}
	if strings.Contains(groups, gated) {
		t.Fatalf("groups gated %s; want it resolved against the merged-settings unit's sources; stderr:\n%s", name, groups)
	}
	if !slices.ContainsFunc(got, func(l string) bool {
		return strings.HasPrefix(l, name+":5:") && strings.Contains(l, " UnnecessaryNotNullOperator ")
	}) {
		t.Fatalf("groups: no UnnecessaryNotNullOperator at %s:5, which needs oracle facts:\n%s", name, strings.Join(got, "\n"))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("groups findings differ from the default flow's\ndefault:\n%s\ngroups:\n%s", strings.Join(want, "\n"), strings.Join(got, "\n"))
	}
}

// A source set that depends on a project of an included build, which the Gradle model does not export
// and nothing built, sees that project's sources in groups mode, as in the merged compile: here
// :feature:main, a settings group of its own, calls kitName() of :parts:kit (#2288).
func TestFirGroupShardsSeeAnUnexportedProjectsSources(t *testing.T) {
	root := repoRoot(t)
	jar := firchecks.FindFirJar([]string{root})
	if jar == "" || !isExecutableJar(jar) {
		t.Skip("krit-fir executable jar not found; run `cd tools/krit-fir && ./gradlew shadowJar`")
	}
	bin := buildVerdictKrit(t, root)
	name := "feature/src/main/kotlin/feature/UseKit.kt"
	project := writeGroupShardsProjectWith(t, map[string]string{
		"parts/kit/src/main/kotlin/kit/Kit.kt": "package kit\n\nfun kitName(): String = \"x\"\n",
		name:                                   "package feature\n\nimport kit.kitName\n\nfun kitLen(): Int = kitName()!!.length\n",
	})
	modelPath := filepath.Join(project, ".krit", "gradle-model", "root.json")
	model, err := os.ReadFile(modelPath)
	if err != nil {
		t.Fatal(err)
	}
	featureDeps := fmt.Sprintf(`"sourceDirs":[%q],"jvmTarget":"17","projectDeps":[":core"]`, filepath.Join(project, "feature", "src", "main", "kotlin"))
	withKit := strings.Replace(string(model), featureDeps, strings.Replace(featureDeps, `[":core"]`, `[":core",":parts:kit"]`, 1), 1)
	if withKit == string(model) {
		t.Fatal("model: :feature:main not found")
	}
	if err := os.WriteFile(modelPath, []byte(withKit), 0o644); err != nil {
		t.Fatal(err)
	}
	gated := "verbose: FIR gated: " + filepath.Join(project, filepath.FromSlash(name))

	want, def := runGroupShardsKrit(t, bin, jar, project, "")
	if strings.Contains(def, gated) {
		t.Fatalf("default flow gated %s; stderr:\n%s", name, def)
	}
	got, groups := runGroupShardsKrit(t, bin, jar, project, "groups")
	for _, line := range []string{
		"verbose: fir check: reusing the settings-group shards' check of ",
		"verbose: module oracle: 1 source roots outside every model project as context of 1 units that depend on a project the model does not export: :feature:main",
	} {
		if !strings.Contains(groups, line) {
			t.Fatalf("groups: missing %q; stderr:\n%s", line, groups)
		}
	}
	if strings.Contains(groups, gated) {
		t.Fatalf("groups gated %s; want it resolved against the unexported project's sources; stderr:\n%s", name, groups)
	}
	if !slices.ContainsFunc(got, func(l string) bool {
		return strings.HasPrefix(l, name+":5:") && strings.Contains(l, " UnnecessaryNotNullOperator ")
	}) {
		t.Fatalf("groups: no UnnecessaryNotNullOperator at %s:5, which needs oracle facts:\n%s", name, strings.Join(got, "\n"))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("groups findings differ from the default flow's\ndefault:\n%s\ngroups:\n%s", strings.Join(want, "\n"), strings.Join(got, "\n"))
	}
}
