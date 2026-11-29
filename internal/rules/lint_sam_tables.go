package rules

// lintSamRemoval is a row of lint_sam_tables_gen.go (tools/lintdata/regen-sam-tables.sh): an SDK method that removes
// the instance passed for one of its functional-interface parameters.
type lintSamRemoval struct {
	Class  string // qualified declaring class, nested classes joined with '.'
	Params int
	Param  int    // index of the functional-interface parameter
	Sam    string // its qualified interface type
}
