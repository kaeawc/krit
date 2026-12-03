package oracle

import (
	"os"
	"testing"
	"time"
)

// The identity follows the jar's bytes: a rebuild to the same content keeps it, whatever its mtime, and a rewrite
// that keeps the size and moves nothing else changes it (#1773).
func TestJarIdentityFollowsContent(t *testing.T) {
	p := testJar(t)
	first := JarIdentity(p)
	if len(first) != 8 || first == "missing" {
		t.Fatalf("initial identity = %q", first)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Add(10 * time.Second)
	if err := os.Chtimes(p, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	if JarIdentity(p) != first {
		t.Fatal("a new mtime on the same bytes changed the identity, which respawns the daemon for nothing")
	}
	if err := os.WriteFile(p, append([]byte(nil), data...), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, stamp.Add(time.Minute), stamp.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if JarIdentity(p) != first {
		t.Fatal("rewriting the same bytes changed the identity")
	}
	changed := append([]byte(nil), data...)
	changed[len(changed)-1] ^= 0xff
	if err := os.WriteFile(p, changed, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, stamp.Add(2*time.Minute), stamp.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	second := JarIdentity(p)
	if second == first {
		t.Fatal("same-size different bytes kept the identity")
	}
	if err := os.WriteFile(p, []byte("longer content than before"), 0644); err != nil {
		t.Fatal(err)
	}
	if JarIdentity(p) == second {
		t.Fatal("size change did not change identity")
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if JarIdentity(p) != "missing" {
		t.Fatal("missing jar did not get missing identity")
	}
}
