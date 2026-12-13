package pipeline

import (
	"encoding/hex"
	"sort"
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/manifest"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/sysres"
)

// manifestSourceFacts lazily derives source-backed facts shared by every manifest in a run. They come from the
// whole source set the run has: the Kotlin files, and the Java files when the run parsed Java. A warm run that
// parsed only its cache misses has the rest parsed first (#2223). A run that did not parse Java does not see Java
// subclasses, as before.
type manifestSourceFacts struct {
	needed                bool
	sources               *resourceRuleSources
	once                  sync.Once
	preferenceActivitySet map[string]bool
	preferenceOK          bool
}

func newManifestSourceFacts(in AndroidInput) *manifestSourceFacts {
	return &manifestSourceFacts{
		needed:  anyRuleNamed(in.ActiveRules, "ExportedPreferenceActivityManifest") && len(in.Project.ManifestPaths) > 0,
		sources: in.resourceRuleSources(),
	}
}

// preferenceActivities returns the facts ExportedPreferenceActivityManifest reads. ok is false when a source file
// the run left out could not be parsed; findings computed from the rest are then not cached.
func (f *manifestSourceFacts) preferenceActivities() (map[string]bool, bool) {
	f.once.Do(func() {
		files, ok := f.sources.sources()
		f.preferenceActivitySet, f.preferenceOK = rules.ComputeActivityPreferenceFactsForRun(files), ok
	})
	return f.preferenceActivitySet, f.preferenceOK
}

// keyFingerprint is the part of every manifest key that covers the sources. When the run parsed every source file
// it is the facts themselves, so an edit that changes no class declaration leaves the keys alone (#2223).
// Otherwise deriving the facts would parse the files the run skipped, so it is the content of every file the facts
// read: SourcePaths, and the parsed files SourcePaths does not list (Java on a run that parsed Java).
func (f *manifestSourceFacts) keyFingerprint() (string, bool) {
	if f.sources.complete() {
		facts, ok := f.preferenceActivities()
		if !ok {
			return "", false
		}
		return "preference-facts\x00" + preferenceFactsFingerprint(facts), true
	}
	fp, ok := f.sources.fingerprint()
	if !ok {
		return "", false
	}
	unlistedFP, ok := resourceSourceSetFingerprint(f.sources.unlisted())
	if !ok {
		return "", false
	}
	return "sources\x00" + fp + "\x00" + unlistedFP, true
}

// preferenceFactsFingerprint hashes every (class, extends PreferenceActivity) pair in FQN order. A class absent from
// the facts falls back to a name match in the rule, so the key covers every class, not only the subclasses.
func preferenceFactsFingerprint(facts map[string]bool) string {
	fqns := make([]string, 0, len(facts))
	for fqn := range facts {
		fqns = append(fqns, fqn)
	}
	sort.Strings(fqns)
	h := hashutil.Hasher().New()
	for _, fqn := range fqns {
		verdict := "0"
		if facts[fqn] {
			verdict = "1"
		}
		_, _ = h.Write([]byte(fqn + "\x00" + verdict + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func anyRuleNamed(active []*api.Rule, id string) bool {
	for _, r := range active {
		if r != nil && r.ID == id {
			return true
		}
	}
	return false
}

// manifestCacheStats counts cache outcomes during the manifest loop.
type manifestCacheStats struct {
	hits   int
	misses int
	skips  int
}

// manifestBundleFingerprint hashes the (path, content-hash) pairs of every
// manifest in the project. This lets a single manifest's cache key invalidate
// when *any* manifest changes — conservative behavior for merge-aware rules
// that can't be told which manifests overlay which without doing the merge.
func (AndroidPhase) manifestBundleFingerprint(paths []string) string {
	h := hashutil.Hasher().New()
	memo := hashutil.Default()
	for _, p := range paths {
		hx, err := memo.HashFile(p, nil)
		if err != nil {
			// Conservative miss-marker: include the path with an
			// "err" sentinel so the bundle fingerprint reflects
			// the failure and entries computed under it don't
			// silently match a later successful read.
			h.Write([]byte(p))
			h.Write([]byte("\x00err\x00"))
			continue
		}
		h.Write([]byte(p))
		h.Write([]byte{0})
		h.Write([]byte(hx))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// runManifestPhase iterates over all manifest paths, parses each (or
// loads cached findings), dispatches manifest rules on miss, and queues
// fresh entries on the writer. Returns accumulated timing durations and
// cache outcome counts.
func (p AndroidPhase) runManifestPhase(in AndroidInput, manifests *parsedManifests, collector *scanner.FindingCollector) (parseDur, ruleDur time.Duration, stats manifestCacheStats) {
	cacheable := in.CacheDir != "" && in.CacheWriter != nil && in.RuleHash != ""
	preferenceFacts := newManifestSourceFacts(in)
	var bundleFP string
	var bundleKey string
	var bundleCollector *scanner.FindingCollector
	var scope *manifestKeyScope
	resDirFPs := in.newResDirFingerprints()
	if cacheable {
		bundleFP = p.manifestBundleFingerprint(in.Project.ManifestPaths)
		for _, path := range in.Project.ManifestPaths {
			bundleFP += "\x00" + in.manifestModuleFP(path, &resDirFPs)
		}
		var shared string
		if preferenceFacts.needed {
			// Source-derived facts feed the manifest findings, so they must key the cache.
			if fp, ok := preferenceFacts.keyFingerprint(); ok {
				shared = fp
			} else {
				cacheable = false
			}
		}
		// Manifest rules read each manifest's build script and the version catalogs its aliases resolve through (an
		// app or a library module), which the module fingerprints above don't cover (#1853). Each manifest's key
		// takes only its own (#1960); the bundle takes every manifest's.
		scope = in.newManifestKeyScope(shared)
		scope.prepare(in.Project.ManifestPaths, sysres.CPUs())
		for _, path := range in.Project.ManifestPaths {
			bundleFP += "\x00" + scope.fingerprint(path)
		}
		bundleKey = in.manifestBundleKey(bundleFP)
		if cached, ok := scanner.LoadAndroidFindings(in.CacheDir, bundleKey); ok {
			collector.AppendColumns(&cached)
			stats.hits = len(in.Project.ManifestPaths)
			return 0, 0, stats
		}
		bundleCollector = scanner.NewFindingCollector(len(in.Project.ManifestPaths) * 4)
	}
	bundleCacheable := true

	memo := hashutil.Default()
	for _, path := range in.Project.ManifestPaths {
		if cacheable {
			contentHash, err := memo.HashFile(path, nil)
			if err != nil {
				stats.skips++
			} else {
				key := in.manifestKey(in.manifestInputFP(path, contentHash, &resDirFPs), scope.fingerprint(path))
				if cached, ok := scanner.LoadAndroidFindings(in.CacheDir, key); ok {
					collector.AppendColumns(&cached)
					bundleCollector.AppendColumns(&cached)
					stats.hits++
					continue
				}
				stats.misses++
				cols, resultCacheable, pdur, rdur := p.runManifestOne(in, path, manifests, preferenceFacts)
				parseDur += pdur
				ruleDur += rdur
				collector.AppendColumns(&cols)
				bundleCollector.AppendColumns(&cols)
				if resultCacheable {
					in.CacheWriter.Save(in.CacheDir, key, cols)
				} else {
					bundleCacheable = false
				}
				continue
			}
		}
		cols, resultCacheable, pdur, rdur := p.runManifestOne(in, path, manifests, preferenceFacts)
		parseDur += pdur
		ruleDur += rdur
		collector.AppendColumns(&cols)
		bundleCacheable = bundleCacheable && resultCacheable
		if bundleCollector != nil {
			bundleCollector.AppendColumns(&cols)
		}
	}
	if bundleKey != "" && bundleCollector != nil && bundleCacheable {
		in.CacheWriter.Save(in.CacheDir, bundleKey, *bundleCollector.Columns())
	}
	return parseDur, ruleDur, stats
}

// runManifestOne does the parse + rule dispatch for a single manifest path.
// Returns the empty FindingColumns when parsing fails.
func (AndroidPhase) runManifestOne(in AndroidInput, path string, manifests *parsedManifests, facts *manifestSourceFacts) (scanner.FindingColumns, bool, time.Duration, time.Duration) {
	parseStart := time.Now()
	manifest, err := manifests.get(path)
	parseDur := time.Since(parseStart)
	if err != nil {
		return scanner.FindingColumns{}, true, parseDur, 0
	}
	factsOK := true
	if facts != nil && facts.needed {
		manifest.ActivityExtendsPreferenceActivity, factsOK = facts.preferenceActivities()
	}
	if in.Dispatcher == nil {
		return scanner.FindingColumns{}, factsOK, parseDur, 0
	}
	ruleStart := time.Now()
	file := &scanner.File{
		Path:     path,
		Language: scanner.LangXML,
		Metadata: manifest,
	}
	installAndroidSuppression(file, in.Dispatcher.ProjectRoot())
	raw, cacheable := in.Dispatcher.RunManifest(file, manifest)
	cols := filterAndroidSuppressedFindings(file, raw)
	return cols, cacheable && factsOK, parseDur, time.Since(ruleStart)
}

// ConvertManifestForRules adapts an android.ConvertedManifest (produced
// by the XML parser) into a rules.Manifest suitable for manifest rules.
func ConvertManifestForRules(m *android.ConvertedManifest) *rules.Manifest {
	rm := &rules.Manifest{
		Path:            m.Path,
		Package:         m.Package,
		MinSDK:          m.MinSDK,
		TargetSDK:       m.TargetSDK,
		UsesPermissions: append([]string(nil), m.UsesPermissions...),
		Permissions:     append([]string(nil), m.Permissions...),

		UsesPermissionMaxSdk: m.UsesPermissionMaxSdk,
		UsesPermissionLines:  m.UsesPermissionLines,
		ToolsIgnoreByLine:    m.ToolsIgnoreByLine,
		RootLine:             m.RootLine,
		PermissionLines:      m.PermissionLines,
	}
	rm.Root = convertManifestNode(m.Root)
	for _, e := range m.UsesPermissionEntries {
		rm.UsesPermissionEntries = append(rm.UsesPermissionEntries, rules.ManifestUsesPermission{
			Name: e.Name, MaxSdk: e.MaxSdk, HasMaxSdk: e.HasMaxSdk, Line: e.Line,
		})
	}
	for _, f := range m.UsesFeatures {
		rm.UsesFeatures = append(rm.UsesFeatures, rules.ManifestUsesFeature{
			Name:        f.Name,
			Required:    f.Required,
			Line:        f.Line,
			GlEsVersion: f.GlEsVersion,
		})
	}

	for _, elem := range m.Elements {
		rm.Elements = append(rm.Elements, rules.ManifestElement{
			Tag:       elem.Tag,
			Line:      elem.Line,
			ParentTag: elem.ParentTag,
		})
	}
	if m.HasUsesSdk {
		rm.UsesSdk = &rules.ManifestElement{
			Tag:       "uses-sdk",
			Line:      m.UsesSdkLine,
			ParentTag: "manifest",
		}
	}

	if m.HasApplication {
		app := &rules.ManifestApplication{
			Line:                  m.AppLine,
			ToolsNode:             m.AppToolsNode,
			AllowBackup:           m.AllowBackup,
			Debuggable:            m.Debuggable,
			LocaleConfig:          m.LocaleConfig,
			SupportsRtl:           m.SupportsRtl,
			ExtractNativeLibs:     m.ExtractNativeLibs,
			Icon:                  m.Icon,
			HasBanner:             m.HasBanner,
			UsesCleartextTraffic:  m.UsesCleartextTraffic,
			FullBackupContent:     m.FullBackupContent,
			DataExtractionRules:   m.DataExtractionRules,
			NetworkSecurityConfig: m.NetworkSecurityConfig,
			LauncherAliasTargets:  m.LauncherAliasTargets,
		}
		for _, activity := range m.Activities {
			app.Activities = append(app.Activities, rules.ManifestComponent{
				Tag:                     activity.Tag,
				Name:                    activity.Name,
				Line:                    activity.Line,
				Exported:                activity.Exported,
				Permission:              activity.Permission,
				HasIntentFilter:         activity.HasIntentFilter,
				ParentTag:               activity.ParentTag,
				IntentFilterActions:     activity.IntentFilterActions,
				IntentFilterCategories:  activity.IntentFilterCategories,
				IntentFilterDataSchemes: activity.IntentFilterDataSchemes,
				IntentFilterDataHosts:   activity.IntentFilterDataHosts,
				ExportedRaw:             activity.ExportedRaw,
				HasBanner:               activity.HasBanner,
				HasNavGraph:             activity.HasNavGraph,
				FirstFilterAction:       activity.FirstFilterAction,
				FirstFilterCategory:     activity.FirstFilterCategory,
			})
		}
		for _, service := range m.Services {
			app.Services = append(app.Services, rules.ManifestComponent{
				Tag:                     service.Tag,
				Name:                    service.Name,
				Line:                    service.Line,
				Exported:                service.Exported,
				Permission:              service.Permission,
				HasIntentFilter:         service.HasIntentFilter,
				ParentTag:               service.ParentTag,
				IntentFilterActions:     service.IntentFilterActions,
				IntentFilterCategories:  service.IntentFilterCategories,
				IntentFilterDataSchemes: service.IntentFilterDataSchemes,
				IntentFilterDataHosts:   service.IntentFilterDataHosts,
				ExportedRaw:             service.ExportedRaw,
				HasNavGraph:             service.HasNavGraph,
				FirstFilterAction:       service.FirstFilterAction,
				FirstFilterCategory:     service.FirstFilterCategory,
			})
		}
		for _, receiver := range m.Receivers {
			var metaEntries []rules.ManifestMetaData
			for _, md := range receiver.MetaDataEntries {
				metaEntries = append(metaEntries, rules.ManifestMetaData{
					Name:     md.Name,
					Value:    md.Value,
					Resource: md.Resource,
				})
			}
			app.Receivers = append(app.Receivers, rules.ManifestComponent{
				Tag:                     receiver.Tag,
				Name:                    receiver.Name,
				Line:                    receiver.Line,
				Exported:                receiver.Exported,
				Permission:              receiver.Permission,
				HasIntentFilter:         receiver.HasIntentFilter,
				ParentTag:               receiver.ParentTag,
				IntentFilterActions:     receiver.IntentFilterActions,
				IntentFilterCategories:  receiver.IntentFilterCategories,
				IntentFilterDataSchemes: receiver.IntentFilterDataSchemes,
				IntentFilterDataHosts:   receiver.IntentFilterDataHosts,
				ExportedRaw:             receiver.ExportedRaw,
				HasNavGraph:             receiver.HasNavGraph,
				FirstFilterAction:       receiver.FirstFilterAction,
				FirstFilterCategory:     receiver.FirstFilterCategory,
				MetaDataEntries:         metaEntries,
			})
		}
		for _, provider := range m.Providers {
			app.Providers = append(app.Providers, rules.ManifestComponent{
				Tag:        provider.Tag,
				Name:       provider.Name,
				Line:       provider.Line,
				Exported:   provider.Exported,
				Permission: provider.Permission,
				ParentTag:  provider.ParentTag,
			})
		}
		rm.Application = app
	}

	return rm
}

// convertManifestNode copies the parsed element tree into the rule-facing manifest model.
func convertManifestNode(n *android.XMLNode) *manifest.Node {
	if n == nil {
		return nil
	}
	out := &manifest.Node{Tag: n.Tag, Line: n.Line, Col: n.Col}
	for _, a := range n.Attrs {
		attr := manifest.Attr{Name: a.Name, Value: a.Value, Line: a.Line, Col: a.Col}
		// The value starts after the opening quote, which sits before the value and the closing quote.
		attr.ValueCol = a.Col + int(a.EndByte-a.StartByte) - len(a.Value) - 1
		out.Attrs = append(out.Attrs, attr)
	}
	for _, c := range n.Children {
		out.Children = append(out.Children, convertManifestNode(c))
	}
	return out
}
