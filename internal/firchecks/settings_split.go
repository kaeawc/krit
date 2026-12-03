package firchecks

// settings_split.go — recheck the files of source sets whose Kotlin compiler
// settings differ from the merged session's, one session per settings group
// (#1577).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/oracle"
)

// SettingsSplitter rechecks, one FIR session per group of source sets that
// share their compiler settings, every requested file of the groups whose
// settings differ from the merged session's. Its arguments and results are
// those of SourceSetIsolator; files lists every file the pass checks.
type SettingsSplitter func(ctx context.Context, jarPath string, files []string, request []byte) (response []byte, rechecked []string, err error)

// SplitGate reports whether the settings-group sessions may run while the
// merged check compiles, and why (#2130). onOracle reports that the merged
// check rides on the type oracle's compile, so its heap is the oracle JVM's
// rather than krit-fir's own.
type SplitGate func(onOracle bool) (concurrent bool, reason string)

// ErrIncompleteSplit wraps the error of a settings-group recheck that left
// some group sessions without an answer, such as a worker JVM that died. Its
// response still answers the files the finished sessions rechecked.
var ErrIncompleteSplit = errors.New("settings-group recheck incomplete")

// settingsSplitRequestID is the request ID of a settings-group recheck.
const settingsSplitRequestID = 3

// earlySplit is a settings-group recheck started as soon as its request was
// known, so its sessions compile while the merged check does (#2130). The
// pass uses its result only for a byte-identical request.
type earlySplit struct {
	request []byte
	// sources are the compiled sources as they were when the split started;
	// an edit since leaves its result unused, as it does a prefetched check.
	sources map[string]sourceStat
	// compilation fingerprints the compilation as it was then; a source file
	// added under a root since is seen here, not in sources.
	compilation string
	cancel      context.CancelFunc
	done        chan struct{}
	stopped     sync.Once

	// Set before done is closed.
	data      []byte
	rechecked []string
	err       error
	duration  time.Duration
}

// startEarlySplit runs splitter over request in the background; sources and
// compilation are the compiled sources' stats and fingerprint taken no later
// than now.
func startEarlySplit(ctx context.Context, splitter SettingsSplitter, jarPath string, requested []string, request []byte, sources map[string]sourceStat, compilation string) *earlySplit {
	ctx, cancel := context.WithCancel(ctx)
	e := &earlySplit{request: request, sources: sources, compilation: compilation, cancel: cancel, done: make(chan struct{})}
	files := oracle.AbsolutePaths(requested)
	go func() {
		defer close(e.done)
		began := time.Now()
		e.data, e.rechecked, e.err = splitter(ctx, jarPath, files, request)
		e.duration = time.Since(began)
	}()
	return e
}

// stop cancels the split and waits for its sessions to exit, so no worker
// JVM outlives it; nil-safe.
func (e *earlySplit) stop() {
	if e == nil {
		return
	}
	e.stopped.Do(func() {
		e.cancel()
		<-e.done
	})
}

// encodeSplitRequest is the check request a settings-group recheck of
// requested sends.
func encodeSplitRequest(requested, sourceDirs, classpath, rules []string, configs RuleConfigs, facts FileFacts, target CompileTarget) ([]byte, oracle.PathSpelling, error) {
	refs := make([]fileRef, len(requested))
	for i, path := range requested {
		refs[i] = fileRef{Path: path}
	}
	return encodeCheckRequest(settingsSplitRequestID, refs, sourceDirs, classpath, rules, configs, facts, target)
}

// SettingsSplitRequest is the request the settings-group recheck of a pass
// over opts sends, false when the pass runs no check. A split started before
// the pass is used only for these bytes, so two builds of the options for one
// scan must give the same request (#2130).
func SettingsSplitRequest(opts PassOptions) ([]byte, bool) {
	plan, ok := planPass(opts)
	if !ok || len(plan.requested) == 0 {
		return nil, false
	}
	request, err := splitRequestOf(opts, plan)
	return request, err == nil
}

// splitRequestOf is the settings-group recheck request of plan, a plan of
// opts: what splitSettings encodes from the inputs StartPass copies.
func splitRequestOf(opts PassOptions, plan passPlan) ([]byte, error) {
	_, target := splitTarget(opts.Checker)
	request, _, err := encodeSplitRequest(plan.requested, opts.SourceDirs, opts.Classpath, plan.rules, plan.configs, plan.facts, target)
	return request, err
}

// splitTarget is the jar and compile target the settings split runs with.
func splitTarget(checker FirChecker) (string, CompileTarget) {
	if production := productionOf(checker); production != nil {
		return production.JarPath, production.CompileTarget()
	}
	return "", CompileTarget{}
}

// concurrentSplit asks opts.SplitGate whether the split may run alongside the
// merged check and logs the answer under -v.
func concurrentSplit(opts PassOptions, onOracle bool) bool {
	if opts.SettingsSplitter == nil || opts.SplitGate == nil {
		return false
	}
	ok, reason := opts.SplitGate(onOracle)
	if opts.Verbose && opts.VerboseOut != nil {
		when := "after"
		if ok {
			when = "alongside"
		}
		fmt.Fprintf(opts.VerboseOut, "verbose: FIR settings: group sessions run %s the merged check (%s)\n", when, reason)
	}
	return ok
}

// splitOutcome summarizes a settings-group recheck for the verbose log.
type splitOutcome struct {
	ran bool
	// rechecked counts the files the group sessions checked; replaced the
	// verdicts they changed: newlyAuthoritative files the merged session
	// gated, newlyGated files it answered but that miss an opt-in their own
	// source set does not enable, and targetGated files it answered but that
	// fail to compile at their own source set's JVM target.
	rechecked, replaced, newlyAuthoritative, newlyGated, targetGated int
	// kept counts files a group session gated for another reason while the
	// merged session answered them; the merged answer stays.
	kept int
	// duration is how long the group sessions took. concurrent reports that
	// they ran alongside the merged check, and wait how long the pass then
	// waited for them after the merged check returned (#2130).
	duration, wait time.Duration
	concurrent     bool
	err            error
}

// awaitEarlySplit returns the early split's result when it ran request to
// completion over unchanged sources; reused is false, and the early split
// stopped, otherwise. Each fallback logs one -v line, so a speedup that stops
// applying shows.
// compilation is the fingerprint of the compilation as it is now.
func awaitEarlySplit(ctx context.Context, opts PassOptions, early *earlySplit, request []byte, compilation func() string) (data []byte, rechecked []string, reused bool) {
	if early == nil {
		return nil, nil, false
	}
	unused := func(why string) {
		if opts.Verbose && opts.VerboseOut != nil {
			fmt.Fprintf(opts.VerboseOut, "verbose: FIR settings: group sessions started alongside the merged check not used (%s); rerunning them after it\n", why)
		}
	}
	if !bytes.Equal(early.request, request) {
		early.stop()
		unused("their request differs from the pass's")
		return nil, nil, false
	}
	select {
	case <-early.done:
	case <-ctx.Done():
		early.stop()
		return nil, nil, false
	}
	if early.err != nil {
		// A concurrent run can fail where a serial one would not, such as a
		// worker JVM short of memory, which leaves the run incomplete
		// (ErrIncompleteSplit); the serial run decides.
		unused(early.err.Error())
		return nil, nil, false
	}
	if !sourceStatsUnchanged(early.sources) || compilation() != early.compilation {
		unused("a source changed since they started")
		return nil, nil, false
	}
	return early.data, early.rechecked, true
}

// optInError reports whether a gating reason is a missing opt-in: an error
// the real build of that source set reports too, which the merged session
// hid by enabling every source set's opt-ins.
func optInError(reason string) bool {
	return strings.Contains(firstLine(reason), "needs opt-in")
}

// jvmTargetError reports whether a gating reason is an error at the source
// set's own JVM target, such as "Using @JvmRecord is only allowed with
// -jvm-target 16 or later" or "Cannot inline bytecode built with JVM target
// 17 into bytecode that is being built with JVM target 11". The real build
// reports it too; the merged session, compiled at the highest target, does
// not (#1648).
func jvmTargetError(reason string) bool {
	line := strings.ToLower(firstLine(reason))
	return strings.Contains(line, "-jvm-target") || strings.Contains(line, "jvm target")
}

// splitSettings replaces result's verdicts with those of the per-settings
// group sessions. A file a group session answers takes that answer. A file it
// gates keeps the merged verdict unless the merged session gated it too or
// the reason is a missing opt-in or a JVM-target error, so a group session that lacks some context
// can only turn a gated file authoritative, never hide a file the merged
// session answered. Any failure keeps the merged verdicts.
//
// early, when set, is the split started alongside the merged check. Its
// result is used only when it ran the same request to completion over
// unchanged sources; otherwise it is stopped and the split runs here, after
// the merged check, as it would have without it.
func splitSettings(ctx context.Context, opts PassOptions, requested, sourceDirs, classpath, rules []string, configs RuleConfigs, facts FileFacts, result *Result, early *earlySplit) (out splitOutcome) {
	began := time.Now()
	defer func() {
		if out.concurrent {
			out.wait = time.Since(began)
		} else {
			out.duration = time.Since(began)
		}
	}()
	jarPath, target := splitTarget(opts.Checker)
	request, spelling, err := encodeSplitRequest(requested, sourceDirs, classpath, rules, configs, facts, target)
	if err != nil {
		early.stop()
		out.err = err
		return out
	}
	data, rechecked, reused := awaitEarlySplit(ctx, opts, early, request, func() string {
		return checkCompilation(sourceDirs, requested, classpath, jarPath)
	})
	switch {
	case reused:
		out.concurrent, out.duration = true, early.duration
	case ctx.Err() != nil:
		err = ctx.Err()
	default:
		data, rechecked, err = opts.SettingsSplitter(ctx, jarPath, oracle.AbsolutePaths(requested), request)
		if errors.Is(err, ErrIncompleteSplit) {
			// The sessions that finished still answer, as they always have.
			err = nil
		}
	}
	if err != nil || len(rechecked) == 0 {
		out.err = err
		return out
	}
	resp, err := decodeCheckResponse(data, settingsSplitRequestID, spelling)
	if err != nil {
		out.err = err
		return out
	}
	if missingKnownFIRRules(rules, resp) {
		out.err = fmt.Errorf("the settings-group check registered no checkers")
		return out
	}
	out.ran = true
	out.rechecked = len(rechecked)
	var files []string
	for _, path := range rechecked {
		path = spelling.Caller(path)
		_, mergedGated := result.ErrorFiles[path]
		_, mergedCrashed := result.Crashed[path]
		mergedAnswered := !mergedGated && !mergedCrashed
		_, groupGated := resp.ErrorFiles[path]
		_, groupCrashed := resp.Crashed[path]
		switch {
		case !groupGated && !groupCrashed:
			if !mergedAnswered {
				out.newlyAuthoritative++
			}
		case !mergedAnswered:
			// Still gated; the group session's reason is the accurate one.
		case groupGated && optInError(errorFileMessage(resp.ErrorFiles, path)):
			out.newlyGated++
		case groupGated && jvmTargetError(errorFileMessage(resp.ErrorFiles, path)):
			out.targetGated++
		default:
			out.kept++
			continue
		}
		files = append(files, path)
	}
	result.replaceFiles(files, resp)
	out.replaced = len(files)
	return out
}

// writeSplitOutcome writes the settings-group recheck summary.
func writeSplitOutcome(w io.Writer, o splitOutcome) {
	fmt.Fprintf(w, "verbose: FIR settings: %s\n", o)
}

func (o splitOutcome) String() string {
	if o.err != nil {
		return fmt.Sprintf("settings-group recheck not applied (%v)", o.err)
	}
	order := ""
	if o.concurrent {
		order = fmt.Sprintf(" (alongside the merged check, then waited %v)", o.wait.Round(time.Millisecond))
	}
	return fmt.Sprintf("rechecked %d files with their own source set's settings in %v%s: %d gated files now authoritative, %d now gated on a missing opt-in, %d on their own JVM target, %d kept the merged verdict",
		o.rechecked, o.duration.Round(time.Millisecond), order, o.newlyAuthoritative, o.newlyGated, o.targetGated, o.kept)
}
