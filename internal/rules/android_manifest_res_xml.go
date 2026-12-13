package rules

import (
	"path/filepath"
	"sort"

	api "github.com/kaeawc/krit/internal/rules/api"
)

// manifestResXMLRuleIDs are the manifest rules that read res/xml files beyond the manifest module's own non-test res
// directories: the network security config family and MissingIntentFilterForMediaSearch (nscConfigFiles),
// LocaleConfigMissing (localeConfigResourceExists) and MissingMediaBrowserServiceIntentFilter
// (automotiveDescriptorUsesMedia).
var manifestResXMLRuleIDs = map[string]bool{
	nscIssue: true, nscExpiry: true, nscBackupPin: true, nscUserCerts: true, "LocaleConfigMissing": true,
	"MissingIntentFilterForMediaSearch": true, "MissingMediaBrowserServiceIntentFilter": true,
}

// ReadsManifestResXML reports whether an active rule reads res/xml files of sibling source sets, test ones included.
func ReadsManifestResXML(active []*api.Rule) bool {
	for _, r := range active {
		if r != nil && manifestResXMLRuleIDs[r.ID] {
			return true
		}
	}
	return false
}

// ManifestResXMLFiles lists the res*/xml*/*.xml files of every directory beside the manifest's directory, the
// manifest's own included, which covers what nscConfigFiles and localeConfigResourceExists read: for
// src/main/AndroidManifest.xml that is every source set's, and for a manifest at a module root
// localeConfigResourceExists also looks in the module's sibling directories. A caller that hashes the list notices
// a file being created, removed or edited.
func ManifestResXMLFiles(manifestPath string) []string {
	dir := filepath.Dir(manifestPath)
	files, _ := filepath.Glob(filepath.Join(filepath.Dir(dir), "*", "res*", "xml*", "*.xml"))
	sort.Strings(files)
	return files
}
