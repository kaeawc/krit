// Package externalrule_test exercises examples/external-rule end-to-end.
//
// Gates on prerequisites being present (java on PATH, krit-rule-api in
// ~/.m2, locatable krit-fir.jar) and t.Skips otherwise so `make
// integration` stays green on developer machines without a JVM. The
// dedicated `external-rule-example` CI job stages the prerequisites
// and exercises the test for real.
package externalrule_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/daemon"
	"github.com/kaeawc/krit/internal/oracle"
)

const (
	ruleID              = "example.NoPrintln"
	expectedPrintlnLine = 5 // samples/.../Greeter.kt: line 5 holds the println(

	// SuspendInNonSuspendLambdaRule fires on doSuspendWork() inside
	// runRegularBlock { ... } at SuspendMisuse.kt:21. The rule
	// requires NEEDS_RESOLVER and asks the daemon-backed Resolver
	// whether the enclosing lambda's parameter type is suspend; on
	// SuspendOk.kt the parameter is `suspend () -> Unit` so the rule
	// must NOT fire.
	suspendRuleID           = "example.SuspendInNonSuspendLambda"
	expectedSuspendCallLine = 21
)

func TestExternalRuleExample_EndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping external-rule integration test in -short mode")
	}
	if _, err := exec.LookPath("java"); err != nil {
		t.Skip("skipping: `java` not on PATH (JDK 21+ required)")
	}

	repoRoot := repoRoot(t)
	exampleDir := filepath.Join(repoRoot, "examples", "external-rule")

	kritRuleApiVersion, ok := locateLocalKritRuleApi()
	if !ok {
		t.Skip("skipping: dev.jasonpearson.krit:krit-rule-api not in ~/.m2/repository " +
			"(run `./gradlew -p tools/krit-rule-api publishToMavenLocal -PkritVersion=<v>`)")
	}

	// Custom rule jars run in the krit-fir daemon. Pin the located jar for
	// the krit subprocesses so they use the same one.
	firJar := oracle.FindJar([]string{repoRoot})
	if firJar == "" {
		t.Skip("skipping: krit-fir.jar not located. Set KRIT_FIR_JAR or run " +
			"`make fir-jar` (or `./gradlew -p tools/krit-fir shadowJar`)")
	}
	t.Setenv(oracle.BackendFIR.JarEnvVar(), firJar)

	kritBin := buildKritBinary(t, repoRoot)
	jarPath := buildExampleRuleJar(t, exampleDir, kritRuleApiVersion)
	samplesDir := filepath.Join(exampleDir, "samples")
	positiveFile, err := filepath.Abs(filepath.Join(
		samplesDir, "src", "main", "kotlin", "com", "example", "positive", "Greeter.kt"))
	if err != nil {
		t.Fatalf("absolutize positive sample: %v", err)
	}

	t.Run("list-rules shows the plugin rule", func(t *testing.T) {
		stdout := runKrit(t, kritBin, repoRoot,
			"--list-rules",
			"--custom-rule-jars", jarPath,
			samplesDir,
		)
		if !strings.Contains(stdout, ruleID) {
			t.Fatalf("expected --list-rules to include %q; got:\n%s", ruleID, stdout)
		}
		// printListRules at early_exits.go:380 renders plugin-loaded
		// rules with a leading `  P  ` column — match loosely so column
		// width tweaks don't snap the assertion.
		if !strings.Contains(stdout, " P ") {
			t.Fatalf("expected --list-rules to include the `P ` plugin marker; got:\n%s", stdout)
		}
	})

	t.Run("findings only on positive sample", func(t *testing.T) {
		stdout := runKrit(t, kritBin, repoRoot,
			"--custom-rule-jars", jarPath,
			"--daemon",
			"-f", "json",
			"--no-cache",
			"-q",
			samplesDir,
		)

		var payload struct {
			Findings []struct {
				File string `json:"file"`
				Line int    `json:"line"`
				Rule string `json:"rule"`
			} `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("invalid JSON output: %v\n--- stdout ---\n%s", err, stdout)
		}

		var positiveLines []int
		for _, finding := range payload.Findings {
			if finding.Rule != ruleID {
				continue
			}
			// Finding paths are relative to the scan root (samplesDir).
			abs := finding.File
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(samplesDir, abs)
			}
			if abs == positiveFile {
				positiveLines = append(positiveLines, finding.Line)
			} else {
				t.Errorf("unexpected %s finding outside positive sample: %s:%d",
					ruleID, finding.File, finding.Line)
			}
		}
		if len(positiveLines) != 1 {
			t.Fatalf("expected exactly 1 %s finding in positive sample, got %d (findings=%+v)",
				ruleID, len(positiveLines), payload.Findings)
		}
		if positiveLines[0] != expectedPrintlnLine {
			t.Errorf("expected positive finding on line %d (println call), got line %d",
				expectedPrintlnLine, positiveLines[0])
		}
	})

	t.Run("type-aware rule fires only on positive sample", func(t *testing.T) {
		// Type-aware sample rule: declared NEEDS_RESOLVER, calls
		// resolver.isSuspendCall / isLambdaSuspend. The positive
		// sample has a `suspend` call inside a `() -> Unit` lambda;
		// the negative has the same call inside a `suspend () -> Unit`
		// lambda. The resolver must distinguish them — without it,
		// both fixtures look identical at the AST level.
		positiveSuspendFile, err := filepath.Abs(filepath.Join(
			samplesDir, "src", "main", "kotlin", "com", "example", "positive", "SuspendMisuse.kt"))
		if err != nil {
			t.Fatalf("absolutize positive suspend sample: %v", err)
		}

		stdout := runKrit(t, kritBin, repoRoot,
			"--custom-rule-jars", jarPath,
			"--daemon",
			"-f", "json",
			"--no-cache",
			"--experimental",
			"-q",
			samplesDir,
		)

		var payload struct {
			Findings []struct {
				File string `json:"file"`
				Line int    `json:"line"`
				Rule string `json:"rule"`
			} `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("invalid JSON output: %v\n--- stdout ---\n%s", err, stdout)
		}

		var suspendLines []int
		for _, finding := range payload.Findings {
			if finding.Rule != suspendRuleID {
				continue
			}
			// Finding paths are relative to the scan root (samplesDir).
			abs := finding.File
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(samplesDir, abs)
			}
			if abs == positiveSuspendFile {
				suspendLines = append(suspendLines, finding.Line)
			} else {
				t.Errorf("unexpected %s finding outside positive sample: %s:%d",
					suspendRuleID, finding.File, finding.Line)
			}
		}
		if len(suspendLines) != 1 {
			t.Fatalf("expected exactly 1 %s finding in positive sample, got %d (findings=%+v)",
				suspendRuleID, len(suspendLines), payload.Findings)
		}
		if suspendLines[0] != expectedSuspendCallLine {
			t.Errorf("expected positive finding on line %d (suspend call), got line %d",
				expectedSuspendCallLine, suspendLines[0])
		}
	})

	t.Run("structured resolver rules fire only on their positive lines", func(t *testing.T) {
		// #2143: the sample rules for subtype checks, annotations on a
		// resolved library target, and banned types through a typealias,
		// a star import and a type argument. Each must report exactly the
		// listed lines of its positive sample and nothing in the negative
		// samples (TidyScreen, Unrelated, ModernCalls, AllowedTypes).
		stdout := runKrit(t, kritBin, repoRoot,
			"--custom-rule-jars", jarPath,
			"--daemon",
			"-f", "json",
			"--no-cache",
			"--experimental",
			"-q",
			samplesDir,
		)
		var payload struct {
			Findings []struct {
				File    string `json:"file"`
				Line    int    `json:"line"`
				Rule    string `json:"rule"`
				Message string `json:"message"`
			} `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("invalid JSON output: %v\n--- stdout ---\n%s", err, stdout)
		}
		positive := filepath.Join(samplesDir, "src", "main", "kotlin", "com", "example", "positive")
		want := map[string]string{
			"example.RequiredOverride": filepath.Join(positive, "LeakyScreen.kt") + ":7",
			"example.AnnotatedCall":    filepath.Join(positive, "LegacyCalls.kt") + ":8",
			"example.BannedType": strings.Join([]string{
				filepath.Join(positive, "BannedTypes.kt") + ":8",
				filepath.Join(positive, "BannedTypes.kt") + ":10",
				filepath.Join(positive, "BannedTypes.kt") + ":12",
				filepath.Join(positive, "BannedTypes.kt") + ":14",
			}, ","),
		}
		got := map[string][]string{}
		for _, finding := range payload.Findings {
			if _, ok := want[finding.Rule]; !ok {
				continue
			}
			abs := finding.File
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(samplesDir, abs)
			}
			got[finding.Rule] = append(got[finding.Rule], fmt.Sprintf("%s:%d", abs, finding.Line))
		}
		for rule, lines := range want {
			sort.Slice(got[rule], func(i, j int) bool { return lineOrder(got[rule][i]) < lineOrder(got[rule][j]) })
			if strings.Join(got[rule], ",") != lines {
				t.Errorf("%s findings = %v, want %s (all findings=%+v)", rule, got[rule], lines, payload.Findings)
			}
		}
	})

	t.Run("one run writes plugin findings to every report", func(t *testing.T) {
		// #1634: the Gradle plugin's kritCheck passes one --report FORMAT=PATH
		// per enabled report, custom rules included, so a single analysis run
		// must carry the plugin findings into each file.
		reports := t.TempDir()
		jsonReport := filepath.Join(reports, "krit.json")
		sarifReport := filepath.Join(reports, "krit.sarif")
		// The same flags KritCheckTask passes with custom rule jars.
		runKrit(t, kritBin, repoRoot,
			"--custom-rule-jars", jarPath,
			"--daemon",
			"--no-cache",
			"-q",
			"--report", "json="+jsonReport,
			"--report", "sarif="+sarifReport,
			samplesDir,
		)

		var payload struct {
			Findings []struct {
				Line int    `json:"line"`
				Rule string `json:"rule"`
			} `json:"findings"`
		}
		data, err := os.ReadFile(jsonReport)
		if err != nil {
			t.Fatalf("read JSON report: %v", err)
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			t.Fatalf("invalid JSON report: %v\n%s", err, data)
		}
		var jsonLines []int
		for _, finding := range payload.Findings {
			if finding.Rule == ruleID {
				jsonLines = append(jsonLines, finding.Line)
			}
		}
		if len(jsonLines) != 1 || jsonLines[0] != expectedPrintlnLine {
			t.Fatalf("JSON report %s lines = %v, want [%d]", ruleID, jsonLines, expectedPrintlnLine)
		}

		var sarif struct {
			Runs []struct {
				Results []struct {
					RuleID    string `json:"ruleId"`
					Locations []struct {
						PhysicalLocation struct {
							Region struct {
								StartLine int `json:"startLine"`
							} `json:"region"`
						} `json:"physicalLocation"`
					} `json:"locations"`
				} `json:"results"`
			} `json:"runs"`
		}
		data, err = os.ReadFile(sarifReport)
		if err != nil {
			t.Fatalf("read SARIF report: %v", err)
		}
		if err := json.Unmarshal(data, &sarif); err != nil {
			t.Fatalf("invalid SARIF report: %v\n%s", err, data)
		}
		var sarifLines []int
		for _, run := range sarif.Runs {
			for _, result := range run.Results {
				// SARIF rule IDs are <ruleSet>/<rule>.
				if strings.HasSuffix(result.RuleID, "/"+ruleID) && len(result.Locations) > 0 {
					sarifLines = append(sarifLines, result.Locations[0].PhysicalLocation.Region.StartLine)
				}
			}
		}
		if len(sarifLines) != 1 || sarifLines[0] != expectedPrintlnLine {
			t.Fatalf("SARIF report %s lines = %v, want [%d]", ruleID, sarifLines, expectedPrintlnLine)
		}
	})

	t.Run("baseline captures and suppresses plugin findings", func(t *testing.T) {
		// Issue #307: plugin findings must participate in baselines —
		// write a baseline, then re-run with --baseline and confirm the
		// plugin finding is filtered out by the same BaselineID path
		// built-in findings travel through.
		baselineDir := t.TempDir()
		baselinePath := filepath.Join(baselineDir, "baseline.xml")

		runKrit(t, kritBin, repoRoot,
			"--create-baseline", baselinePath,
			"--custom-rule-jars", jarPath,
			"--daemon",
			"--no-cache",
			"-q",
			samplesDir,
		)

		data, err := os.ReadFile(baselinePath)
		if err != nil {
			t.Fatalf("read baseline %s: %v", baselinePath, err)
		}
		if !strings.Contains(string(data), ruleID) {
			t.Fatalf("baseline did not capture plugin rule %q; contents:\n%s",
				ruleID, string(data))
		}

		stdout := runKrit(t, kritBin, repoRoot,
			"--baseline", baselinePath,
			"--custom-rule-jars", jarPath,
			"--daemon",
			"-f", "json",
			"--no-cache",
			"-q",
			samplesDir,
		)

		var payload struct {
			Findings []struct {
				File string `json:"file"`
				Line int    `json:"line"`
				Rule string `json:"rule"`
			} `json:"findings"`
		}
		if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
			t.Fatalf("invalid JSON output: %v\n--- stdout ---\n%s", err, stdout)
		}
		for _, finding := range payload.Findings {
			if finding.Rule == ruleID {
				t.Fatalf("plugin finding %s:%d not suppressed by baseline; payload=%+v",
					finding.File, finding.Line, payload.Findings)
			}
		}
	})

	t.Run("warm run serves custom findings from the findings bundle", func(t *testing.T) {
		// #2141: a run that loads a rule jar keeps the findings bundle. An
		// unchanged warm run is served from it with the same findings; a
		// changed jar or plugin rule config misses.
		project := t.TempDir()
		copyTree(t, samplesDir, project)
		t.Setenv("KRIT_STATE_DIR", t.TempDir())
		jar := filepath.Join(t.TempDir(), "rules.jar")
		copyFile(t, jarPath, jar)
		cfg := filepath.Join(project, "krit.yml")
		writeFile(t, cfg, "pluginRules: {}\n")
		scan := func() (findings []string, served bool) {
			t.Helper()
			stdout := runKrit(t, kritBin, repoRoot,
				"--custom-rule-jars", jar,
				"--daemon",
				"--config", cfg,
				"-f", "json",
				"--perf",
				"-q",
				project,
			)
			return customRuleFindings(t, stdout), bundleServed(t, stdout)
		}

		cold, served := scan()
		if served {
			t.Fatal("cold run was served from the findings bundle")
		}
		if len(cold) == 0 {
			t.Fatalf("cold run reported no %s finding", ruleID)
		}
		warm, served := scan()
		if !served {
			t.Fatal("unchanged warm run was not served from the findings bundle")
		}
		if strings.Join(warm, "\n") != strings.Join(cold, "\n") {
			t.Fatalf("warm findings %v differ from cold %v", warm, cold)
		}

		touchJar(t, jar)
		if got, served := scan(); served || strings.Join(got, "\n") != strings.Join(cold, "\n") {
			t.Fatalf("after a jar edit: served=%v findings=%v, want a miss with %v", served, got, cold)
		}

		writeFile(t, cfg, "pluginRules:\n  "+ruleID+":\n    active: false\n")
		got, served := scan()
		if served || len(got) != 0 {
			t.Fatalf("after deactivating %s: served=%v findings=%v, want a miss without it", ruleID, served, got)
		}
	})

	t.Run("live krit serve loads a rule jar rebuilt at the same path", func(t *testing.T) {
		// #2236: krit serve keeps one krit-fir JVM across scans. A jar rebuilt in place with a new rule
		// must run that rule on the next scan, not the classes the JVM loaded first.
		project := t.TempDir()
		copyTree(t, samplesDir, project)
		jar := filepath.Join(t.TempDir(), "rules.jar")
		writeJarWithoutRule(t, jarPath, jar, "SuspendInNonSuspendLambdaRule")
		socket := startKritServe(t, kritBin, project)
		scan := func(extra ...string) (println, suspend int) {
			t.Helper()
			args := append([]string{
				"--daemon-socket", socket,
				"--custom-rule-jars", jar,
				"-f", "json",
				"--perf",
				"--experimental",
				"-q",
			}, extra...)
			stdout, stderr := runKritOutput(t, kritBin, repoRoot, append(args, project)...)
			if !strings.Contains(stderr, kritDaemonServedMarker) {
				t.Fatalf("the scan was not served by krit serve; stderr:\n%s", stderr)
			}
			return countRuleFindings(t, stdout, ruleID), countRuleFindings(t, stdout, suspendRuleID)
		}

		if p, s := scan(); p != 1 || s != 0 {
			t.Fatalf("first jar: %s=%d %s=%d, want 1 and 0", ruleID, p, suspendRuleID, s)
		}
		copyFile(t, jarPath, jar)
		if p, s := scan(); p != 1 || s != 1 {
			t.Fatalf("jar rebuilt with %s: %s=%d %s=%d, want 1 and 1", suspendRuleID, ruleID, p, suspendRuleID, s)
		}
		writeJarWithoutRule(t, jarPath, jar, "SuspendInNonSuspendLambdaRule")
		// This jar has the first one's bytes, so --no-cache keeps the first scan's findings bundle from serving it:
		// the rules must reload in the running daemon.
		if p, s := scan("--no-cache"); p != 1 || s != 0 {
			t.Fatalf("jar rebuilt without %s: %s=%d %s=%d, want 1 and 0", suspendRuleID, ruleID, p, suspendRuleID, s)
		}
	})
}

// kritDaemonServedMarker is scan.DaemonServedPerfMarker, printed under --perf when krit serve ran the scan.
const kritDaemonServedMarker = "perf: served by krit daemon"

// startKritServe starts krit serve for root on a private socket and state directory, and stops it when t ends.
func startKritServe(t *testing.T, bin, root string) string {
	t.Helper()
	// macOS caps a unix socket path at 104 bytes, which t.TempDir() can pass.
	socketDir, err := os.MkdirTemp("/tmp", "krit-ext-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(socketDir) })
	socket := filepath.Join(socketDir, "d.sock")
	cmd := exec.Command(bin, "serve", "--root", root, "--socket", socket, "--idle-timeout", "10m")
	cmd.Env = append(os.Environ(), "KRIT_STATE_DIR="+t.TempDir())
	// exec copies output into log on its own goroutine, so reads lock it too.
	log := &lockedBuffer{}
	cmd.Stdout = log
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		t.Fatalf("start krit serve: %v", err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	t.Cleanup(func() {
		_ = exec.Command(bin, "serve", "--root", root, "--socket", socket, "--stop").Run()
		select {
		case <-exited:
		case <-time.After(30 * time.Second):
			_ = cmd.Process.Kill()
			<-exited
		}
		if t.Failed() {
			t.Logf("krit serve log:\n%s", log.String())
		}
	})
	for deadline := time.Now().Add(30 * time.Second); !daemon.Available(socket); {
		select {
		case <-exited:
			t.Fatalf("krit serve exited before it listened:\n%s", log.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("krit serve did not listen on %s:\n%s", socket, log.String())
		}
		time.Sleep(50 * time.Millisecond)
	}
	return socket
}

// writeJarWithoutRule copies the rule jar src to dst without the rule class named rule in its service file, so
// krit-fir loads every rule but that one.
func writeJarWithoutRule(t *testing.T, src, dst, rule string) {
	t.Helper()
	r, err := zip.OpenReader(src)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	dropped := false
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			// As in touchJar: Copy refuses a directory entry that records a size.
			if _, err := w.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Store, Modified: f.Modified}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if f.Name != "META-INF/services/dev.jasonpearson.krit.api.KritRule" {
			if err := w.Copy(f); err != nil {
				t.Fatal(err)
			}
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		var kept []string
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasSuffix(strings.TrimSpace(line), "."+rule) {
				dropped = true
				continue
			}
			kept = append(kept, line)
		}
		out, err := w.Create(f.Name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = out.Write([]byte(strings.Join(kept, "\n")))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if !dropped {
		t.Fatalf("%s lists no rule %s", src, rule)
	}
	writeFile(t, dst, buf.String())
}

// lineOrder sorts "path:line" entries of one file by line number.
func lineOrder(entry string) int {
	i := strings.LastIndex(entry, ":")
	n := 0
	_, _ = fmt.Sscanf(entry[i+1:], "%d", &n)
	return n
}

// countRuleFindings counts the findings of rule in a JSON report.
func countRuleFindings(t *testing.T, stdout, rule string) int {
	t.Helper()
	var payload struct {
		Findings []struct {
			Rule string `json:"rule"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, stdout)
	}
	n := 0
	for _, f := range payload.Findings {
		if f.Rule == rule {
			n++
		}
	}
	return n
}

// locateLocalKritRuleApi returns the version under
// ~/.m2/repository/dev/jasonpearson/krit/krit-rule-api/<v>/ when a jar
// exists there. Mirrors KritCustomRulePluginFunctionalTest's staged-jar
// probe so this test skips on the same condition.
func locateLocalKritRuleApi() (string, bool) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", false
	}
	dir := filepath.Join(home, ".m2", "repository", "dev", "jasonpearson", "krit", "krit-rule-api")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		v := e.Name()
		jar := filepath.Join(dir, v, "krit-rule-api-"+v+".jar")
		if info, err := os.Stat(jar); err == nil && !info.IsDir() {
			return v, true
		}
	}
	return "", false
}

// repoRoot resolves the repo root from the test source file location.
// `runtime.Caller` is more portable than shelling to `git rev-parse` and
// lets the test run from vendored checkouts that don't ship .git.
func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func buildKritBinary(t *testing.T, repoRoot string) string {
	t.Helper()
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "krit")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, "./cmd/krit/")
	cmd.Dir = repoRoot
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("build krit: %v\n%s", err, stderr.String())
	}
	return bin
}

func buildExampleRuleJar(t *testing.T, exampleDir, kritRuleApiVersion string) string {
	t.Helper()
	gradlew := filepath.Join(exampleDir, "gradlew")
	if runtime.GOOS == "windows" {
		gradlew = filepath.Join(exampleDir, "gradlew.bat")
	}

	cmd := exec.Command(gradlew,
		"--no-daemon",
		"--quiet",
		"-PkritVersion="+kritRuleApiVersion,
		"kritRuleJar",
	)
	cmd.Dir = exampleDir
	// Capture Gradle output and only surface it on failure to keep
	// `go test -v` logs readable on the green path.
	var combined bytes.Buffer
	cmd.Stdout = &combined
	cmd.Stderr = &combined
	start := time.Now()
	if err := cmd.Run(); err != nil {
		t.Fatalf("gradlew kritRuleJar (after %s): %v\n%s",
			time.Since(start), err, combined.String())
	}

	libsDir := filepath.Join(exampleDir, "build", "libs")
	entries, err := os.ReadDir(libsDir)
	if err != nil {
		t.Fatalf("read %s: %v", libsDir, err)
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), "krit-rules.jar") {
			return filepath.Join(libsDir, e.Name())
		}
	}
	t.Fatalf("no *-krit-rules.jar produced under %s; have: %v", libsDir, entries)
	return ""
}

func runKrit(t *testing.T, bin, repoRoot string, args ...string) string {
	t.Helper()
	stdout, _ := runKritOutput(t, bin, repoRoot, args...)
	return stdout
}

// runKritOutput is runKrit, returning stderr too.
func runKritOutput(t *testing.T, bin, repoRoot string, args ...string) (stdout, stderrText string) {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"--no-fir"}, args...)...)
	cmd.Dir = repoRoot
	cmd.Env = os.Environ()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	// Always log stderr (even on success) when verbose — daemon-spawn
	// warnings emitted to stderr by krit are silently consumed by
	// `cmd.Output` and have hidden CI failures before. Log at the test
	// level so go test -v carries them into the run log.
	if stderr.Len() > 0 {
		t.Logf("krit %v stderr:\n%s", args, stderr.String())
	}
	if err != nil {
		var exitErr *exec.ExitError
		// Exit code 1 = findings present; surface stdout so the caller
		// can assert on the JSON.
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return string(out), stderr.String()
		}
		t.Fatalf("krit %v: %v\nstderr: %s\nstdout: %s",
			args, err, stderr.String(), string(out))
	}
	return string(out), stderr.String()
}

// customRuleFindings returns the ruleID findings of a JSON report as sorted "file:line" strings.
func customRuleFindings(t *testing.T, stdout string) []string {
	t.Helper()
	var payload struct {
		Findings []struct {
			File string `json:"file"`
			Line int    `json:"line"`
			Rule string `json:"rule"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, stdout)
	}
	var out []string
	for _, f := range payload.Findings {
		if f.Rule == ruleID {
			out = append(out, fmt.Sprintf("%s:%d", f.File, f.Line))
		}
	}
	sort.Strings(out)
	return out
}

// bundleServed reports whether a --perf JSON report's run was served from the findings bundle: the pre-parse
// shortcut's bundleOutcome or the post-index dispatchPath says so.
func bundleServed(t *testing.T, stdout string) bool {
	t.Helper()
	var out struct {
		PerfTiming any `json:"perfTiming"`
	}
	if err := json.Unmarshal([]byte(stdout), &out); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	served := false
	var walk func(any)
	walk = func(node any) {
		switch v := node.(type) {
		case map[string]any:
			name, _ := v["name"].(string)
			for _, key := range []string{"attributes", "details"} {
				if attrs, ok := v[key].(map[string]any); ok {
					if name == "bundleOutcome" && attrs["outcome"] == "hit" || name == "dispatchPath" && attrs["path"] == "cacheHitFullBundle" {
						served = true
					}
				}
			}
			for _, child := range v {
				walk(child)
			}
		case []any:
			for _, child := range v {
				walk(child)
			}
		}
	}
	walk(out.PerfTiming)
	return served
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		copyFile(t, path, filepath.Join(dst, rel))
		return nil
	})
	if err != nil {
		t.Fatalf("copy %s: %v", src, err)
	}
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dst, string(data))
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// touchJar rewrites the jar with one more entry, so its bytes change and its rules do not.
func touchJar(t *testing.T, path string) {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			// A directory entry may record the size of an empty deflate stream, which Copy refuses to write.
			if _, err := w.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Store, Modified: f.Modified}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := w.Copy(f); err != nil {
			t.Fatal(err)
		}
	}
	_ = r.Close()
	extra, err := w.Create("META-INF/touched.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = extra.Write([]byte("touched"))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, buf.String())
}

// lockedBuffer is a bytes.Buffer safe for one writer goroutine and concurrent readers.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
