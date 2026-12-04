package oracle

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/kaeawc/krit/internal/perf"
)

// CheckRider asks the krit-fir oracle compilation to run a `check` request
// too (#739). Without it, a --fir scan compiles the module twice: once for
// the oracle's facts and once for the FIR rule checkers, which repeats
// nearly all of the compiler's work. krit-fir shares the compilation only
// when the check compiles the same sources in the same context, and
// otherwise leaves the response empty so the checker pass compiles on its
// own.
type CheckRider struct {
	// Prepare returns the check request JSON, in the krit-fir daemon's
	// shape, and the function that receives the response JSON when krit-fir
	// shared the compilation (it is not called otherwise). It runs only
	// when the oracle launches its one-shot compile, so a run the oracle
	// cache answers pays nothing; a nil request rides nothing.
	Prepare func() (request []byte, deliver func(response []byte))
	// PrepareGroups, when set, is Prepare for compiles that each check their
	// files with their own settings group's compiler settings
	// (KRIT_MODULE_SHARDS=groups, #2130). The rider's owner then starts no
	// settings-group recheck while they run, and a delivered response answers
	// every file without one. Optional.
	PrepareGroups func() (request []byte, deliver func(response []byte))
	// Uncached, when set, reports whether the check would compile anything:
	// false when its own cache answers every file. Optional.
	Uncached func() bool
	// Sent, when set, is called once the request is about to go on the wire
	// (after the daemon is free), so a waiter's deadline for the compile can
	// start there. Optional.
	Sent func()
	// Cancelled, when set, reports that the rider's owner no longer wants the
	// check (it gave up waiting); checked once more after the daemon is free.
	Cancelled func() bool
	// Decline, when set, tells the rider's owner that this compile will not
	// answer the request, and why: the daemon's jar does not know it, or
	// krit-fir could not share the compile. A caller waiting on the oracle's
	// compile can stop at once. Optional.
	Decline func(reason string)
}

// decline reports that the request will not be answered; nil-safe.
func (r *CheckRider) decline(reason string) {
	if r != nil && r.Decline != nil {
		r.Decline(reason)
	}
}

// checkRiderRun is one oracle process's share of a CheckRider: the files it
// passes to krit-fir and reads back.
type checkRiderRun struct {
	deliver              func([]byte)
	requestPath, outPath string
	// aotLaunch is set when the oracle process runs from a Leyden AOT cache:
	// its check is then delivered only with krit-fir's canary mark (#768).
	aotLaunch bool
}

// noteLaunch records whether the oracle process launched with args runs from
// a Leyden AOT cache; nil-safe.
func (r *checkRiderRun) noteLaunch(args []string) {
	if r != nil {
		r.aotLaunch = startupAOTCache(args) != ""
	}
}

// sharedCheckVerified reports whether a check response that rode on a JVM
// launched from a Leyden AOT cache carries krit-fir's mark that the JVM's
// canary passed. A valid cache can restore a JVM whose checkers register
// but report nothing (#768); krit-fir shares no check from a JVM whose
// canary failed, and a jar that predates the self-check sends no mark, so
// either way the pass checks on its own (behind its own canary).
func sharedCheckVerified(data []byte) bool {
	var mark struct {
		AOTCanary bool `json:"aotCanary"`
	}
	return json.Unmarshal(data, &mark) == nil && mark.AOTCanary
}

// startCheckRider writes the rider's request for the oracle process and
// returns the krit-fir arguments that point at it. Nil when opts carries no
// rider.
func startCheckRider(opts InvocationOptions) (*checkRiderRun, []string, error) {
	rider := opts.CheckRider
	if rider == nil || rider.Prepare == nil {
		return nil, nil, nil
	}
	body, deliver := rider.Prepare()
	if len(body) == 0 || deliver == nil {
		return nil, nil, nil
	}
	request, err := os.CreateTemp("", "krit-fir-check-request-*.json")
	if err != nil {
		return nil, nil, fmt.Errorf("tempfile (check request): %w", err)
	}
	_, writeErr := request.Write(body)
	closeErr := request.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.Remove(request.Name())
		return nil, nil, fmt.Errorf("write check request: %w", errors.Join(writeErr, closeErr))
	}
	out, err := os.CreateTemp("", "krit-fir-check-out-*.json")
	if err != nil {
		_ = os.Remove(request.Name())
		return nil, nil, fmt.Errorf("tempfile (check out): %w", err)
	}
	_ = out.Close()
	run := &checkRiderRun{deliver: deliver, requestPath: request.Name(), outPath: out.Name()}
	return run, []string{"--check-request", run.requestPath, "--check-out", run.outPath}, nil
}

// finish delivers the check response after a successful oracle process.
// krit-fir writes the response before the oracle output, so it is complete
// once the process has produced its output.
func (r *checkRiderRun) finish(tracker perf.Tracker, processErr error) {
	if r == nil {
		return
	}
	status := "notShared"
	var size int64
	switch data, err := os.ReadFile(r.outPath); {
	case processErr != nil:
		status = "oracleFailed"
	case err != nil:
		status = "unreadable"
	case len(data) > 0 && r.aotLaunch && !sharedCheckVerified(data):
		status = "aotUnverified"
	case len(data) > 0:
		status = "shared"
		size = int64(len(data))
		r.deliver(data)
	}
	addOracleInstant(tracker, "firCheckRider", map[string]int64{"responseBytes": size}, map[string]string{"status": status})
}

// cleanup removes the rider's files; safe on a nil run.
func (r *checkRiderRun) cleanup() {
	if r == nil {
		return
	}
	_ = os.Remove(r.requestPath)
	_ = os.Remove(r.outPath)
}
