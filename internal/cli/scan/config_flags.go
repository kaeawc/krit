package scan

import "flag"

// configFlags are the scan flags that choose or check the configuration a scan
// reads: krit.yml, an imported detekt config and .editorconfig. A new config
// source flag adds its field and registration here (#2198).
type configFlags struct {
	Config         *string
	DetektConfig   *string
	NoDetektConfig *bool
	EditorConfig   *bool
	ValidateConfig *bool
}

func (g *configFlags) register(fs *flag.FlagSet) {
	g.Config = fs.String("config", "", "Path to YAML config file (default: auto-detect krit.yml or .krit.yml)")
	g.DetektConfig = fs.String("detekt-config", "", "Import this detekt.yml under krit.yml (default: auto-discover config/detekt/detekt.yml, detekt.yml, .detekt.yml)")
	g.NoDetektConfig = fs.Bool("no-detekt-config", false, "Do not import a detekt config, even when one is auto-discoverable")
	g.EditorConfig = fs.Bool("enable-editorconfig", false, "Read .editorconfig for max_line_length, indent_size, etc. Runs in-process")
	g.ValidateConfig = fs.Bool("validate-config", false, "Validate config file and exit")
}
