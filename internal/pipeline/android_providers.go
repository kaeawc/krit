package pipeline

import (
	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/rules"
	api "github.com/kaeawc/krit/internal/rules/api"
)

// AndroidProjectProviders bundles the async scan futures for manifests,
// resources, and icons so IndexPhase can start them in parallel with
// Kotlin parsing and AndroidPhase can await them once the per-file pass
// is done.
type AndroidProjectProviders struct {
	project *android.Project
	deps    rules.AndroidDataDependency

	valuesFutures map[string]*android.ResourceScanFuture
	layoutFutures map[string]*android.ResourceScanFuture
	iconFutures   map[string]*android.IconScanFuture
}

// NewAndroidProjectProviders constructs a provider bundle for the given
// Android project and rule dependency mask. The bundle's futures are
// created (but not started) and sized via maxWorkers — call Start() to
// kick them off. measureCPU makes the scans report their CPU time for perf;
// it locks every scan goroutine to an OS thread, so pass it only when the perf
// tracker is on.
func NewAndroidProjectProviders(project *android.Project, deps rules.AndroidDataDependency, maxWorkers int, measureCPU bool) *AndroidProjectProviders {
	p := &AndroidProjectProviders{
		project:       project,
		deps:          deps,
		valuesFutures: make(map[string]*android.ResourceScanFuture),
		layoutFutures: make(map[string]*android.ResourceScanFuture),
		iconFutures:   make(map[string]*android.IconScanFuture),
	}
	if project == nil {
		return p
	}
	resourceWorkers := androidProviderWorkerCount(maxWorkers)
	iconWorkers := androidIconProviderWorkerCount(maxWorkers)
	resourceLimiter := make(chan struct{}, androidProviderStartConcurrency(maxWorkers))
	iconLimiter := make(chan struct{}, androidIconProviderStartConcurrency(maxWorkers))
	// The layout and values of every module's other source sets are scanned with its main ones (#2186).
	var scanDirs []string
	if deps&(rules.AndroidDepValues|rules.AndroidDepLayout) != 0 {
		scanDirs = resDirGroupsOf(project.ResDirs).dirs
	}
	if deps&rules.AndroidDepValues != 0 {
		valueKinds := androidValuesScanKinds(deps)
		for _, resDir := range scanDirs {
			p.valuesFutures[resDir] = android.NewValuesScanFuture(resDir, resourceLimiter, valueKinds, resourceWorkers).MeasureCPU(measureCPU)
		}
	}
	if deps&rules.AndroidDepLayout != 0 {
		for _, resDir := range scanDirs {
			p.layoutFutures[resDir] = android.NewLayoutScanFuture(resDir, resourceLimiter, resourceWorkers).MeasureCPU(measureCPU)
		}
	}
	if deps&rules.AndroidDepIcons != 0 {
		for _, resDir := range project.ResDirs {
			p.iconFutures[resDir] = android.NewIconScanFuture(resDir, iconLimiter, iconWorkers).MeasureCPU(measureCPU)
		}
	}
	return p
}

// Start kicks off every registered scan future. Safe to call on a nil
// receiver.
func (p *AndroidProjectProviders) Start() {
	if p == nil {
		return
	}
	for _, future := range p.valuesFutures {
		future.Start()
	}
	for _, future := range p.layoutFutures {
		future.Start()
	}
	for _, future := range p.iconFutures {
		future.Start()
	}
}

func (p *AndroidProjectProviders) values(resDir string) *android.ResourceScanFuture {
	if p == nil {
		return nil
	}
	return p.valuesFutures[resDir]
}

func (p *AndroidProjectProviders) layout(resDir string) *android.ResourceScanFuture {
	if p == nil {
		return nil
	}
	return p.layoutFutures[resDir]
}

func (p *AndroidProjectProviders) icon(resDir string) *android.IconScanFuture {
	if p == nil {
		return nil
	}
	return p.iconFutures[resDir]
}

// CollectAndroidDependenciesV2 reads AndroidDeps directly from
// api.Rule.AndroidDeps.
func CollectAndroidDependenciesV2(activeRules []*api.Rule) rules.AndroidDataDependency {
	var deps rules.AndroidDataDependency
	for _, r := range activeRules {
		if r == nil {
			continue
		}
		deps |= rules.AndroidDataDependency(r.AndroidDeps)
	}
	return deps
}

func androidProviderWorkerCount(maxWorkers int) int {
	if maxWorkers < 1 {
		return 1
	}
	workers := maxWorkers / 4
	if workers < 2 && maxWorkers >= 8 {
		workers = 2
	}
	if workers < 1 {
		workers = 1
	}
	if workers > 4 {
		workers = 4
	}
	return workers
}

func androidIconProviderWorkerCount(maxWorkers int) int {
	if maxWorkers >= 16 {
		return 2
	}
	return 1
}

func androidProviderStartConcurrency(maxWorkers int) int {
	if maxWorkers >= 8 {
		return 2
	}
	return 1
}

func androidIconProviderStartConcurrency(_ int) int {
	return 1
}

func androidValuesScanKinds(deps rules.AndroidDataDependency) android.ValuesScanKind {
	var kinds android.ValuesScanKind
	if deps&rules.AndroidDepValuesStrings != 0 {
		kinds |= android.ValuesScanStrings
	}
	if deps&rules.AndroidDepValuesDimensions != 0 {
		kinds |= android.ValuesScanDimensions
	}
	if deps&rules.AndroidDepValuesPlurals != 0 {
		kinds |= android.ValuesScanPlurals
	}
	if deps&rules.AndroidDepValuesArrays != 0 {
		kinds |= android.ValuesScanArrays
	}
	if deps&rules.AndroidDepValuesExtraText != 0 {
		kinds |= android.ValuesScanExtraText
	}
	if deps&rules.AndroidDepValuesAliasItems != 0 {
		kinds |= android.ValuesScanAliasItems
	}
	if deps&rules.AndroidDepValuesTypography != 0 {
		kinds |= android.ValuesScanTypography
	}
	return kinds
}
