package daemoncmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/kaeawc/krit/internal/daemon"
	"github.com/kaeawc/krit/internal/procfd"
)

// ExitForceKill is the exit code stop returns when SIGTERM did not
// take effect within the grace window and SIGKILL had to take over.
const ExitForceKill = 75

var (
	startWaitTimeout = 30 * time.Second
	startPollEvery   = 50 * time.Millisecond
)

// daemonSupported is a test seam over daemon.Supported.
var daemonSupported = daemon.Supported

func runStart(args []string) int {
	if !daemonSupported() {
		fmt.Fprintf(os.Stderr, "krit daemon start: %v\n", daemon.ErrUnsupported)
		return 1
	}
	fs := flag.NewFlagSet("daemon start", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	repoFlag := addRepoFlag(fs)
	socketFlag := fs.String("socket", "", "socket path (defaults to <repo>/.krit/daemon.sock, or a short per-user temp path when that exceeds the unix socket length limit)")
	binaryFlag := fs.String("binary", "", "krit-daemon binary path (defaults to one next to krit)")
	timeoutFlag := fs.Duration("timeout", startWaitTimeout, "how long to wait for the daemon to become ready")
	idleTimeoutFlag := fs.Duration("idle-timeout", 0,
		"daemon exits after this duration of no requests (e.g. 30m); 0 disables auto-shutdown")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *idleTimeoutFlag < 0 {
		fmt.Fprintf(os.Stderr, "krit daemon start: --idle-timeout must be >= 0 (got %s)\n", *idleTimeoutFlag)
		return 2
	}

	repo, err := resolveRepo(*repoFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "krit daemon start: %v\n", err)
		return 2
	}
	socket := *socketFlag
	if socket == "" {
		// Resolve (and prepare) the socket here rather than with the
		// read-only DefaultSocketPath: the path is passed to the child via
		// --socket, so it must be one the child can actually bind.
		resolved, rerr := daemon.ResolveSocketPath(repo)
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "krit daemon start: %v\n", rerr)
			return 1
		}
		socket = resolved
	}

	if st := collectStatus(repo); st.Running {
		fmt.Fprintf(os.Stdout, "krit-daemon already running, PID %d\n", st.PID)
		return 0
	}

	pidPath := pidFilePath(repo)
	if err := removePIDFile(pidPath); err != nil {
		fmt.Fprintf(os.Stderr, "krit daemon start: remove stale pid file: %v\n", err)
		return 1
	}

	binary, err := resolveDaemonBinary(*binaryFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "krit daemon start: %v\n", err)
		return 1
	}

	clientHash := computeCurrentBinaryHash()
	pid, err := spawnDaemon(binary, repo, socket, *idleTimeoutFlag, clientHash)
	if err != nil {
		fmt.Fprintf(os.Stderr, "krit daemon start: spawn: %v\n", err)
		return 1
	}
	if err := writePIDFile(pidPath, pid); err != nil {
		fmt.Fprintf(os.Stderr, "krit daemon start: write pid file: %v\n", err)
		return 1
	}
	if err := waitForReady(socket, pid, *timeoutFlag); err != nil {
		fmt.Fprintf(os.Stderr, "krit daemon start: %v\n", err)
		return 1
	}
	fmt.Fprintf(os.Stdout, "krit-daemon started, PID %d, socket %s\n", pid, socket)
	return 0
}

func resolveDaemonBinary(explicit string) (string, error) {
	if explicit != "" {
		abs, err := filepath.Abs(explicit)
		if err != nil {
			return "", fmt.Errorf("resolve --binary: %w", err)
		}
		if _, err := os.Stat(abs); err != nil {
			return "", fmt.Errorf("--binary %s: %w", abs, err)
		}
		return abs, nil
	}
	exe, err := os.Executable()
	if err == nil {
		candidate := filepath.Join(filepath.Dir(exe), "krit-daemon")
		if _, statErr := os.Stat(candidate); statErr == nil {
			return candidate, nil
		}
	}
	found, err := exec.LookPath("krit-daemon")
	if err != nil {
		return "", errors.New("krit-daemon binary not found next to krit or on PATH; pass --binary")
	}
	return found, nil
}

// spawnDaemon launches krit-daemon detached via Setsid so a SIGHUP on
// the parent terminal (e.g. closing the shell) doesn't take the
// daemon down with it.
func spawnDaemon(binary, repo, socket string, idleTimeout time.Duration, clientBinaryHash string) (int, error) {
	// Check the platform before any filesystem setup (.krit dir, log file).
	if !daemonSupported() {
		return 0, daemon.ErrUnsupported
	}
	dotKrit := filepath.Join(repo, ".krit")
	if err := os.MkdirAll(dotKrit, 0o755); err != nil {
		return 0, fmt.Errorf("prepare .krit dir: %w", err)
	}
	log, err := os.OpenFile(filepath.Join(dotKrit, "daemon.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, fmt.Errorf("open daemon log: %w", err)
	}
	// The child inherits its own fd to the log; close ours after Start.
	defer log.Close()

	args := []string{"--repo", repo}
	if socket != "" {
		args = append(args, "--socket", socket)
	}
	if idleTimeout > 0 {
		args = append(args, "--idle-timeout", idleTimeout.String())
	}
	if clientBinaryHash != "" {
		args = append(args, "--client-binary-hash", clientBinaryHash)
	}
	cmd := exec.CommandContext(context.Background(), binary, args...)
	if err := detachProcess(cmd); err != nil {
		return 0, err
	}
	cmd.Stdin = nil
	cmd.Stdout = log
	cmd.Stderr = log

	// The process outlives this run: keep the caller's stray
	// descriptors (a pipe a wrapper waits on) out of it (#2016).
	procfd.CloseOnExecInherited()
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	// Reap in the background so a fast-failing spawn doesn't leak a zombie.
	go func() { _ = cmd.Wait() }()
	return cmd.Process.Pid, nil
}

// computeCurrentBinaryHash returns the SHA-256 hex digest of the
// running krit binary. Used by the start subcommand to advertise the
// CLI's hash to the daemon it spawns, so the daemon's status response
// reports a hash the CLI's handshake will accept. Returns "" on any
// I/O error — the daemon then falls back to its sibling-lookup
// heuristic and ultimately to disabling the handshake.
func computeCurrentBinaryHash() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	f, err := os.Open(exe)
	if err != nil {
		return ""
	}
	defer f.Close() //nolint:errcheck
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// waitForReady polls the status verb until the daemon answers or the
// timeout expires. If the spawned process dies first, we surface that
// directly so operators look at the daemon log instead of waiting out
// the timeout.
func waitForReady(socket string, pid int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return fmt.Errorf("daemon process %d exited before becoming ready (see .krit/daemon.log)", pid)
		}
		var status daemon.StatusResult
		if err := daemon.Call(socket, daemon.VerbStatus, nil, &status); err == nil {
			return nil
		}
		time.Sleep(startPollEvery)
	}
	return fmt.Errorf("daemon did not become ready within %s", timeout)
}
