package firchecks

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/output"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// A gated file's UselessElvisOnNonNull Go finding is dropped by default. With
// --keep-unverified it is reported with the unverified marker in JSON and
// SARIF, its confidence halved, and summary.fir counts it as kept-unverified
// rather than withheld (#1755).
func TestRunPassKeepUnverifiedReportsWithheldFindingsWithMarker(t *testing.T) {
	const rule = "UselessElvisOnNonNull"
	p := newVerdictProject(t, map[string]string{
		"Clean.kt": "fun f(s: String) = s ?: \"\"\n",
		"Gated.kt": "fun g(s: String) = s ?: missing()\n",
	}, nil)
	gatedGo := p.at("Gated.kt", "s ?: missing()", rule, "go: elvis on non-null")
	gatedGo.Confidence = 0.8
	base := []scanner.Finding{gatedGo}
	run := func(keep bool) ([]scanner.Finding, output.FirCoverage) {
		t.Helper()
		checker := NewFakeFirChecker()
		checker.Rules = []string{rule}
		checker.ErrorFiles = map[string]string{p.abs("Gated.kt"): "Unresolved reference 'missing'."}
		var cov output.FirCoverage
		got := RunPass(PassOptions{
			Enabled: true, Checker: checker, ActiveRules: []*api.Rule{{ID: rule}},
			ParsedFiles: p.files(), KotlinPaths: []string{"Clean.kt", "Gated.kt"},
			KeepUnverified: keep,
			OnCoverage:     func(c output.FirCoverage) { cov = c },
		}, base)
		return got, cov
	}

	got, cov := run(false)
	if len(got) != 0 || cov.Withheld != 1 || cov.KeptUnverified != 0 {
		t.Fatalf("default: got %v, withheld %d, kept %d; want the finding withheld", describe(got), cov.Withheld, cov.KeptUnverified)
	}

	got, cov = run(true)
	if len(got) != 1 || cov.Withheld != 0 || cov.KeptUnverified != 1 {
		t.Fatalf("--keep-unverified: got %v, withheld %d, kept %d; want the finding kept", describe(got), cov.Withheld, cov.KeptUnverified)
	}
	kept := got[0]
	if kept.Verification != scanner.VerificationUnverified || kept.Confidence != 0.4 || kept.Message != gatedGo.Message || kept.Line != gatedGo.Line {
		t.Fatalf("kept finding = %+v; want Go's finding marked unverified with confidence 0.4", kept)
	}

	cols := scanner.CollectFindings(got)
	var jsonOut bytes.Buffer
	if err := output.FormatJSONColumnsWithOptions(&jsonOut, &cols, "test", 0, 0, time.Time{}, nil, nil, nil, nil, nil, nil, output.JSONOptions{FirCoverage: &cov}); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Findings []struct {
			Rule         string  `json:"rule"`
			Confidence   float64 `json:"confidence"`
			Verification string  `json:"verification"`
		} `json:"findings"`
		Summary struct {
			Fir struct {
				Withheld       int `json:"withheld"`
				KeptUnverified int `json:"keptUnverified"`
			} `json:"fir"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(jsonOut.Bytes(), &report); err != nil {
		t.Fatalf("%v\n%s", err, jsonOut.String())
	}
	if len(report.Findings) != 1 || report.Findings[0].Verification != "unverified" || report.Findings[0].Confidence != 0.4 {
		t.Fatalf("JSON findings = %+v; want one unverified finding\n%s", report.Findings, jsonOut.String())
	}
	if report.Summary.Fir.Withheld != 0 || report.Summary.Fir.KeptUnverified != 1 {
		t.Fatalf("JSON summary.fir = %+v; want keptUnverified 1, withheld 0", report.Summary.Fir)
	}

	var sarifOut bytes.Buffer
	if err := output.FormatSARIFColumnsReport(&sarifOut, &cols, "test", output.SARIFOptions{FirCoverage: &cov}); err != nil {
		t.Fatal(err)
	}
	var sarif struct {
		Runs []struct {
			Results []struct {
				Properties struct {
					Unverified bool `json:"unverified"`
				} `json:"properties"`
			} `json:"results"`
			Properties struct {
				Fir output.FirCoverage `json:"fir"`
			} `json:"properties"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(sarifOut.Bytes(), &sarif); err != nil {
		t.Fatalf("%v\n%s", err, sarifOut.String())
	}
	if len(sarif.Runs) != 1 || len(sarif.Runs[0].Results) != 1 || !sarif.Runs[0].Results[0].Properties.Unverified {
		t.Fatalf("SARIF result lacks properties.unverified:\n%s", sarifOut.String())
	}
	if sarif.Runs[0].Properties.Fir.KeptUnverified != 1 || sarif.Runs[0].Properties.Fir.Withheld != 0 {
		t.Fatalf("SARIF fir coverage = %+v; want keptUnverified 1", sarif.Runs[0].Properties.Fir)
	}
}

// Only the findings the policy would withhold are marked: findings of other
// rules in the gated file, and FIR-required findings where FIR crashed, stand
// unmarked.
func TestApplyVerdictKeepUnverifiedMarksOnlyWithheldFindings(t *testing.T) {
	const (
		gated    = "/src/Gated.kt"
		crashed  = "/src/Crashed.kt"
		required = "UnsafeCast"
	)
	got, stats := ApplyVerdict(VerdictInput{
		Go: []scanner.Finding{
			{File: gated, Line: 1, Rule: required},
			{File: gated, Line: 2, Rule: "Other", Confidence: 0.9},
			{File: crashed, Line: 3, Rule: required, Confidence: 0.9},
		},
		FIR: &Result{
			Rules:      []string{required, "Other"},
			ErrorFiles: map[string]string{gated: "Unresolved reference 'x'."},
			Crashed:    map[string]string{crashed: "internal error"},
		},
		Requested:            []string{gated, crashed},
		RequireAuthoritative: map[string]bool{required: true},
		KeepUnverified:       true,
	})
	if len(got) != 3 {
		t.Fatalf("got %v; want every Go finding kept", describe(got))
	}
	for _, f := range got {
		wantMarked := f.File == gated && f.Rule == required
		if (f.Verification == scanner.VerificationUnverified) != wantMarked {
			t.Errorf("%s:%d %s verification = %q; marked = %v", f.File, f.Line, f.Rule, f.Verification, wantMarked)
		}
		if wantMarked && f.Confidence != 0.5 {
			t.Errorf("unset confidence halved to %v; want 0.5", f.Confidence)
		}
		if !wantMarked && f.Confidence != 0.9 {
			t.Errorf("%s:%d confidence = %v; want it unchanged", f.File, f.Line, f.Confidence)
		}
	}
	if stats.KeptUnverified != 1 || stats.Withheld != 0 || stats.Rules[required].KeptUnverified != 1 {
		t.Fatalf("stats kept %d withheld %d; want 1, 0", stats.KeptUnverified, stats.Withheld)
	}
}

// The verbose summary and the default coverage line report the findings kept
// as unverified.
func TestKeptUnverifiedFindingsAreReported(t *testing.T) {
	stats := VerdictStats{
		Rules:          map[string]*RuleVerdict{"UnsafeCast": {KeptUnverified: 2}},
		GatedFiles:     map[string]string{"/src/A.kt": "Unresolved reference 'x'."},
		KeptUnverified: 2,
	}
	var verbose strings.Builder
	writeVerdictSummary(&verbose, stats)
	for _, line := range []string{
		"rule-errors=0 kept-unverified=2",
		"verbose: FIR verdict: 2 Go findings of FIR-required rules kept as unverified in gated files (--keep-unverified)",
	} {
		if !strings.Contains(verbose.String(), line) {
			t.Fatalf("verbose summary lacks %q:\n%s", line, verbose.String())
		}
	}
	line := output.FirCoverageLine(Coverage(stats, nil))
	if !strings.Contains(line, "2 findings of FIR-required rules kept and marked unverified") || strings.Contains(line, "withheld") {
		t.Fatalf("coverage line %q", line)
	}
}
