package output

import (
	"fmt"
	"strings"
)

// FirCoverage is how much of a scan the FIR pass could analyze: the files
// whose FIR verdict is authoritative, the files it gated (a compiler error or
// crash, so Go's findings stand), and the files outside every JVM
// compilation. It is reported as summary.fir in JSON and as
// runs[0].properties.fir in SARIF, so CI can chart and gate on it.
type FirCoverage struct {
	Authoritative int `json:"authoritative"`
	Gated         int `json:"gated"`
	Excluded      int `json:"excluded"`
	// Withheld is the number of Go findings of FIR-required rules dropped
	// because FIR had no verdict for their file (fir.requireAuthoritativeRules).
	Withheld int `json:"withheld,omitempty"`
	// KeptUnverified is the number of those findings reported with the
	// unverified marker instead of withheld (--keep-unverified). A finding
	// counts in Withheld or KeptUnverified, never both.
	KeptUnverified int `json:"keptUnverified,omitempty"`
	// OutsidePR counts the files PR mode (--diff) left to Go: only the
	// changed files are checked, every other file keeps Go's verdict.
	OutsidePR int `json:"outsidePr,omitempty"`
	// TopCauses are the most common gating reasons, most frequent first.
	// Unresolved references are grouped by the package prefix of the import
	// that names them, so a missing library shows up as one cause.
	TopCauses []FirGatingCause `json:"topCauses,omitempty"`
}

// FirGatingCause is one gating reason and the number of files it gated.
type FirGatingCause struct {
	Cause string `json:"cause"`
	Count int    `json:"count"`
}

// Ratio is the share of the checked files (authoritative plus gated) whose
// verdict is authoritative; 1 when FIR checked no file.
func (c FirCoverage) Ratio() float64 {
	checked := c.Authoritative + c.Gated
	if checked == 0 {
		return 1
	}
	return float64(c.Authoritative) / float64(checked)
}

// maxCausesInLine bounds the causes the one-line summary names.
const maxCausesInLine = 3

// FirCoverageLine is the non-verbose stderr summary of a scan in which FIR
// gated or withheld files or PR mode left files to Go, or "" otherwise.
func FirCoverageLine(c FirCoverage) string {
	if c.Gated == 0 && c.Withheld == 0 && c.KeptUnverified == 0 && c.OutsidePR == 0 {
		return ""
	}
	checked := c.Authoritative + c.Gated
	pr := ""
	if c.OutsidePR > 0 {
		pr = fmt.Sprintf(" (PR mode: %s unchanged files keep Go's verdict)", groupThousands(c.OutsidePR))
	}
	if c.Gated == 0 && c.Withheld == 0 && c.KeptUnverified == 0 {
		return fmt.Sprintf("FIR analyzed %s of %s changed files%s.", groupThousands(c.Authoritative), groupThousands(checked), pr)
	}
	line := fmt.Sprintf("FIR analyzed %s of %s files (%.0f%%); %s gated by compile errors, so Go-only findings stand for them",
		groupThousands(c.Authoritative), groupThousands(checked), 100*c.Ratio(), groupThousands(c.Gated))
	if c.Withheld > 0 {
		line += fmt.Sprintf(", except %s withheld for FIR-required rules", groupThousands(c.Withheld))
	}
	if c.KeptUnverified > 0 {
		line += fmt.Sprintf(", %s findings of FIR-required rules kept and marked unverified", groupThousands(c.KeptUnverified))
	}
	line += pr
	if len(c.TopCauses) > 0 {
		var causes []string
		for i, cause := range c.TopCauses {
			if i == maxCausesInLine {
				break
			}
			causes = append(causes, fmt.Sprintf("%s x%s", cause.Cause, groupThousands(cause.Count)))
		}
		line += " (top causes: " + strings.Join(causes, ", ") + ")"
	}
	return line + ". Run with -v for the list."
}

func groupThousands(n int) string {
	s := fmt.Sprint(n)
	if n < 0 {
		return "-" + groupThousands(-n)
	}
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}
