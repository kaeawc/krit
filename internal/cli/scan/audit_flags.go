package scan

import "flag"

// auditFlags are the scan flags that sample or audit findings per rule
// (--sample-rule, --rule-audit) instead of printing a normal report. A new
// audit or sampling flag adds its field and registration here (#2198).
type auditFlags struct {
	SampleRule       *string
	SampleCount      *int
	SampleContext    *int
	RuleAudit        *bool
	RuleAuditMin     *int
	RuleAuditDetails *int
	RuleAuditSamples *int
	RuleAuditContext *int
	RuleAuditCluster *string
}

func (g *auditFlags) register(fs *flag.FlagSet) {
	g.SampleRule = fs.String("sample-rule", "", "Sample findings for a rule (suppresses normal output)")
	g.SampleCount = fs.Int("sample-count", 10, "Number of finding samples to print for --sample-rule")
	g.SampleContext = fs.Int("sample-context", 3, "Source context lines shown above/below each --sample-rule sample")
	g.RuleAudit = fs.Bool("rule-audit", false, "Print a prioritized per-rule audit of findings (count, existing experiment, sample) and exit")
	g.RuleAuditMin = fs.Int("rule-audit-min-findings", 1, "Minimum findings for a rule to appear in --rule-audit")
	g.RuleAuditDetails = fs.Int("rule-audit-details", 5, "Number of top unexperimented rules to print samples for in --rule-audit")
	g.RuleAuditSamples = fs.Int("rule-audit-samples", 2, "Samples per rule printed in the --rule-audit details section")
	g.RuleAuditContext = fs.Int("rule-audit-context", 2, "Source context lines above/below each --rule-audit sample")
	g.RuleAuditCluster = fs.String("rule-audit-cluster", "", "Filter --rule-audit to rules whose cluster label contains this substring (e.g. 'res/', 'manifest', 'kt')")
}
