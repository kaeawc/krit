package oracle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/kaeawc/krit/internal/hashutil"
)

// CustomRuleDaemonPoolEnv names a pool slot whose krit-fir daemon custom rules share across krit runs (#2140).
// `krit bazel-worker` sets it, so every action a persistent worker serves runs its custom rules in one warm JVM
// instead of starting one per action. krit-fir keeps the rule jars it loaded, keyed on path and SHA-256, so a jar
// loads once per JVM while its bytes stay the same and reloads when they change; one JVM holds the jars of every
// target, and each request names the jars it runs. Each plugin request carries its scan's source roots and
// classpath, and krit-fir rebuilds its session when they differ, so a NEEDS_RESOLVER rule sees the current
// target's compile. The Kotlin settings, the JDK and the krit-fir jar stay in the pooled key, since krit-fir keeps
// the session's values for those when a request leaves them empty. A classpath jar the host was sent and that has
// since been rewritten at the same path retires the host (pooledHostJarsRewritten).
const CustomRuleDaemonPoolEnv = "KRIT_CUSTOM_RULE_DAEMON_POOL"

// CustomRuleDaemonPoolPrefix starts the registry key, and so the PID file name, of every pooled custom-rule daemon.
const CustomRuleDaemonPoolPrefix = "rules-pool-"

// CustomRuleDaemonPool returns the custom-rule pool slot, or "" when custom rules run in a daemon of their own.
func CustomRuleDaemonPool() string {
	return strings.TrimSpace(os.Getenv(CustomRuleDaemonPoolEnv))
}

// pooledDaemonKey is the registry key of the pool's daemon for a krit-fir jar, Kotlin settings, JDK and whether the
// scan has a classpath. A request with no classpath keeps the session's, so a daemon started with one never serves
// a scan without one. The key has no dot, which the PID file name parser reads as a slot separator.
func pooledDaemonKey(pool, jarPath string, cfg daemonConfig, hasClasspath bool) string {
	key := CustomRuleDaemonPoolPrefix + hashutil.HashHex([]byte(pool))[:16] + "-" + JarPathTag(jarPath)
	key += kotlinKeySuffix(cfg.kotlin)
	if home := strings.TrimSpace(os.Getenv("JAVA_HOME")); home != "" {
		key += "-jdk" + hashutil.HashHex([]byte(home))[:8]
	}
	if !hasClasspath {
		key += "-nocp"
	}
	return key + "@" + JarIdentity(jarPath)
}

// InvokePooledDaemonWithClasspath is InvokeDaemonWithClasspath for the daemon of pool slot pool: it reuses the
// slot's registered daemon, or starts and registers one. Release the result instead of closing it, so the JVM
// serves the next run.
func InvokePooledDaemonWithClasspath(pool string, scanPaths []string, classpath []string, verbose bool, opts ...DaemonOption) (*Daemon, error) {
	jarPath, err := EnsureJar(context.Background(), scanPaths, verbose)
	if err != nil {
		return nil, err
	}
	cfg := resolveDaemonOptions(opts)
	sourceDirs := FilterFIRSourceDirs(UnionSourceDirs(FindSourceDirs(scanPaths), cfg.extraSourceDirs))
	if !CompilesKotlinRoots(sourceDirs) {
		return nil, fmt.Errorf("no Kotlin source directories found")
	}
	return ConnectOrStartPooledDaemon(pool, jarPath, sourceDirs, classpath, verbose, append([]DaemonOption{WithBackend(BackendFIR)}, opts...)...)
}

// connectPooledDaemon and startPooledDaemon reach the registry and launch the JVM; tests replace them.
var (
	connectPooledDaemon = connectExistingDaemonKey
	startPooledDaemon   = StartDaemonWithPortSlot
)

// ConnectOrStartPooledDaemon connects to the daemon registered for pool slot pool (see pooledDaemonKey), else starts
// and registers one. Either way the result retargets krit-fir's session to sourceDirs and classpath on each plugin
// request. A busy or unregistrable daemon leaves this run a private one, which Release shuts down.
func ConnectOrStartPooledDaemon(pool, jarPath string, sourceDirs, classpath []string, verbose bool, opts ...DaemonOption) (*Daemon, error) {
	cfg := resolveDaemonOptions(opts)
	key := pooledDaemonKey(pool, jarPath, cfg, len(classpath) > 0)
	rejected, _ := registeredDaemonPID(key, 0)
	d, err := connectPooledDaemon(key, sourceDirs, cfg.kotlin, verbose, 0)
	var read map[string]jarStamp
	if err == nil {
		var rewritten bool
		rewritten, read = pooledHostJarsRewritten(key, rejected, classpath, verbose)
		switch {
		case rewritten:
			// The host's compiler caches a jar it loaded by path, so a jar rewritten in place needs a new JVM, as an
			// unpooled daemon's does (retireSupersededDaemonsKT).
			err = errors.New("a classpath jar the pooled host loaded was rewritten")
		default:
			// The record is written before the host is sent this classpath: a host that would load paths its record
			// lacks could not detect their rewrite later.
			if recErr := recordPooledHostJars(key, rejected, classpath, read); recErr != nil {
				err = fmt.Errorf("record the pooled host's classpath: %w", recErr)
			}
		}
		if err == nil {
			d.backend = cfg.backend
			d.retargetTo(sourceDirs, classpath)
			return d, nil
		}
		if verbose {
			reporter().Verbosef("verbose: retiring pooled custom-rule host PID %d: %v\n", rejected, err)
		}
		_ = d.Release()
	}
	if errors.Is(err, errDaemonBusy) {
		rejected = 0
	}
	if rejected != 0 {
		stopDaemonSlotIf(key, 0, rejected, verbose)
	}
	d, err = startPooledDaemon(jarPath, sourceDirs, classpath, verbose, 0, WithKotlinSettings(cfg.kotlin), WithBackend(cfg.backend), withRegistryKey(key))
	if err != nil {
		return nil, fmt.Errorf("start pooled custom-rule daemon: %w", err)
	}
	d.retargetTo(sourceDirs, classpath)
	if pid, ok := registeredDaemonPID(key, 0); ok && (d.cmd == nil || d.cmd.Process == nil || d.cmd.Process.Pid == pid) {
		if recErr := recordPooledHostJars(key, pid, classpath, read); recErr != nil {
			// The host loaded classpath at launch, so without its record a later rewrite would go unseen: it serves
			// this run only, and Release stops it.
			if verbose {
				reporter().Verbosef("verbose: pooled custom-rule host PID %d serves this run only: record its classpath: %v\n", pid, recErr)
			}
			d.mu.Lock()
			d.retireOnRelease = true
			d.mu.Unlock()
		}
	}
	return d, nil
}

// withRegistryKey registers a started daemon under key instead of the key of its jar, sources and classpath.
func withRegistryKey(key string) DaemonOption {
	return func(c *daemonConfig) { c.registryKey = key }
}

// retargetTo makes each plugin request carry sourceDirs and classpath, the roots and jars of this run's compile, so
// a pooled daemon started for another run rebuilds its session for them. It also sets the roots responses are
// mapped back through (requestSpelling).
func (d *Daemon) retargetTo(sourceDirs, classpath []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sourceDirs = sourceDirs
	d.pooled = true
	d.retarget = map[string]interface{}{"sourceDirs": AbsolutePaths(sourceDirs)}
	if len(classpath) > 0 {
		d.retarget["classpath"] = AbsolutePaths(classpath)
	}
}

// Pooled reports whether d is a pool slot's daemon, which its caller releases instead of closing.
func (d *Daemon) Pooled() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.pooled
}

// addRetargetParams adds the retarget fields of a pooled daemon to a plugin request. Callers hold d.mu.
func (d *Daemon) addRetargetParams(params map[string]interface{}) {
	for k, v := range d.retarget {
		params[k] = v
	}
}
