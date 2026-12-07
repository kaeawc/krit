package daemon

import (
	"bytes"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func shortSock(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "kp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, "s.sock")
}

func setProbe(t *testing.T, d time.Duration, dial func(string, time.Duration) (net.Conn, error)) {
	t.Helper()
	oldT, oldD := probeTimeout, probeDial
	probeTimeout, probeDial = d, dial
	t.Cleanup(func() { probeTimeout, probeDial = oldT, oldD })
}

func TestProbeMissingSocketReturnsFast(t *testing.T) {
	start := time.Now()
	if Available(shortSock(t)) {
		t.Fatal("missing socket reported available")
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("took %s", d)
	}
}

func TestProbeStaleSocketFileReturnsFast(t *testing.T) {
	path := shortSock(t)
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = l.Close() // file stays, no listener
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = Probe(path)
	if err == nil || errors.Is(err, ErrProbeTimeout) {
		t.Fatalf("want plain refusal, got %v", err)
	}
	if d := time.Since(start); d > 100*time.Millisecond {
		t.Fatalf("took %s", d)
	}
}

func TestProbeLiveListenerAvailable(t *testing.T) {
	path := shortSock(t)
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if !Available(path) {
		t.Fatal("live listener not available")
	}
}

func TestProbeSlowAcceptStillAvailable(t *testing.T) {
	path := shortSock(t)
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	setProbe(t, ProbeTimeout, func(p string, timeout time.Duration) (net.Conn, error) {
		time.Sleep(400 * time.Millisecond)
		return dialVerified(p, timeout)
	})
	if !Available(path) {
		t.Fatal("listener answering after 400ms reported unavailable")
	}
}

func TestProbeNeverAcceptsTimesOutAndNotes(t *testing.T) {
	path := shortSock(t)
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	const deadline = 150 * time.Millisecond
	setProbe(t, deadline, func(p string, timeout time.Duration) (net.Conn, error) {
		time.Sleep(timeout)
		return nil, os.ErrDeadlineExceeded
	})
	var buf bytes.Buffer
	SetProbeVerbose(&buf)
	defer SetProbeVerbose(nil)
	start := time.Now()
	err = Probe(path)
	if !errors.Is(err, ErrProbeTimeout) {
		t.Fatalf("want ErrProbeTimeout, got %v", err)
	}
	if d := time.Since(start); d < deadline {
		t.Fatalf("returned after %s, before the deadline", d)
	}
	if got := buf.String(); !bytes.Contains(buf.Bytes(), []byte(path)) || !bytes.Contains(buf.Bytes(), []byte("150ms")) {
		t.Fatalf("note %q lacks socket or timeout", got)
	}
}

func TestProbeTimeoutIs2s(t *testing.T) {
	if probeTimeout != 2*time.Second {
		t.Fatalf("probeTimeout = %s", probeTimeout)
	}
}
