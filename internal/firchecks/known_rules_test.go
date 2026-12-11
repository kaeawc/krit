package firchecks

import (
	"archive/zip"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/rules/api"
)

func TestKnownBadHostnameVerifier(t *testing.T) {
	if !IsKnownFIRRule("BadHostnameVerifier") {
		t.Fatal("BadHostnameVerifier must participate in FIR and degraded-mode fallback")
	}
}

func TestKnownUnnecessarySafeCall(t *testing.T) {
	if !IsKnownFIRRule("UnnecessarySafeCall") {
		t.Fatal("UnnecessarySafeCall must participate in FIR and degraded-mode fallback")
	}
}

func TestKnownFinallyExceptionRules(t *testing.T) {
	for _, ruleID := range []string{"TooGenericExceptionCaught", "ReturnFromFinally", "ThrowingExceptionFromFinally"} {
		t.Run(ruleID, func(t *testing.T) {
			if !IsKnownFIRRule(ruleID) {
				t.Fatal("rule must participate in FIR and degraded-mode fallback")
			}
		})
	}
}

func TestUnsafeCastKnownFIRRule(t *testing.T) {
	if !IsKnownFIRRule("UnsafeCast") {
		t.Fatal("UnsafeCast must participate in FIR and degraded-mode fallback")
	}
}

// TestKnownFIRRulesComeFromRegistry pins the derivation: every registry rule
// with FIRChecker is known, a rule without it is not, and the FIR-only list
// names only IDs that have no Go rule to carry the bit.
func TestKnownFIRRulesComeFromRegistry(t *testing.T) {
	registered := map[string]bool{}
	fir := 0
	for _, r := range api.Registry {
		registered[r.ID] = true
		if r.FIRChecker {
			fir++
		}
		if got := IsKnownFIRRule(r.ID); got != r.FIRChecker {
			t.Errorf("IsKnownFIRRule(%q) = %v; registry FIRChecker = %v", r.ID, got, r.FIRChecker)
		}
	}
	if fir == 0 {
		t.Fatal("no registered rule sets FIRChecker; the rules registry was not loaded")
	}
	for _, id := range firOnlyRules {
		if registered[id] {
			t.Errorf("%s has a Go rule; set FIRChecker on its registration and drop it from firOnlyRules", id)
		}
		if !IsKnownFIRRule(id) {
			t.Errorf("FIR-only rule %s is not known", id)
		}
	}
	if want := fir + len(firOnlyRules); len(knownFIRRules()) != want {
		t.Errorf("known FIR rules = %d; want %d", len(knownFIRRules()), want)
	}
}

func TestKnownFIRRulesMatchJar(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	jar := FindFirJar([]string{root})
	if jar == "" || !executableFirJar(jar) {
		t.Skip("krit-fir executable jar not found; run `cd tools/krit-fir && ./gradlew shadowJar`")
	}
	java, err := oracle.JavaPath()
	if err != nil {
		t.Skipf("java unavailable for krit-fir --list-rules: %v", err)
	}
	// Read stdout only: the JVM prints "Picked up JAVA_TOOL_OPTIONS" and
	// similar banners on stderr, and they are not rule IDs.
	cmd := exec.Command(java, "-jar", jar, "--list-rules")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("krit-fir --list-rules failed (%v): %s%s", err, out, stderr.String())
	}
	actual := map[string]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		if id := strings.TrimSpace(line); id != "" {
			actual[id] = true
		}
	}
	var onlyJar, onlyGo []string
	for id := range actual {
		if !IsKnownFIRRule(id) {
			onlyJar = append(onlyJar, id)
		}
	}
	for id := range knownFIRRules() {
		if !actual[id] {
			onlyGo = append(onlyGo, id)
		}
	}
	slices.Sort(onlyJar)
	slices.Sort(onlyGo)
	if len(actual) == 0 || len(onlyJar) != 0 || len(onlyGo) != 0 {
		t.Fatalf("FIR checker drift: only in jar (set FIRChecker on the Go registration): %v; only in Go (remove FIRChecker or add the checker): %v (jar returned %d IDs)", onlyJar, onlyGo, len(actual))
	}
}

func executableFirJar(path string) bool {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return false
	}
	defer zr.Close()
	for _, file := range zr.File {
		if file.Name != "META-INF/MANIFEST.MF" {
			continue
		}
		r, err := file.Open()
		if err != nil {
			return false
		}
		data, err := io.ReadAll(r)
		_ = r.Close()
		return err == nil && strings.Contains(string(data), "Main-Class: dev.jasonpearson.krit.fir.MainKt")
	}
	return false
}
