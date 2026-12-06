package bazelworker

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/oracle"
	"github.com/kaeawc/krit/internal/procstart"
)

// fakeScan records each scan and exits with the code its first argument names.
type fakeScan struct {
	mu     sync.Mutex
	states []string
	args   [][]string
}

func (f *fakeScan) run(args []string, _ string, env []string) (int, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.args = append(f.args, args)
	for _, kv := range env {
		if state, ok := strings.CutPrefix(kv, "KRIT_STATE_DIR="); ok {
			if _, err := os.Stat(state); err != nil {
				return 2, "state dir missing during the scan"
			}
			f.states = append(f.states, state)
		}
	}
	for _, a := range args {
		switch a {
		case "findings":
			return 1, "1 finding\n"
		case "crash":
			return 2, "internal error\n"
		}
	}
	return 0, "clean\n"
}

func requests(t *testing.T, reqs ...WorkRequest) io.Reader {
	t.Helper()
	var buf bytes.Buffer
	for _, r := range reqs {
		if err := json.NewEncoder(&buf).Encode(r); err != nil {
			t.Fatal(err)
		}
	}
	return &buf
}

func responses(t *testing.T, out *bytes.Buffer) map[int]WorkResponse {
	t.Helper()
	got := map[int]WorkResponse{}
	dec := json.NewDecoder(out)
	for dec.More() {
		var r WorkResponse
		if err := dec.Decode(&r); err != nil {
			t.Fatal(err)
		}
		got[r.RequestID] = r
	}
	return got
}

func TestServeWritesStatusAndIsolatesState(t *testing.T) {
	dir := t.TempDir()
	clean := filepath.Join(dir, "clean.status")
	findings := filepath.Join(dir, "findings.status")
	scan := &fakeScan{}
	var out, logs bytes.Buffer
	code := serve(requests(t,
		WorkRequest{RequestID: 1, Arguments: []string{"--status-file", clean, "--", "a.kt"}},
		WorkRequest{RequestID: 2, Arguments: []string{"--status-file=" + findings, "findings"}},
		WorkRequest{RequestID: 3, Arguments: []string{"--status-file", filepath.Join(dir, "x"), "crash"}},
		WorkRequest{RequestID: 4, Arguments: []string{"no-status"}},
	), &out, &logs, scan.run)
	if code != 0 {
		t.Fatalf("serve = %d, logs %s", code, logs.String())
	}
	got := responses(t, &out)
	if len(got) != 4 {
		t.Fatalf("responses: %+v", got)
	}
	if got[1].ExitCode != 0 || got[2].ExitCode != 0 {
		t.Fatalf("clean and findings requests must succeed: %+v", got)
	}
	if got[3].ExitCode != 2 || !strings.Contains(got[3].Output, "internal error") {
		t.Fatalf("a krit failure must fail the request: %+v", got[3])
	}
	if got[4].ExitCode != 2 || !strings.Contains(got[4].Output, "--status-file") {
		t.Fatalf("a request without --status-file must fail: %+v", got[4])
	}
	for path, want := range map[string]string{clean: "0\n", findings: "1\n"} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q, %v; want %q", path, data, err, want)
		}
	}
	// Every request had a state directory of its own, gone afterwards.
	sort.Strings(scan.states)
	for i, state := range scan.states {
		if i > 0 && state == scan.states[i-1] {
			t.Fatalf("two requests shared state dir %s", state)
		}
		if _, err := os.Stat(state); !os.IsNotExist(err) {
			t.Fatalf("state dir %s outlived its request", state)
		}
	}
	// A persistent worker keeps the krit-fir daemon between requests.
	for _, args := range scan.args {
		for _, a := range args {
			if a == "--no-fir-daemon" {
				t.Fatalf("persistent request ran with --no-fir-daemon: %v", args)
			}
		}
	}
}

func TestServeSingleplexAnswersInOrder(t *testing.T) {
	dir := t.TempDir()
	scan := &fakeScan{}
	var out, logs bytes.Buffer
	serve(requests(t,
		WorkRequest{Arguments: []string{"--status-file", filepath.Join(dir, "a"), "a.kt"}},
		WorkRequest{Arguments: []string{"--status-file", filepath.Join(dir, "b"), "findings"}},
	), &out, &logs, scan.run)
	dec := json.NewDecoder(&out)
	for i := 0; i < 2; i++ {
		var r WorkResponse
		if err := dec.Decode(&r); err != nil || r.ExitCode != 0 || r.RequestID != 0 {
			t.Fatalf("response %d = %+v, %v", i, r, err)
		}
	}
}

func TestHandleSandboxDirStatus(t *testing.T) {
	sandbox := t.TempDir()
	s, err := newScratch()
	if err != nil {
		t.Fatal(err)
	}
	defer s.remove()
	scan := &fakeScan{}
	code, _ := handle([]string{"--status-file", "out/x.status", "a.kt"}, sandbox, s, true, scan.run)
	if code != 2 {
		// out/ does not exist in the sandbox: the write must fail the request.
		t.Fatalf("missing output dir: code %d", code)
	}
	if err := os.MkdirAll(filepath.Join(sandbox, "out"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code, out := handle([]string{"--status-file", "out/x.status", "a.kt"}, sandbox, s, true, scan.run); code != 0 {
		t.Fatalf("code %d: %s", code, out)
	}
	if data, err := os.ReadFile(filepath.Join(sandbox, "out", "x.status")); err != nil || string(data) != "0\n" {
		t.Fatalf("status in sandbox = %q, %v", data, err)
	}
}

func TestOneShotDisablesDaemon(t *testing.T) {
	s, err := newScratch()
	if err != nil {
		t.Fatal(err)
	}
	defer s.remove()
	scan := &fakeScan{}
	status := filepath.Join(t.TempDir(), "s")
	if code, out := handle([]string{"--status-file", status, "a.kt"}, "", s, false, scan.run); code != 0 {
		t.Fatalf("code %d: %s", code, out)
	}
	if len(scan.args) != 1 || scan.args[0][0] != "--no-fir-daemon" {
		t.Fatalf("one-shot args = %v, want --no-fir-daemon first", scan.args)
	}
}

func TestExpandFlagfiles(t *testing.T) {
	file := filepath.Join(t.TempDir(), "params")
	if err := os.WriteFile(file, []byte("--status-file\nout/s\n--\na b.kt\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := expandFlagfiles([]string{"--x", "@" + file, "@@literal"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--x", "--status-file", "out/s", "--", "a b.kt", "@literal"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q, want %q", got, want)
	}
	if _, err := expandFlagfiles([]string{"@" + file + ".missing"}); err == nil {
		t.Fatal("a missing flagfile must be an error")
	}
}

func TestScanEnvPointsStateIntoScratch(t *testing.T) {
	t.Setenv("JAVA_HOME", "rel/jdk")
	t.Setenv("KRIT_FIR_JAR", "rel/krit-fir.jar")
	t.Setenv("KRIT_STATE_DIR", "/elsewhere")
	t.Setenv(firchecks.FirDaemonPoolEnv, "gradle-0")
	t.Setenv(oracle.CustomRuleDaemonPoolEnv, "elsewhere")
	t.Setenv("KRIT_DAEMON_REGISTRY_DIR", "/shared/registry")
	s, err := newScratch()
	if err != nil {
		t.Fatal(err)
	}
	defer s.remove()
	env := scanEnv(t, s, true)
	// The worker's actions share one custom-rule host (#2140).
	if env[oracle.CustomRuleDaemonPoolEnv] != "bazel-worker" {
		t.Fatalf("%s = %q, want the worker's slot", oracle.CustomRuleDaemonPoolEnv, env[oracle.CustomRuleDaemonPoolEnv])
	}
	if env["KRIT_STATE_DIR"] != "/state" || env["KRIT_FIR_INCREMENTAL"] != "0" || env["KRIT_NO_JAR_DOWNLOAD"] != "1" ||
		env["KRIT_DAEMON_PARENT_PID"] != strconv.Itoa(os.Getpid()) {
		t.Fatalf("env = %v", env)
	}
	// One pool slot of the worker's own: one JVM serves every target (#1666).
	if _, ok := env["KRIT_DAEMON_REGISTRY_DIR"]; ok {
		t.Fatal("KRIT_DAEMON_REGISTRY_DIR reached the scan: workers would share a daemon registry")
	}
	if env[firchecks.FirDaemonPoolEnv] != "bazel-worker" {
		t.Fatalf("%s = %q, want the worker's slot", firchecks.FirDaemonPoolEnv, env[firchecks.FirDaemonPoolEnv])
	}
	for _, name := range []string{"HOME", "TMPDIR", "KRIT_HOME"} {
		if !strings.HasPrefix(env[name], s.dir) {
			t.Fatalf("%s = %q, want it under %s", name, env[name], s.dir)
		}
	}
	if !filepath.IsAbs(env["JAVA_HOME"]) || !filepath.IsAbs(env["KRIT_FIR_JAR"]) {
		t.Fatalf("JAVA_HOME/KRIT_FIR_JAR must be absolute: %q %q", env["JAVA_HOME"], env["KRIT_FIR_JAR"])
	}
}

// Without a persistent worker each action keeps a custom-rule host of its own, and an inherited slot is dropped.
func TestOneShotScanEnvHasNoCustomRulePool(t *testing.T) {
	t.Setenv(oracle.CustomRuleDaemonPoolEnv, "elsewhere")
	s, err := newScratch()
	if err != nil {
		t.Fatal(err)
	}
	defer s.remove()
	if value, ok := scanEnv(t, s, false)[oracle.CustomRuleDaemonPoolEnv]; ok {
		t.Fatalf("%s = %q reached a one-shot scan", oracle.CustomRuleDaemonPoolEnv, value)
	}
}

func scanEnv(t *testing.T, s *scratch, persistent bool) map[string]string {
	t.Helper()
	env := map[string]string{}
	for _, kv := range s.env("/state", persistent) {
		name, value, _ := strings.Cut(kv, "=")
		if _, dup := env[name]; dup {
			t.Fatalf("%s set twice", name)
		}
		env[name] = value
	}
	return env
}

// daemonProc is a process that stands in for a krit-fir daemon. It is reaped as soon as it exits, so a stopped one
// is gone at once instead of lingering as a zombie the registry's stop would wait on.
type daemonProc struct {
	pid  int
	done chan struct{}
}

func (p *daemonProc) alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// waitStopped fails the test unless the process exits soon.
func (p *daemonProc) waitStopped(t *testing.T, what string) {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatalf("%s (PID %d) was not stopped", what, p.pid)
	}
}

func sleeper(t *testing.T) *daemonProc {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Skipf("sleep: %v", err)
	}
	p := &daemonProc{pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() { _ = cmd.Wait(); close(p.done) }()
	t.Cleanup(func() { _ = cmd.Process.Kill(); <-p.done })
	return p
}

// workerScratch is a scratch whose registry the registry's stop functions read, as serve arranges.
func workerScratch(t *testing.T) *scratch {
	t.Helper()
	s, err := newScratch()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.remove)
	if err := os.MkdirAll(s.registry(), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv(registryDirEnv, s.registry())
	return s
}

// registerDaemon publishes pid under name the way its registry does: PID, port and the identity record holding the
// process's start time (firchecks' .aot for a .krit-fir name, oracle's .meta otherwise). startTime "" records the
// live one.
func registerDaemon(t *testing.T, s *scratch, name string, pid int, startTime ...string) {
	t.Helper()
	dir := s.registry()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	started := procstart.Of(pid)
	if len(startTime) > 0 {
		started = startTime[0]
	}
	meta, _ := json.Marshal(map[string]any{"pid": pid, "startTime": started})
	metaFile := name + ".meta"
	if strings.HasSuffix(name, ".krit-fir") {
		metaFile = name + ".aot"
	}
	for file, data := range map[string]string{
		name + ".pid": strconv.Itoa(pid) + "\n", name + ".port": "40000\n", metaFile: string(meta),
	} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func registered(s *scratch, name string) bool {
	_, err := os.Stat(filepath.Join(s.registry(), name+".pid"))
	return err == nil
}

func TestKeepNewestDaemonBoundsTheWorkerToOneJVM(t *testing.T) {
	s := workerScratch(t)
	old := sleeper(t)
	registerDaemon(t, s, "check-old.krit-fir", old.pid)

	// A request that reused the daemon stops nothing.
	before := s.daemons(checkDaemons)
	s.keepNewestDaemon(checkDaemons, before, io.Discard)
	if !old.alive() {
		t.Fatal("a reused daemon was stopped")
	}

	// A request that started some other daemon (a type oracle) keeps the
	// warm check JVM: only check daemons are bounded.
	before = s.daemons(checkDaemons)
	types := sleeper(t)
	registerDaemon(t, s, "types-abc", types.pid)
	s.keepNewestDaemon(checkDaemons, before, io.Discard)
	if !old.alive() {
		t.Fatal("a new non-check daemon stopped the warm check JVM")
	}
	if !types.alive() {
		t.Fatal("the non-check daemon was stopped")
	}

	// A request that started a daemon for another target stops the old one
	// and removes its record.
	before = s.daemons(checkDaemons)
	newer := sleeper(t)
	registerDaemon(t, s, "check-new.krit-fir", newer.pid)
	s.keepNewestDaemon(checkDaemons, before, io.Discard)
	old.waitStopped(t, "the old check daemon")
	if registered(s, "check-old.krit-fir") {
		t.Fatal("the retired daemon's record was kept")
	}
	if !newer.alive() {
		t.Fatal("the newest daemon was stopped")
	}

	// A daemon restarted under an existing key (same PID file, new PID)
	// counts as new too: the other daemon is stopped, the restarted one kept.
	other := sleeper(t)
	registerDaemon(t, s, "check-other.krit-fir", other.pid)
	before = s.daemons(checkDaemons)
	restarted := sleeper(t)
	registerDaemon(t, s, "check-new.krit-fir", restarted.pid)
	s.keepNewestDaemon(checkDaemons, before, io.Discard)
	other.waitStopped(t, "the other check daemon")
	if !restarted.alive() {
		t.Fatal("the restarted daemon was stopped")
	}
}

// The custom-rule host is bounded like the check daemon, and on its own: starting one never stops the warm check
// JVM, and a new host (other Kotlin settings, say) stops the older host and removes its record.
func TestKeepNewestDaemonBoundsCustomRuleHosts(t *testing.T) {
	s := workerScratch(t)
	check := sleeper(t)
	registerDaemon(t, s, "check-pool.krit-fir", check.pid)

	beforeChecks, beforeRules := s.daemons(checkDaemons), s.daemons(ruleDaemons)
	host := sleeper(t)
	hostName := oracle.CustomRuleDaemonPoolPrefix + "a@00000000"
	registerDaemon(t, s, hostName, host.pid)
	if started := s.keepNewestDaemon(checkDaemons, beforeChecks, io.Discard); started != nil {
		t.Fatalf("a custom-rule host counted as a check daemon: %v", started)
	}
	if started := s.keepNewestDaemon(ruleDaemons, beforeRules, io.Discard); len(started) != 1 || started[0] != host.pid {
		t.Fatalf("started = %v, want the host %d", started, host.pid)
	}
	if !check.alive() {
		t.Fatal("a new custom-rule host stopped the check JVM")
	}

	// A reused host is not reported as started.
	if started := s.keepNewestDaemon(ruleDaemons, s.daemons(ruleDaemons), io.Discard); started != nil {
		t.Fatalf("a reused host was reported as started: %v", started)
	}

	beforeRules = s.daemons(ruleDaemons)
	newer := sleeper(t)
	registerDaemon(t, s, oracle.CustomRuleDaemonPoolPrefix+"b@00000000", newer.pid)
	s.keepNewestDaemon(ruleDaemons, beforeRules, io.Discard)
	host.waitStopped(t, "the old host")
	if registered(s, hostName) {
		t.Fatal("the retired host's record was kept, so a later request would signal its PID again")
	}
	if !newer.alive() {
		t.Fatal("the newest host was stopped")
	}
	if !check.alive() {
		t.Fatal("replacing the host stopped the check JVM")
	}
}

// A record whose PID the OS has since given to another process (its start time differs from the recorded one) is
// removed without signalling that process, both when a host is retired and when the worker stops.
func TestStopNeverSignalsAReusedPID(t *testing.T) {
	s := workerScratch(t)
	hostName := oracle.CustomRuleDaemonPoolPrefix + "a@00000000"
	stranger := sleeper(t)
	registerDaemon(t, s, hostName, stranger.pid, "an earlier process")
	checkStranger := sleeper(t)
	registerDaemon(t, s, "check-old.krit-fir", checkStranger.pid, "an earlier process")

	beforeRules, beforeChecks := s.daemons(ruleDaemons), s.daemons(checkDaemons)
	newer := sleeper(t)
	registerDaemon(t, s, oracle.CustomRuleDaemonPoolPrefix+"b@00000000", newer.pid)
	newCheck := sleeper(t)
	registerDaemon(t, s, "check-new.krit-fir", newCheck.pid)
	s.keepNewestDaemon(ruleDaemons, beforeRules, io.Discard)
	s.keepNewestDaemon(checkDaemons, beforeChecks, io.Discard)
	if !stranger.alive() || !checkStranger.alive() {
		t.Fatal("a process that reused a retired daemon's PID was signalled")
	}
	if registered(s, hostName) || registered(s, "check-old.krit-fir") {
		t.Fatal("the stale records were kept")
	}

	// Shutdown: the same check for every record.
	reused := sleeper(t)
	registerDaemon(t, s, "types-abc", reused.pid, "an earlier process")
	s.stopDaemons(io.Discard)
	newer.waitStopped(t, "the current host")
	newCheck.waitStopped(t, "the current check daemon")
	if !reused.alive() {
		t.Fatal("stopDaemons signalled a reused PID")
	}
	if left, _ := filepath.Glob(filepath.Join(s.registry(), "*.pid")); len(left) != 0 {
		t.Fatalf("records left after stopDaemons: %v", left)
	}
}

// serve logs one line per custom-rule host a request starts, and none for a request that reuses it.
func TestServeLogsEachCustomRuleHostStart(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	host := sleeper(t)
	var registered bool
	scan := func(args []string, dir string, env []string) (int, string) {
		if !registered {
			registered = true
			for _, kv := range env {
				if home, ok := strings.CutPrefix(kv, "KRIT_HOME="); ok {
					daemons := filepath.Join(home, "cache", "daemons")
					_ = os.MkdirAll(daemons, 0o755)
					_ = os.WriteFile(filepath.Join(daemons, oracle.CustomRuleDaemonPoolPrefix+"a@00000000.pid"), []byte(strconv.Itoa(host.pid)+"\n"), 0o644)
				}
			}
		}
		return 0, ""
	}
	status := filepath.Join(t.TempDir(), "status")
	var in bytes.Buffer
	for id := 1; id <= 3; id++ {
		data, _ := json.Marshal(WorkRequest{Arguments: []string{"--status-file", status}, RequestID: id})
		in.Write(data)
	}
	var out, logs bytes.Buffer
	if code := serve(&in, &out, &logs, scan); code != 0 {
		t.Fatalf("serve = %d, logs: %s", code, logs.String())
	}
	if n := strings.Count(logs.String(), "started custom-rule host"); n != 1 {
		t.Fatalf("%d host start lines for three requests on one host, want 1: %s", n, logs.String())
	}
	if !strings.Contains(logs.String(), "started custom-rule host, krit-fir PID "+strconv.Itoa(host.pid)) {
		t.Fatalf("the log does not name the host's PID: %s", logs.String())
	}
	if n := strings.Count(logs.String(), "kept custom-rule host, krit-fir PID "+strconv.Itoa(host.pid)); n != 2 {
		t.Fatalf("%d kept-host lines for the two requests that reused the host, want 2: %s", n, logs.String())
	}
}

// orderedRequests hands serve one request per Read and runs onRead before each, so a test sees what serve did between
// writing a response and reading the next request.
type orderedRequests struct {
	reqs   [][]byte
	reads  int
	onRead func(read int)
}

func (r *orderedRequests) Read(p []byte) (int, error) {
	r.reads++
	r.onRead(r.reads)
	if len(r.reqs) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.reqs[0])
	r.reqs[0] = r.reqs[0][n:]
	if len(r.reqs[0]) == 0 {
		r.reqs = r.reqs[1:]
	}
	return n, nil
}

// responseWriter runs onWrite before each response serve writes.
type responseWriter struct{ onWrite func() }

func (w responseWriter) Write(p []byte) (int, error) {
	w.onWrite()
	return len(p), nil
}

// A request that starts a new custom-rule host gets its response before the superseded host is stopped, since
// stopping a JVM can take seconds, and the old host is stopped before the worker reads the next request.
func TestServeRepliesThenStopsSupersededHostThenReadsNext(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	old, newer := sleeper(t), sleeper(t)
	scans := 0
	scan := func(args []string, dir string, env []string) (int, string) {
		scans++
		for _, kv := range env {
			home, ok := strings.CutPrefix(kv, "KRIT_HOME=")
			if !ok {
				continue
			}
			s := &scratch{dir: filepath.Dir(home)}
			switch scans {
			case 1:
				registerDaemon(t, s, oracle.CustomRuleDaemonPoolPrefix+"a@00000000", old.pid)
			case 2:
				// Other Kotlin settings: another key, so the old host is superseded.
				registerDaemon(t, s, oracle.CustomRuleDaemonPoolPrefix+"b@00000000", newer.pid)
			}
		}
		return 0, ""
	}
	status := filepath.Join(t.TempDir(), "status")
	in := &orderedRequests{}
	for id := 1; id <= 2; id++ {
		data, _ := json.Marshal(WorkRequest{Arguments: []string{"--status-file", status}, RequestID: id})
		in.reqs = append(in.reqs, append(data, '\n'))
	}
	var events []string
	writes := 0
	out := responseWriter{onWrite: func() {
		writes++
		events = append(events, "reply "+strconv.Itoa(writes))
		if writes == 2 && !old.alive() {
			t.Error("the superseded host was stopped before the response was written")
		}
	}}
	in.onRead = func(read int) {
		events = append(events, "read "+strconv.Itoa(read))
		if read == 3 {
			// serve is blocked in this Read, so the host can only stop now if serve stopped it before reading.
			select {
			case <-old.done:
			case <-time.After(2 * time.Second):
				t.Error("the worker read the next request before stopping the superseded host")
			}
			if !newer.alive() {
				t.Error("the new host was stopped")
			}
		}
	}
	var logs bytes.Buffer
	if code := serve(in, out, &logs, scan); code != 0 {
		t.Fatalf("serve = %d, logs: %s", code, logs.String())
	}
	if want := "read 1,reply 1,read 2,reply 2,read 3"; strings.Join(events, ",") != want {
		t.Fatalf("events = %v, want %s", events, want)
	}
}
