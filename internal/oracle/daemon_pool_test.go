package oracle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kaeawc/krit/internal/gradlemodel"
)

// A pooled daemon's plugin batches carry the run's sources and classpath, so krit-fir retargets its session; a
// daemon of its own carries neither.
func TestPooledDaemonPluginBatchesCarryTheRunsCompile(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	var got []daemonRequest
	handler := func(req daemonRequest) string {
		got = append(got, req)
		return fmt.Sprintf(`{"id":%d,"result":{"findings":[]}}`, req.ID)
	}
	own := pipeDaemon(t, handler)
	if _, err := own.AnalyzePluginFiles("s", []PluginSourceFile{{Path: "A.kt"}}, 1); err != nil {
		t.Fatal(err)
	}
	pooled := pipeDaemon(t, handler)
	pooled.retargetTo([]string{"src"}, []string{"lib.jar"})
	if !pooled.Pooled() || own.Pooled() {
		t.Fatalf("Pooled() = %v (pooled) %v (own)", pooled.Pooled(), own.Pooled())
	}
	if _, err := pooled.AnalyzePluginFiles("s", []PluginSourceFile{{Path: "A.kt"}}, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := pooled.AnalyzePluginFile(nil, "A.kt", nil, nil, nil, nil, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("requests = %d, want 3", len(got))
	}
	if _, ok := got[0].Params["sourceDirs"]; ok {
		t.Errorf("an own daemon's batch carries sourceDirs: %v", got[0].Params)
	}
	for _, req := range got[1:] {
		if fmt.Sprint(req.Params["sourceDirs"]) != fmt.Sprint([]string{filepath.Join(dir, "src")}) ||
			fmt.Sprint(req.Params["classpath"]) != fmt.Sprint([]string{filepath.Join(dir, "lib.jar")}) {
			t.Errorf("%s params = %v, want the run's absolute sources and classpath", req.Method, req.Params)
		}
	}
}

// A run without a classpath sends none: krit-fir would keep the session's, so such a run gets a daemon of its own
// key (pooledDaemonKey's -nocp).
func TestPooledDaemonWithoutClasspathSendsNone(t *testing.T) {
	var got daemonRequest
	d := pipeDaemon(t, func(req daemonRequest) string {
		got = req
		return fmt.Sprintf(`{"id":%d,"result":{"findings":[]}}`, req.ID)
	})
	d.retargetTo([]string{"src"}, nil)
	if _, err := d.AnalyzePluginFiles("s", nil, 1); err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Params["classpath"]; ok {
		t.Errorf("params = %v, want no classpath", got.Params)
	}
}

func TestPooledDaemonKey(t *testing.T) {
	jar := filepath.Join(t.TempDir(), "krit-fir-1.2.3.jar")
	if err := os.WriteFile(jar, []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JAVA_HOME", "/jdk/a")
	base := pooledDaemonKey("bazel-worker", jar, daemonConfig{}, true)
	if !strings.HasPrefix(base, CustomRuleDaemonPoolPrefix) || strings.Contains(base, ".") {
		t.Fatalf("key %q: want the pool prefix and no dot (the PID file parser reads a dot as a slot)", base)
	}
	if hash, slot, ok := parseDaemonPIDFileName(daemonPIDFileName(base, 0)); !ok || hash != base || slot != 0 {
		t.Fatalf("PID file name of %q parses as %q slot %d ok=%v", base, hash, slot, ok)
	}
	if again := pooledDaemonKey("bazel-worker", jar, daemonConfig{}, true); again != base {
		t.Fatalf("key not stable: %q vs %q", base, again)
	}
	differs := map[string]string{
		"pool":        pooledDaemonKey("other", jar, daemonConfig{}, true),
		"kotlin":      pooledDaemonKey("bazel-worker", jar, daemonConfig{kotlin: gradlemodel.KotlinSettings{LanguageVersion: "2.0"}}, true),
		"noClasspath": pooledDaemonKey("bazel-worker", jar, daemonConfig{}, false),
	}
	t.Setenv("JAVA_HOME", "/jdk/b")
	differs["jdk"] = pooledDaemonKey("bazel-worker", jar, daemonConfig{}, true)
	t.Setenv("JAVA_HOME", "/jdk/a")
	if err := os.WriteFile(jar, []byte("v2, rebuilt"), 0o644); err != nil {
		t.Fatal(err)
	}
	differs["jarBytes"] = pooledDaemonKey("bazel-worker", jar, daemonConfig{}, true)
	for what, key := range differs {
		if key == base {
			t.Errorf("a different %s keeps the key %q", what, key)
		}
	}
}

// The slot's registered daemon is reused; without one a daemon is started under the pooled key. Either way it
// retargets to the run's compile.
func TestConnectOrStartPooledDaemon(t *testing.T) {
	t.Setenv("KRIT_DAEMON_REGISTRY_DIR", t.TempDir())
	jar := filepath.Join(t.TempDir(), "krit-fir.jar")
	if err := os.WriteFile(jar, []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	wantKey := pooledDaemonKey("bazel-worker", jar, daemonConfig{}, true)
	var connected, startedKey string
	connectPooledDaemon = func(hash string, sourceDirs []string, _ gradlemodel.KotlinSettings, _ bool, _ int) (*Daemon, error) {
		connected = hash
		return nil, errors.New("no existing daemon")
	}
	startPooledDaemon = func(_ string, _ []string, _ []string, _ bool, _ int, opts ...DaemonOption) (*Daemon, error) {
		startedKey = resolveDaemonOptions(opts).registryKey
		return &Daemon{}, nil
	}
	t.Cleanup(func() {
		connectPooledDaemon = connectExistingDaemonKey
		startPooledDaemon = StartDaemonWithPortSlot
	})
	d, err := ConnectOrStartPooledDaemon("bazel-worker", jar, []string{"a"}, []string{"a.jar"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if connected != wantKey || startedKey != wantKey {
		t.Fatalf("connect %q, start %q; want both %q", connected, startedKey, wantKey)
	}
	if !d.Pooled() || fmt.Sprint(d.sourceDirs) != "[a]" {
		t.Fatalf("started daemon: pooled=%v sourceDirs=%v", d.Pooled(), d.sourceDirs)
	}

	reused := &Daemon{shared: true}
	connectPooledDaemon = func(string, []string, gradlemodel.KotlinSettings, bool, int) (*Daemon, error) { return reused, nil }
	startPooledDaemon = func(string, []string, []string, bool, int, ...DaemonOption) (*Daemon, error) {
		t.Fatal("started a daemon although the slot has one")
		return nil, nil
	}
	d, err = ConnectOrStartPooledDaemon("bazel-worker", jar, []string{"b"}, []string{"a.jar"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if d != reused || !d.Pooled() || fmt.Sprint(d.sourceDirs) != "[b]" {
		t.Fatalf("reused daemon: %p pooled=%v sourceDirs=%v", d, d.Pooled(), d.sourceDirs)
	}
}
