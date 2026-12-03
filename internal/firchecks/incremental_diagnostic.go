package firchecks

import (
	"fmt"
	"strings"
)

// incrementalFIRDiagnostic reports planner status, environment opt-out,
// compiler errors, and snapshot persistence in that precedence order. A full
// plan says whether it left a snapshot for the next check, and why not, as
// krit-fir reports it; from a krit-fir that does not, a full compile with
// gated files is reported as leaving none. Without a plan, an explicit
// environment opt-out precedes response-backed error telemetry, and
// --no-cache is appended last.
func incrementalFIRDiagnostic(result *Result, noCache bool, environment string) string {
	if result == nil {
		return ""
	}
	message := ""
	plan := result.Incremental
	switch strings.ToLower(strings.TrimSpace(environment)) {
	case "0", "false", "off":
		if plan == nil {
			message = "incremental FIR off: KRIT_FIR_INCREMENTAL=" + strings.TrimSpace(environment)
		}
	}
	if message == "" && (plan == nil || plan.Path == "full") {
		switch {
		case plan != nil && strings.HasPrefix(plan.Snapshot, "none"):
			// krit-fir says why the full check left no snapshot (#1599).
			message = "incremental FIR off: " + plan.String() + "; no snapshot: " + strings.TrimPrefix(strings.TrimPrefix(plan.Snapshot, "none"), ": ")
		case plan != nil && plan.Snapshot != "":
			message = "incremental FIR: " + plan.String() + "; snapshot " + plan.Snapshot
		case plan != nil && plan.Reason != "tiered_rules" && result.incrementalErrorFiles > 0:
			// A krit-fir that does not report its snapshot: errors are the likely cause.
			message = "incremental FIR off: " + compilerErrorFilesDiagnostic(result.incrementalErrorFiles) + ", no snapshot"
		case plan != nil:
			message = "incremental FIR: " + plan.String()
		case result.responseApplied && result.incrementalErrorFiles > 0:
			message = "incremental FIR: " + compilerErrorFilesDiagnostic(result.incrementalErrorFiles) + " (planner telemetry unavailable)"
		}
	}
	if noCache {
		if message != "" {
			message += "; "
		}
		message += "incremental FIR snapshot persistence off: --no-cache"
	}
	return message
}

func compilerErrorFilesDiagnostic(count int) string {
	noun := "files"
	if count == 1 {
		noun = "file"
	}
	return fmt.Sprintf("%d requested %s gated by compiler errors", count, noun)
}

// snapshotBuildFailedPrefix starts the Snapshot detail krit-fir reports when its backend failed to build the
// incremental snapshot (AnalysisSession's "building it failed: <exception>: <message>").
const snapshotBuildFailedPrefix = "none: building it failed"

// snapshotFailureWarning is the one-line default-output warning for a full check whose snapshot krit-fir could not
// build: every later scan then pays the full FIR check again, which the --perf attribute alone never told the user
// (#2132). "" when the check left a snapshot or declined to for another reason (compile errors, an opt-out), which
// the verbose diagnostic already explains.
func snapshotFailureWarning(result *Result) string {
	if result == nil || result.Incremental == nil || !strings.HasPrefix(result.Incremental.Snapshot, snapshotBuildFailedPrefix) {
		return ""
	}
	reason := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(result.Incremental.Snapshot, snapshotBuildFailedPrefix), ":"))
	if reason == "" {
		return "warning: incremental FIR is off: krit-fir could not build its snapshot, so every --fir scan is a full check"
	}
	return "warning: incremental FIR is off: krit-fir could not build its snapshot, so every --fir scan is a full check (" + reason + ")"
}
