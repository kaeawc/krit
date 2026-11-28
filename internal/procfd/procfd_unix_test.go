//go:build unix

package procfd

import (
	"context"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// A long-lived child must not hold a pipe krit inherited from its caller:
// once krit closes its end, the caller's reader has to see EOF even while
// the child keeps running. syscall.Pipe leaves both ends inheritable, like
// bash's process substitution (`2> >(tee log)`).
func TestChildStartedAfterCloseOnExecInheritedDoesNotHoldInheritedPipe(t *testing.T) {
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("sleep not available")
	}
	var p [2]int
	if err := syscall.Pipe(p[:]); err != nil {
		t.Fatal(err)
	}
	reader := os.NewFile(uintptr(p[0]), "inherited-read")
	writer := os.NewFile(uintptr(p[1]), "inherited-write")
	defer reader.Close()

	CloseOnExecInherited()
	child := exec.CommandContext(context.Background(), "sleep", "30")
	if err := child.Start(); err != nil {
		writer.Close()
		t.Fatal(err)
	}
	defer func() {
		_ = child.Process.Kill()
		_ = child.Wait()
	}()
	writer.Close()

	eof := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(reader)
		eof <- err
	}()
	select {
	case err := <-eof:
		if err != nil {
			t.Fatalf("read inherited pipe: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the inherited pipe never reached EOF: the child holds its write end")
	}
}

func TestOpenFDsListsStdio(t *testing.T) {
	seen := map[int]bool{}
	for _, fd := range openFDs() {
		seen[fd] = true
	}
	for _, fd := range []int{0, 1, 2} {
		if !seen[fd] {
			t.Fatalf("openFDs() = %v, missing fd %d", openFDs(), fd)
		}
	}
}
