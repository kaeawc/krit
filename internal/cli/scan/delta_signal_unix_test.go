//go:build unix

package scan

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// deltaInterruptContext is cancelled by a real SIGINT and SIGTERM, which it
// catches instead of letting them kill the process (#1958).
func TestDeltaInterruptContextCatchesSignals(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		ctx, stop := deltaInterruptContext()
		if err := syscall.Kill(syscall.Getpid(), sig); err != nil {
			stop()
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Errorf("%v did not cancel the --delta context", sig)
		}
		stop()
	}
}

// TestDeltaInterruptSignalsHelper prints deltaInterruptSignals when run as the
// child of TestDeltaInterruptKeepsAnIgnoredSignalIgnored.
func TestDeltaInterruptSignalsHelper(t *testing.T) {
	if os.Getenv("KRIT_DELTA_SIGNALS_HELPER") != "1" {
		t.Skip("helper for TestDeltaInterruptKeepsAnIgnoredSignalIgnored")
	}
	fmt.Printf("signals=%v\n", deltaInterruptSignals())
}

// A --delta started with SIGINT ignored (a background job of a script, nohup)
// keeps ignoring it: catching it would let a signal meant for the parent stop
// the base scan (#1958).
func TestDeltaInterruptKeepsAnIgnoredSignalIgnored(t *testing.T) {
	// Not SIGTERM: Go keeps only SIGHUP and SIGINT ignored when a program
	// starts with them ignored, so signal.Ignored cannot see an inherited
	// SIGTERM ignore.
	for trap, want := range map[string]string{
		"":             "signals=[interrupt terminated]",
		"trap '' INT;": "signals=[terminated]",
	} {
		cmd := exec.Command("sh", "-c", trap+` exec "$0" -test.run '^TestDeltaInterruptSignalsHelper$' -test.v`, os.Args[0])
		cmd.Env = append(os.Environ(), "KRIT_DELTA_SIGNALS_HELPER=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%q: %v\n%s", trap, err, out)
		}
		if !strings.Contains(string(out), want+"\n") {
			t.Errorf("started with %q: want %s, got:\n%s", trap, want, out)
		}
	}
}
