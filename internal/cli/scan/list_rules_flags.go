package scan

import "flag"

// listRulesFlags are the scan flags of --list-rules and its filters. A new
// rule-listing filter adds its field and registration here (#2198).
type listRulesFlags struct {
	List         *bool
	ListRulesCWE *string
	Maturity     *string
}

func (g *listRulesFlags) register(fs *flag.FlagSet) {
	g.List = fs.Bool("list-rules", false, "List all rules (add -v to show fixable)")
	g.ListRulesCWE = fs.String("cwe", "", "Filter --list-rules by taxonomy ID (CWE/OWASP/SEI-CERT/MITRE; case-insensitive)")
	g.Maturity = fs.String("maturity", "", "With --list-rules: filter to rules whose Maturity matches (stable, experimental, or deprecated)")
}
