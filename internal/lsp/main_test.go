package lsp

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/kaeawc/krit/internal/firchecks"
	"github.com/kaeawc/krit/internal/oracle"
)

// TestMain keeps the package's tests from leaving krit-fir daemons behind.
// Daemons outlive their client by design, so the tests run against a private
// registry and the run fails if a daemon record is still there at the end.
func TestMain(m *testing.M) {
	os.Exit(runWithDaemonGuard(m))
}

func runWithDaemonGuard(m *testing.M) int {
	registry, err := os.MkdirTemp("", "krit-lsp-daemons-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "create daemon registry:", err)
		return 1
	}
	defer os.RemoveAll(registry)
	os.Setenv("KRIT_DAEMON_REGISTRY_DIR", registry)
	// A test that needs the real daemon sets this back to true and closes the daemon itself.
	defaultUseOracleDaemon = false

	code := m.Run()

	leaked, _ := filepath.Glob(filepath.Join(registry, "*.pid"))
	if len(leaked) > 0 {
		oracle.StopRegisteredDaemons(false)
		firchecks.StopRegisteredDaemons(false)
		fmt.Fprintf(os.Stderr, "FAIL: lsp tests left %d krit-fir daemon record(s): %v\n", len(leaked), leaked)
		return 1
	}
	return code
}
