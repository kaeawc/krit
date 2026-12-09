package lsp

import (
	"bytes"
	"sync"
	"testing"
)

// An unbuilt Android checkout reloads its FIR model context on every check; each model warning is
// written once per cache, other lines every time (#2131).
func TestOnceWarningsWritesEachWarningOnce(t *testing.T) {
	var out bytes.Buffer
	var warned sync.Map
	w := onceWarnings{out: &out, warned: &warned}
	for range 3 {
		if _, err := w.Write([]byte("warning: gradle model: R stub failed\nverbose: loading\n")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := (onceWarnings{out: &out, warned: &warned}).Write([]byte("warning: gradle model: another\n")); err != nil {
		t.Fatal(err)
	}
	want := "warning: gradle model: R stub failed\nverbose: loading\nverbose: loading\nverbose: loading\nwarning: gradle model: another\n"
	if out.String() != want {
		t.Fatalf("out = %q, want %q", out.String(), want)
	}
}
