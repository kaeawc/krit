package oracle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

// The pooled host compiled against the classpath paths it was sent, and its compiler keeps a jar it read open by
// path: a run naming one of those paths with other bytes retires the host and starts a new one. Runs with new paths
// or another path set keep the host.
func TestPooledHostRetiredWhenALoadedJarIsRewritten(t *testing.T) {
	t.Setenv("KRIT_DAEMON_REGISTRY_DIR", t.TempDir())
	dir := t.TempDir()
	firJar := filepath.Join(dir, "krit-fir.jar")
	lib := filepath.Join(dir, "lib.jar")
	other := filepath.Join(dir, "other.jar")
	for path, data := range map[string]string{firJar: "fir", lib: "jar-one", other: "other"} {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	key := pooledDaemonKey("bazel-worker", firJar, daemonConfig{}, true)
	registry, err := daemonsDir()
	if err != nil {
		t.Fatal(err)
	}
	register := func(pid int) {
		t.Helper()
		// Only a PID file: a retired host's record is dropped without a port to prove it, so nothing is signalled.
		if err := os.WriteFile(filepath.Join(registry, daemonPIDFileName(key, 0)), []byte(fmt.Sprintf("%d\n", pid)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	host, replacement := os.Getpid(), os.Getppid()
	register(host)
	connectPooledDaemon = func(string, []string, gradlemodel.KotlinSettings, bool, int) (*Daemon, error) {
		return &Daemon{shared: true}, nil
	}
	starts := 0
	startPooledDaemon = func(string, []string, []string, bool, int, ...DaemonOption) (*Daemon, error) {
		starts++
		register(replacement)
		return &Daemon{}, nil
	}
	t.Cleanup(func() {
		connectPooledDaemon = connectExistingDaemonKey
		startPooledDaemon = StartDaemonWithPortSlot
	})
	run := func(classpath ...string) {
		t.Helper()
		if _, err := ConnectOrStartPooledDaemon("bazel-worker", firJar, []string{dir}, classpath, false); err != nil {
			t.Fatal(err)
		}
	}

	run(lib)
	run(lib, other)
	run(other)
	if starts != 0 {
		t.Fatalf("%d hosts started for runs that only added or dropped paths, want the host kept", starts)
	}
	if rec := readPooledJars(key, host); len(rec.Jars) != 2 {
		t.Fatalf("host record = %+v, want both paths it was sent", rec)
	}

	// Same path, same size, other bytes.
	if err := os.WriteFile(lib, []byte("jar-two"), 0o644); err != nil {
		t.Fatal(err)
	}
	run(other)
	if starts != 0 {
		t.Fatal("a run that does not name the rewritten jar retired the host")
	}
	run(lib)
	if starts != 1 {
		t.Fatalf("%d hosts started after a loaded jar was rewritten, want 1", starts)
	}
	if pid, _ := registeredDaemonPID(key, 0); pid != replacement {
		t.Fatalf("registry names PID %d, want the replacement %d", pid, replacement)
	}
	if rec := readPooledJars(key, replacement); len(rec.Jars) != 1 || rec.Jars[lib].Digest != stampJar(lib).Digest {
		t.Fatalf("replacement record = %+v, want the rewritten jar's content", rec)
	}
	run(lib, other)
	if starts != 1 {
		t.Fatal("the replacement host was retired although its jars did not change")
	}
}

// A stat older than the racy window stands in for the content, so a stable classpath is not read on every run.
func TestPooledHostJarStampTrustsAnOldStat(t *testing.T) {
	jar := filepath.Join(t.TempDir(), "lib.jar")
	if err := os.WriteFile(jar, []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	if fresh := stampJar(jar); fresh.Trusted || fresh.sameStat(jar) {
		t.Fatalf("a jar written just now has a trusted stat: %+v", fresh)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(jar, old, old); err != nil {
		t.Fatal(err)
	}
	stamp := stampJar(jar)
	if !stamp.Trusted || !stamp.sameStat(jar) {
		t.Fatalf("an hour-old jar's stat is not trusted: %+v", stamp)
	}
	if err := os.WriteFile(jar, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if stamp.sameStat(jar) {
		t.Fatal("a rewritten jar still matches its old stat")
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
