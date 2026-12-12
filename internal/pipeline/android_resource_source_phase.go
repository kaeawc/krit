package pipeline

import (
	"bytes"
	"runtime"
	"sync"
	"time"

	"github.com/kaeawc/krit/internal/android"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/rules"
	"github.com/kaeawc/krit/internal/scanner"
)

// resourceSourceCacheStats counts cache outcomes during the resource-source
// loop, one entry per source file.
type resourceSourceCacheStats struct {
	hits    int
	misses  int
	skips   int
	bundles int
}

// runResourceSourceRules dispatches resource-backed source rules over all
// source files once the merged ResourceIndex is available. Each per-file
// result is cached by (sourceContentHash, mergedResourceIndexFP) so warm
// runs skip the dispatcher entirely for unchanged files.
func (p AndroidPhase) runResourceSourceRules(in AndroidInput, resourceSourceIndexes []*android.ResourceIndex, mergedFP string, collector *scanner.FindingCollector) (time.Duration, resourceSourceCacheStats) {
	var stats resourceSourceCacheStats
	if in.Dispatcher == nil || len(in.SourceFiles) == 0 || len(resourceSourceIndexes) == 0 {
		return 0, stats
	}
	start := time.Now()
	mergedSourceIdx := android.MergeResourceIndexes(resourceSourceIndexes...)
	cacheable := in.CacheDir != "" && in.CacheWriter != nil && in.RuleHash != "" && in.Project != nil

	if cacheable && mergedFP == "" {
		mergedFP = mergedResourceIndexFingerprint(in.Project.ResDirs)
	}
	if cacheable {
		resourceDeps := p.androidResourceDeps(in.ActiveRules)
		_ = saveMergedResourceIndexBundle(in.CacheDir, in.resourceSourceIndexBundleKey(mergedFP, resourceDeps, androidValuesScanKinds(resourceDeps)), mergedSourceIdx)
	}
	if cacheable {
		if handled, deltaStats := tryResourceSourceBundleDelta(in, mergedSourceIdx, mergedFP, collector); handled {
			return time.Since(start), deltaStats
		}
	}
	var bundleCollector *scanner.FindingCollector
	if cacheable {
		bundleCollector = scanner.NewFindingCollector(len(in.SourceFiles))
	}
	memo := hashutil.Default()
	shortHashEntries := make([]resourceSourceEntry, 0, len(in.SourceFiles))
	fullHashes := make(map[string]string, len(in.SourceFiles))
	// Files are checked in parallel; results are applied in file order so the cache and the
	// collected findings match a serial run.
	results := runResourceSourceFiles(in, mergedSourceIdx, mergedFP, memo, cacheable)
	shortHashEntries = applyResourceSourceResults(in, results, cacheable, collector, bundleCollector, shortHashEntries, fullHashes, &stats)
	if cacheable {
		saveResourceSourceBundles(in, mergedFP, bundleCollector, shortHashEntries, fullHashes)
	}
	return time.Since(start), stats
}

func saveResourceSourceBundles(in AndroidInput, mergedFP string, bundleCollector *scanner.FindingCollector, shortHashEntries []resourceSourceEntry, fullHashes map[string]string) {
	if sourceSetFP, ok := resourceSourceSetFingerprint(in.SourceFiles); ok {
		bundleKey := in.resourceSourceBundleKey(sourceSetFP, mergedFP)
		in.CacheWriter.Save(in.CacheDir, bundleKey, *bundleCollector.Columns())
		manifestHashes := fullHashes
		if hashes, ok := resourceSourceHashes(in); ok {
			manifestHashes = hashes
		}
		if paths := sourcePathsForManifest(in); len(manifestHashes) == len(paths) {
			if manifestKey, ok := in.resourceSourceBundleManifestKey(paths, mergedFP); ok {
				in.persistResourceSourceBundleManifest(manifestKey, bundleKey, manifestHashes)
			}
		}
	}
	if sourceSetFP, ok := resourceSourceEntriesFingerprint(shortHashEntries); ok && len(shortHashEntries) == len(in.SourceFiles) {
		in.CacheWriter.Save(in.CacheDir, in.resourceSourceBundleKey(sourceSetFP, mergedFP), *bundleCollector.Columns())
	}
}

// mayReferenceAndroidResources is a fast prefilter for the
// resource-source-rule sweep. It returns true when file.Content
// contains the byte pair `R.` anywhere — the necessary precondition
// for any Kotlin / Java source-level Android-resource reference.
// Returns false for nil files or files without content (callers
// then skip the per-rule AST walk).
func mayReferenceAndroidResources(file *scanner.File) bool {
	if file == nil || len(file.Content) == 0 {
		return false
	}
	return bytes.Contains(file.Content, []byte("R.")) || rules.MayDeclareCustomView(file.Content)
}

// applyResourceSourceResults merges per-file results into the collectors and the cache, in file
// order, and returns the extended short-hash entry list.
func applyResourceSourceResults(in AndroidInput, results []resourceSourceFileResult, cacheable bool, collector, bundleCollector *scanner.FindingCollector, shortHashEntries []resourceSourceEntry, fullHashes map[string]string, stats *resourceSourceCacheStats) []resourceSourceEntry {
	for _, r := range results {
		if !r.considered {
			continue
		}
		if r.hashed {
			if len(r.srcHash) >= 16 {
				shortHashEntries = append(shortHashEntries, resourceSourceEntry{path: r.path, hash: r.srcHash[:16]})
			}
			fullHashes[r.path] = r.srcHash
			if r.cached {
				stats.hits++
			} else {
				stats.misses++
			}
		} else if cacheable {
			stats.skips++
		}
		collector.AppendColumns(&r.cols)
		if bundleCollector != nil {
			bundleCollector.AppendColumns(&r.cols)
		}
		if r.hashed && !r.cached {
			in.CacheWriter.Save(in.CacheDir, r.key, r.cols)
		}
	}
	return shortHashEntries
}

// resourceSourceFileResult is one source file's resource-source rule outcome.
type resourceSourceFileResult struct {
	path       string
	considered bool // the file may reference Android resources
	hashed     bool // the content hash and cache key are valid
	cached     bool // cols came from the cache
	srcHash    string
	key        string
	cols       scanner.FindingColumns
}

// runResourceSourceFiles runs the resource-source rules over every candidate source file on a
// bounded worker pool and returns one result per input file, in input order. It touches no shared
// output: callers apply the results serially.
func runResourceSourceFiles(in AndroidInput, mergedSourceIdx *android.ResourceIndex, mergedFP string, memo *hashutil.Memo, cacheable bool) []resourceSourceFileResult {
	results := make([]resourceSourceFileResult, len(in.SourceFiles))
	workers := min(runtime.GOMAXPROCS(0), len(in.SourceFiles))
	var wg sync.WaitGroup
	next := make(chan int)
	for range max(workers, 1) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				results[i] = runResourceSourceFile(in, in.SourceFiles[i], mergedSourceIdx, mergedFP, memo, cacheable)
			}
		}()
	}
	for i := range in.SourceFiles {
		next <- i
	}
	close(next)
	wg.Wait()
	return results
}

func runResourceSourceFile(in AndroidInput, file *scanner.File, mergedSourceIdx *android.ResourceIndex, mergedFP string, memo *hashutil.Memo, cacheable bool) resourceSourceFileResult {
	// Pre-filter: resource-source rules check Kotlin / Java code for `R.string.X`, `R.layout.X`, etc.
	// references. A file without the byte pair `R.` cannot have an Android-R reference, so the
	// per-rule AST walk is skipped. A file that only mentions "R." in a comment still runs; the rule
	// layer stays the authoritative gate.
	if !mayReferenceAndroidResources(file) {
		return resourceSourceFileResult{}
	}
	res := resourceSourceFileResult{path: file.Path, considered: true}
	if cacheable {
		var provider func() ([]byte, error)
		if len(file.Content) > 0 {
			content := file.Content
			provider = func() ([]byte, error) { return content, nil }
		}
		if srcHash, err := memo.HashFile(file.Path, provider); err == nil {
			res.hashed = true
			res.srcHash = srcHash
			res.key = in.resourceSourceKey(file.Path, srcHash, mergedFP)
			if cached, ok := scanner.LoadAndroidFindings(in.CacheDir, res.key); ok {
				res.cached = true
				res.cols = cached
				return res
			}
		}
	}
	res.cols = in.Dispatcher.RunResourceSource(file, mergedSourceIdx)
	return res
}

func tryResourceSourceBundleDelta(in AndroidInput, mergedSourceIdx *android.ResourceIndex, mergedFP string, collector *scanner.FindingCollector) (bool, resourceSourceCacheStats) {
	var stats resourceSourceCacheStats
	paths := sourcePathsForManifest(in)
	manifestKey, ok := in.resourceSourceBundleManifestKey(paths, mergedFP)
	if !ok {
		return false, stats
	}
	manifest, ok := in.lookupResourceSourceBundleManifest(manifestKey)
	if !ok {
		return false, stats
	}
	previous, ok := scanner.LoadAndroidFindings(in.CacheDir, manifest.BundleKey)
	if !ok {
		return false, stats
	}
	currentHashes, ok := resourceSourceHashes(in)
	if !ok || len(currentHashes) != len(manifest.Hashes) {
		return false, stats
	}
	var changed []*scanner.File
	var changedPaths []string
	sourceByPath := sourceFileByPath(in.SourceFiles)
	for _, path := range paths {
		if path == "" {
			return false, stats
		}
		if manifest.Hashes[path] != currentHashes[path] {
			file := sourceByPath[path]
			if file == nil {
				return false, stats
			}
			changed = append(changed, file)
			changedPaths = append(changedPaths, path)
		}
	}
	if len(changed) == 0 || len(changed) > 16 {
		return false, stats
	}
	replacementCollector := scanner.NewFindingCollector(len(changed))
	for _, file := range changed {
		cols := in.Dispatcher.RunResourceSource(file, mergedSourceIdx)
		replacementCollector.AppendColumns(&cols)
		srcHash := currentHashes[file.Path]
		if srcHash != "" {
			in.CacheWriter.Save(in.CacheDir, in.resourceSourceKey(file.Path, srcHash, mergedFP), cols)
		}
	}
	replacement := *replacementCollector.Columns()
	merged := scanner.ApplyDelta(&previous, &replacement, changedPaths)
	collector.AppendColumns(&merged)
	if sourceSetFP, ok := resourceSourceEntriesFingerprint(resourceSourceEntriesFromHashes(currentHashes)); ok {
		bundleKey := in.resourceSourceBundleKey(sourceSetFP, mergedFP)
		in.CacheWriter.Save(in.CacheDir, bundleKey, merged)
		in.persistResourceSourceBundleManifest(manifestKey, bundleKey, currentHashes)
	}
	stats.hits = len(paths) - len(changed)
	stats.misses = len(changed)
	stats.bundles = 1
	return true, stats
}

func sourcePathsForManifest(in AndroidInput) []string {
	// Build the set of paths we have hashable evidence for: a SourceFile or
	// a precomputed SourceHash. Anything else can't take part in the manifest
	// (its hash can't be recomputed at load time), so excluding it keeps the
	// save-side and load-side path lists in lockstep.
	have := make(map[string]struct{}, len(in.SourceFiles)+len(in.SourceHashes))
	for _, file := range in.SourceFiles {
		if file != nil && file.Path != "" {
			have[file.Path] = struct{}{}
		}
	}
	for path, hash := range in.SourceHashes {
		if path != "" && hash != "" {
			have[path] = struct{}{}
		}
	}
	src := in.SourcePaths
	if len(src) == 0 {
		src = make([]string, 0, len(have))
		for path := range have {
			src = append(src, path)
		}
	}
	seen := make(map[string]struct{}, len(src))
	out := make([]string, 0, len(src))
	for _, p := range src {
		if p == "" {
			continue
		}
		if _, ok := have[p]; !ok {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out
}

func resourceSourceHashes(in AndroidInput) (map[string]string, bool) {
	memo := hashutil.Default()
	paths := sourcePathsForManifest(in)
	hashes := make(map[string]string, len(paths))
	sourceByPath := sourceFileByPath(in.SourceFiles)
	for _, path := range paths {
		if path == "" {
			return nil, false
		}
		if hash := in.SourceHashes[path]; hash != "" {
			hashes[path] = canonResourceSourceHash(hash)
			continue
		}
		file := sourceByPath[path]
		if file == nil {
			return nil, false
		}
		var provider func() ([]byte, error)
		if len(file.Content) > 0 {
			content := file.Content
			provider = func() ([]byte, error) { return content, nil }
		}
		hash, err := memo.HashFile(path, provider)
		if err != nil {
			return nil, false
		}
		hashes[path] = canonResourceSourceHash(hash)
	}
	return hashes, true
}

func sourceFileByPath(files []*scanner.File) map[string]*scanner.File {
	out := make(map[string]*scanner.File, len(files))
	for _, file := range files {
		if file == nil || file.Path == "" {
			continue
		}
		out[file.Path] = file
	}
	return out
}

func resourceSourceEntriesFromHashes(hashes map[string]string) []resourceSourceEntry {
	entries := make([]resourceSourceEntry, 0, len(hashes))
	for path, hash := range hashes {
		entries = append(entries, resourceSourceEntry{path: path, hash: hash})
	}
	return entries
}
