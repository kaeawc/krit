package output

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/kaeawc/krit/internal/scanner"
)

// Findings kept by --keep-unverified carry their marker in every columnar
// formatter, and findings without one are unchanged (#1755).
func TestFormattersReportUnverifiedMarker(t *testing.T) {
	cols := scanner.CollectFindings([]scanner.Finding{
		{File: "A.kt", Line: 1, Col: 1, RuleSet: "potential-bugs", Rule: "UselessElvisOnNonNull", Severity: "warning", Message: "elvis", Confidence: 0.4, Verification: scanner.VerificationUnverified},
		{File: "A.kt", Line: 2, Col: 1, RuleSet: "style", Rule: "MagicNumber", Severity: "warning", Message: "magic", Confidence: 0.9},
	})

	var plain bytes.Buffer
	FormatPlainColumns(&plain, &cols)
	if !strings.Contains(plain.String(), "elvis (unverified)\n") || strings.Contains(plain.String(), "magic (unverified)") {
		t.Errorf("plain output:\n%s", plain.String())
	}

	var checkstyle bytes.Buffer
	FormatCheckstyleColumns(&checkstyle, &cols)
	if strings.Count(checkstyle.String(), `verification="unverified"`) != 1 || !strings.Contains(checkstyle.String(), `confidence="0.40" verification="unverified"/>`) {
		t.Errorf("checkstyle output:\n%s", checkstyle.String())
	}

	var jsonOut bytes.Buffer
	if err := FormatJSONColumns(&jsonOut, &cols, "test", 0, 0, time.Time{}, nil, nil, nil, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if strings.Count(strings.ReplaceAll(jsonOut.String(), " ", ""), `"verification":"unverified"`) != 1 {
		t.Errorf("JSON output:\n%s", jsonOut.String())
	}

	var sarif bytes.Buffer
	if err := FormatSARIFColumns(&sarif, &cols, "test"); err != nil {
		t.Fatal(err)
	}
	if strings.Count(strings.ReplaceAll(sarif.String(), " ", ""), `"unverified":true`) != 1 {
		t.Errorf("SARIF output:\n%s", sarif.String())
	}
}
