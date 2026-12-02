package scan

import (
	"bytes"
	"strings"
	"testing"
)

func TestNoTypeInferenceAliasWarnsAndSetsNoTypeOracle(t *testing.T) {
	f := freshScanFlags(t)
	*f.NoTypeInfer = true
	var buf bytes.Buffer
	applyNoTypeInferenceAlias(f, &buf)
	if !*f.NoTypeOracle {
		t.Fatal("--no-type-inference must set NoTypeOracle")
	}
	if got := buf.String(); !strings.Contains(got, "--no-type-inference is deprecated") || !strings.Contains(got, "--no-type-oracle") {
		t.Fatalf("deprecation warning = %q", got)
	}
}

func TestNoTypeOracleDoesNotWarn(t *testing.T) {
	f := freshScanFlags(t)
	*f.NoTypeOracle = true
	var buf bytes.Buffer
	applyNoTypeInferenceAlias(f, &buf)
	if buf.Len() != 0 || !*f.NoTypeOracle {
		t.Fatalf("--no-type-oracle must not warn; stderr=%q", buf.String())
	}
	f = freshScanFlags(t)
	applyNoTypeInferenceAlias(f, &buf)
	if buf.Len() != 0 || *f.NoTypeOracle {
		t.Fatal("no flags: no warning, oracle stays on")
	}
}

// Both spellings reach the findings-bundle key and the daemon request with the
// same value, so neither cache key nor delegation can tell them apart.
func TestNoTypeInferenceAliasMatchesNoTypeOracle(t *testing.T) {
	old, neu := freshScanFlags(t), freshScanFlags(t)
	*old.NoTypeInfer = true
	applyNoTypeInferenceAlias(old, &bytes.Buffer{})
	*neu.NoTypeOracle = true
	applyNoTypeInferenceAlias(neu, &bytes.Buffer{})
	if *old.NoTypeOracle != *neu.NoTypeOracle {
		t.Fatal("alias and new flag disagree")
	}
	if a, b := buildDaemonAnalyzeArgs(old, nil), buildDaemonAnalyzeArgs(neu, nil); a.NoTypeOracle != b.NoTypeOracle || !a.NoTypeOracle {
		t.Fatalf("daemon NoTypeOracle old=%v new=%v", a.NoTypeOracle, b.NoTypeOracle)
	}
}
