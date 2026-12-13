package pipeline

import (
	"github.com/kaeawc/krit/internal/cache"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

func CanParseOnlyCacheMisses(activeRules []*api.Rule, cacheResult *cache.Result, useCache bool, allowCrossFileDelta bool, allowResourceSourceDelta bool) bool {
	if !useCache || cacheResult == nil || cacheResult.TotalCached == 0 {
		return false
	}
	return !RulesNeedParsedSource(activeRules, allowCrossFileDelta, allowResourceSourceDelta)
}

func CacheMissPaths(paths []string, cacheResult *cache.Result) []string {
	if cacheResult == nil || len(cacheResult.CachedPaths) == 0 {
		return append([]string(nil), paths...)
	}
	capHint := len(paths) - len(cacheResult.CachedPaths)
	if capHint < 0 {
		capHint = 0
	}
	misses := make([]string, 0, capHint)
	for _, path := range paths {
		if !cacheResult.CachedPaths[path] {
			misses = append(misses, path)
		}
	}
	return misses
}

// ParsedSourceBlockReason names the first active rule that makes
// RulesNeedParsedSource true, for the warm-path verbose log; "unknown" only
// when nothing does.
func ParsedSourceBlockReason(activeRules []*api.Rule, allowCrossFileWithoutParsed bool, allowResourceSourceWithoutParsed bool) string {
	if reason := parsedSourceReason(activeRules, allowCrossFileWithoutParsed, allowResourceSourceWithoutParsed, false); reason != "" {
		return reason
	}
	return "unknown"
}

func RulesNeedParsedSource(activeRules []*api.Rule, allowCrossFileWithoutParsed bool, allowResourceSourceWithoutParsed bool) bool {
	return parsedSourceReason(activeRules, allowCrossFileWithoutParsed, allowResourceSourceWithoutParsed, false) != ""
}

// parsedSourceReason returns why the active rules need every file parsed
// on a warm run, or "" when parsing only the cache misses is enough. The gate
// and its log both read it, so the log cannot say "unknown" for a gate
// that fired (#1957). resolverFromTypeIndex reports that the run can give
// the resolver every unparsed file's declarations from the type-index cache
// (#1803), so resolver rules alone do not need a full parse.
func parsedSourceReason(activeRules []*api.Rule, allowCrossFileWithoutParsed bool, allowResourceSourceWithoutParsed bool, resolverFromTypeIndex bool) string {
	for _, ru := range activeRules {
		if ru == nil {
			continue
		}
		if resourceBackedSourceRule(ru) && !allowResourceSourceWithoutParsed {
			return ru.ID + " needs resource-backed source"
		}
		if (ru.Needs.Has(api.NeedsResolver) || ru.OptionalResolver) && !resolverFromTypeIndex {
			// The resolver is indexed from the parsed files; built from the
			// cache misses alone it lacks every unchanged file's
			// declarations, and a re-analyzed file resolves differently
			// than on a cold run (#1778).
			return ru.ID + " needs the type resolver"
		}
	}
	for _, ru := range activeRules {
		if ru == nil {
			continue
		}
		switch {
		case !allowCrossFileWithoutParsed && ru.Needs.Has(api.NeedsParsedFiles):
			return ru.ID + " needs parsed files"
		case !allowCrossFileWithoutParsed && ru.Needs.Has(api.NeedsCrossFile):
			return ru.ID + " needs cross-file source"
		case ru.Needs.Has(api.NeedsAggregate):
			return ru.ID + " is aggregate"
		case ru.Needs.Has(api.NeedsModuleIndex):
			// NeedsModuleIndex rules (ModuleDeadCode, PackageDependencyCycle,
			// VersionCatalogUnused, ...) build their per-module index from
			// parseResult.SourceFiles(). On a warm rerun with no source
			// changes the cache-miss-only parse path leaves SourceFiles
			// empty, the per-module ModuleFiles map ends up empty, and the
			// module-aware phase silently emits zero findings even though
			// the cached global code index still holds every symbol. Treat
			// module-aware rules as needing parsed source so the warm path
			// re-parses on rerun.
			return ru.ID + " needs the module index"
		}
	}
	for _, ru := range activeRules {
		if ru != nil && api.NeedsJavaFacts([]*api.Rule{ru}) {
			return ru.ID + " needs Java semantic facts"
		}
	}
	return ""
}

func RulesNeedCrossOrParsedFiles(activeRules []*api.Rule) bool {
	for _, ru := range activeRules {
		if ru == nil {
			continue
		}
		if ru.Needs.Has(api.NeedsCrossFile) || ru.Needs.Has(api.NeedsParsedFiles) {
			return true
		}
	}
	return false
}

func RulesNeedAndroidProject(activeRules []*api.Rule) bool {
	for _, ru := range activeRules {
		if ru == nil {
			continue
		}
		if ru.AndroidDeps != 0 ||
			ru.Needs.Has(api.NeedsManifest) ||
			ru.Needs.Has(api.NeedsResources) ||
			ru.Needs.Has(api.NeedsGradle) {
			return true
		}
	}
	return false
}

func RulesNeedProjectModel(activeRules []*api.Rule) bool {
	if RulesNeedAndroidProject(activeRules) {
		return true
	}
	for _, ru := range activeRules {
		if ru == nil {
			continue
		}
		if ru.NeedsLibraryFacts || ru.JavaFacts != nil {
			return true
		}
	}
	return false
}

func ClassifyCrossFileNeeds(activeRules []*api.Rule) (hasIndexBacked, hasParsedFiles, hasModuleAware bool) {
	for _, ru := range activeRules {
		if ru == nil {
			continue
		}
		if ru.Needs.Has(api.NeedsParsedFiles) {
			hasParsedFiles = true
			continue
		}
		if ru.Needs.Has(api.NeedsCrossFile) {
			hasIndexBacked = true
		}
	}
	for _, ru := range activeRules {
		if ru != nil && ru.Needs.Has(api.NeedsModuleIndex) {
			hasModuleAware = true
			break
		}
	}
	return
}

func CachedHashesOrNil(result *cache.Result) map[string]string {
	if result == nil || len(result.CachedHashes) == 0 {
		return nil
	}
	return result.CachedHashes
}

func HasResourceSourceRules(activeRules []*api.Rule) bool {
	for _, ru := range activeRules {
		if resourceBackedSourceRule(ru) {
			return true
		}
	}
	return false
}

func resourceBackedSourceRule(ru *api.Rule) bool {
	if ru == nil || !ru.Needs.Has(api.NeedsResources) || len(ru.NodeTypes) == 0 {
		return false
	}
	for _, lang := range api.RuleLanguages(ru) {
		if lang != scanner.LangXML {
			return true
		}
	}
	return false
}
