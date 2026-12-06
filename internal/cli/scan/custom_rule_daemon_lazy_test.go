package scan

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/perf"
)

// stubInvokeCustomRuleDaemon counts custom-rule daemon starts and fails each one.
func stubInvokeCustomRuleDaemon(t *testing.T) *int {
	t.Helper()
	starts := new(int)
	prev := invokeCustomRuleDaemon
	invokeCustomRuleDaemon = func([]string, []string, bool, ...oracle.DaemonOption) (*oracle.Daemon, error) {
		*starts++
		return nil, errors.New("no JVM in this test")
	}
	t.Cleanup(func() { invokeCustomRuleDaemon = prev })
	prevEnsure := ensureCustomRuleJar
	ensureCustomRuleJar = func(context.Context, []string, bool) (string, error) { return "", nil }
	t.Cleanup(func() { ensureCustomRuleJar = prevEnsure })
	return starts
}

// The krit-fir jar is installed before the pipeline, so the run fingerprint never pins a jar that a lazy start
// downloads later (#2236).
func TestCustomRuleStarterInstallsTheJarFirst(t *testing.T) {
	stubInvokeCustomRuleDaemon(t)
	installs := 0
	ensureCustomRuleJar = func(context.Context, []string, bool) (string, error) { installs++; return "", nil }
	if start := customRuleRunner(t, "rules.jar").customRuleDaemonStarter(); start == nil {
		t.Fatal("no starter for a scan with custom rule jars")
	}
	if installs != 1 {
		t.Fatalf("krit-fir jar installs = %d before the pipeline, want 1", installs)
	}
}

func customRuleRunner(t *testing.T, jars string) *runner {
	t.Helper()
	root := t.TempDir()
	writeEmptyFiles(t, root, "src/main/kotlin/A.kt")
	f := freshScanFlags(t)
	*f.CustomRuleJars = jars
	*f.NoTypeOracle = true
	*f.NoCache = true
	return &runner{
		f: f, paths: []string{root}, files: []string{filepath.Join(root, "src/main/kotlin/A.kt")},
		tracker: perf.New(false), sess: &Session{},
	}
}

// The CLI starts the custom-rule daemon only when the pipeline runs the custom rules, so a findings bundle hit
// connects to no krit-fir (#2236).
func TestCustomRuleDaemonStartsOnlyWhenThePipelineAsks(t *testing.T) {
	starts := stubInvokeCustomRuleDaemon(t)
	r := customRuleRunner(t, filepath.Join(t.TempDir(), "rules.jar"))
	if code, err := r.runOracleIndex(); err != nil || code != 0 {
		t.Fatalf("runOracleIndex = %d, %v", code, err)
	}
	if *starts != 0 || r.sess.OracleDaemon != nil {
		t.Fatalf("runOracleIndex started the custom-rule daemon (%d starts)", *starts)
	}
	start := r.projectInput().Host.StartCustomRuleDaemon
	if start == nil {
		t.Fatal("a scan with custom jars and a .kt file must give the pipeline a custom-rule daemon starter")
	}
	if *starts != 0 {
		t.Fatalf("building the pipeline input started the daemon (%d starts)", *starts)
	}
	if _, err := start(); err == nil || *starts != 1 {
		t.Fatalf("start() = %v after %d starts, want the start error after one", err, *starts)
	}
}

func TestCustomRuleDaemonStarterNilWithoutCustomRules(t *testing.T) {
	stubInvokeCustomRuleDaemon(t)
	if start := customRuleRunner(t, "").customRuleDaemonStarter(); start != nil {
		t.Fatal("a scan without custom jars needs no custom-rule daemon starter")
	}
	r := customRuleRunner(t, "rules.jar")
	r.sess.OracleDaemon = &oracle.Daemon{}
	if start := r.customRuleDaemonStarter(); start != nil {
		t.Fatal("a scan with a running daemon needs no custom-rule daemon starter")
	}
}

// Under a persistent Bazel worker (oracle.CustomRuleDaemonPoolEnv) the custom rules run in the pool slot's daemon,
// and only there (#2140).
func TestCustomRuleDaemonUsesThePoolSlotWhenSet(t *testing.T) {
	starts := stubInvokeCustomRuleDaemon(t)
	var pools []string
	prev := invokePooledCustomRuleDaemon
	invokePooledCustomRuleDaemon = func(pool string, _ []string, _ []string, _ bool, _ ...oracle.DaemonOption) (*oracle.Daemon, error) {
		pools = append(pools, pool)
		return nil, errors.New("no JVM in this test")
	}
	t.Cleanup(func() { invokePooledCustomRuleDaemon = prev })

	t.Setenv(oracle.CustomRuleDaemonPoolEnv, "bazel-worker")
	if _, err := customRuleRunner(t, "rules.jar").customRuleDaemonStarter()(); err == nil {
		t.Fatal("want the stub's error")
	}
	if len(pools) != 1 || pools[0] != "bazel-worker" || *starts != 0 {
		t.Fatalf("pooled starts %v, own starts %d; want one pooled start in slot bazel-worker", pools, *starts)
	}

	t.Setenv(oracle.CustomRuleDaemonPoolEnv, "")
	if _, err := customRuleRunner(t, "rules.jar").customRuleDaemonStarter()(); err == nil {
		t.Fatal("want the stub's error")
	}
	if len(pools) != 1 || *starts != 1 {
		t.Fatalf("without a slot: pooled starts %v, own starts %d; want one own start", pools, *starts)
	}
}
