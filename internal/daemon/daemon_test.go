package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func startTestServer(t *testing.T) *Server {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "d.sock")
	srv := NewServer(socket)
	srv.Register("echo", func(_ context.Context, raw json.RawMessage) (any, error) {
		var v any
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &v); err != nil {
				return nil, err
			}
		}
		return v, nil
	})
	srv.Register("boom", func(_ context.Context, _ json.RawMessage) (any, error) {
		return nil, errors.New("kaboom")
	})
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(srv.Stop)
	// Wait briefly for socket to be reachable.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if Available(socket) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return srv
}

func TestServerRoundTrip(t *testing.T) {
	srv := startTestServer(t)

	var out string
	if err := Call(srv.SocketPath(), "echo", "hi", &out); err != nil {
		t.Fatalf("call: %v", err)
	}
	if out != "hi" {
		t.Fatalf("echo returned %q", out)
	}
}

func TestServerHandlerError(t *testing.T) {
	srv := startTestServer(t)
	if err := Call(srv.SocketPath(), "boom", nil, nil); err == nil || err.Error() != "kaboom" {
		t.Fatalf("expected kaboom, got %v", err)
	}
}

func TestServerUnknownVerb(t *testing.T) {
	srv := startTestServer(t)
	if err := Call(srv.SocketPath(), "no-such-verb", nil, nil); err == nil {
		t.Fatalf("expected error")
	}
}

func TestAvailableMissing(t *testing.T) {
	if Available(filepath.Join(t.TempDir(), "nope.sock")) {
		t.Fatalf("Available should be false for missing socket")
	}
}

func TestServerSocketPermissions(t *testing.T) {
	srv := startTestServer(t)
	info, err := os.Stat(srv.SocketPath())
	if err != nil {
		t.Fatalf("stat socket: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("socket mode = %v, want 0600", got)
	}
}

func TestIdleTimeoutClosesServer(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "d.sock")
	srv := NewServer(socket)
	srv.IdleTimeout = 100 * time.Millisecond
	srv.Register("echo", func(_ context.Context, _ json.RawMessage) (any, error) {
		return "ok", nil
	})
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := Call(socket, "echo", nil, nil); err != nil {
		t.Fatalf("call: %v", err)
	}
	select {
	case <-time.After(2 * time.Second):
		t.Fatalf("server did not auto-stop after idle timeout")
	case <-waitClosed(srv):
	}
}

func TestIdleTimeoutDisabledByDefault(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "d.sock")
	srv := NewServer(socket)
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer srv.Stop()
	// Observation window longer than TestIdleTimeoutClosesServer's timeout.
	time.Sleep(120 * time.Millisecond)
	select {
	case <-srv.stopped:
		t.Fatalf("default daemon (IdleTimeout=0) should not auto-close")
	default:
	}
	// Not Available: its 200ms dial deadline fails when a loaded runner
	// deschedules the test, even though the server is still listening (#2227).
	conn, err := dialVerified(socket, 5*time.Second)
	if err != nil {
		t.Fatalf("default daemon (IdleTimeout=0) should still accept connections: %v", err)
	}
	_ = conn.Close()
}

func TestShutdownClosesServer(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "d.sock")
	srv := NewServer(socket)
	srv.Register(VerbShutdown, func(_ context.Context, _ json.RawMessage) (any, error) {
		return map[string]bool{"ok": true}, nil
	})
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := Call(socket, VerbShutdown, nil, nil); err != nil {
		t.Fatalf("shutdown call: %v", err)
	}
	select {
	case <-time.After(2 * time.Second):
		t.Fatalf("server did not stop")
	case <-waitClosed(srv):
	}
}

func waitClosed(s *Server) <-chan struct{} {
	ch := make(chan struct{})
	go func() {
		s.Wait()
		close(ch)
	}()
	return ch
}

// TestIdleTimeoutStopsWithAnOpenIdleConnection pins the shutdown path for
// clients that keep one connection open across requests. Stop waits for
// every connection goroutine, so a goroutine still blocked reading an idle
// connection must be released when the server stops, or the daemon never
// exits and keeps its repo lock.
func TestIdleTimeoutStopsWithAnOpenIdleConnection(t *testing.T) {
	socket := filepath.Join(shortTempDir(t), "d.sock")
	srv := NewServer(socket)
	srv.IdleTimeout = 100 * time.Millisecond
	srv.Register("echo", func(_ context.Context, _ json.RawMessage) (any, error) {
		return "ok", nil
	})
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	conn, err := net.Dial("unix", socket)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte(`{"verb":"echo"}` + "\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := bufio.NewReader(conn).ReadBytes('\n'); err != nil {
		t.Fatalf("read reply: %v", err)
	}
	// The connection stays open and idle from here on.
	select {
	case <-time.After(2 * time.Second):
		t.Fatalf("server did not stop with an idle connection still open")
	case <-waitClosed(srv):
	}
}
