package pipeline

import (
	"os"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/kaeawc/krit/internal/cache"
	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// A warm run whose only full-parse reason is a resolver rule parses its
// cache misses alone (#1803). The resolver still needs every file's
// declarations (#1778), so each cached file is read, not parsed, and indexed
// from its type-index cache entry, which is keyed by path and content. A
// cached file without an entry is parsed with the misses. The #1778 pass
// parses the cached files it re-analyzes before dispatch.

// canIndexResolverFromTypeIndex reports whether the run can give the
// resolver its cached files' declarations from the type-index cache.
func canIndexResolverFromTypeIndex(args ProjectArgs, host ProjectHostState, warm warmAnalysisCachePlan) bool {
	// A prebuilt resolver may index without the cache, and a content-only
	// file indexes to nothing without it.
	return host.TypeIndexCacheDir != "" && host.PrebuiltResolver == nil &&
		warm.result != nil && warm.result.TotalCached > 0 && rulesReadResolver(args.ActiveRules)
}

// cachedPaths returns the paths the per-file cache hit, the complement of
// CacheMissPaths.
func cachedPaths(paths []string, res *cache.Result) []string {
	if res == nil {
		return nil
	}
	out := make([]string, 0, len(res.CachedPaths))
	for _, p := range paths {
		if res.CachedPaths[p] {
			out = append(out, p)
		}
	}
	return out
}

// testHookLoadResolverOnlyFile, when set by a test, sees every cached path
// loadResolverOnlyFiles reads.
var testHookLoadResolverOnlyFile func(path string)

// loadResolverOnlyFiles reads each cached path and loads its type-index
// entry for that content. It returns the content-only files with an entry
// and their type information, and the paths without one, which must be
// parsed. A path that cannot be read is dropped, as a parse drops it.
func loadResolverOnlyFiles(host ProjectHostState, kotlin, java []string) (files []*scanner.File, infos map[string]*typeinfer.FileTypeInfo, reparseKotlin, reparseJava []string) {
	type item struct {
		path string
		lang scanner.Language
	}
	items := make([]item, 0, len(kotlin)+len(java))
	for _, p := range kotlin {
		items = append(items, item{p, scanner.LangKotlin})
	}
	for _, p := range java {
		items = append(items, item{p, scanner.LangJava})
	}
	type loaded struct {
		file *scanner.File
		info *typeinfer.FileTypeInfo
		miss bool
	}
	out := make([]loaded, len(items))
	workers := runtime.GOMAXPROCS(0)
	if workers > len(items) {
		workers = len(items)
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(items) {
					return
				}
				it := items[i]
				if testHookLoadResolverOnlyFile != nil {
					testHookLoadResolverOnlyFile(it.path)
				}
				content, err := os.ReadFile(it.path)
				if err != nil {
					continue
				}
				f := &scanner.File{Path: it.path, Language: it.lang, Content: content}
				info, ok := typeinfer.CachedFileTypeInfo(host.TypeIndexCacheDir, host.ResidentFileTypeInfo, f)
				out[i] = loaded{file: f, info: info, miss: !ok || info == nil}
			}
		}()
	}
	wg.Wait()
	infos = make(map[string]*typeinfer.FileTypeInfo, len(items))
	for i, l := range out {
		switch {
		case l.file == nil:
		case l.miss && items[i].lang == scanner.LangJava:
			reparseJava = append(reparseJava, items[i].path)
		case l.miss:
			reparseKotlin = append(reparseKotlin, items[i].path)
		default:
			files = append(files, l.file)
			infos[l.file.Path] = l.info
		}
	}
	return files, infos, reparseKotlin, reparseJava
}

// preloadedTypeInfo serves the type information loadResolverOnlyFiles
// already loaded, so the resolver does not decode those entries again, and
// defers everything else to the host's resident cache, if any.
type preloadedTypeInfo struct {
	infos    map[string]*typeinfer.FileTypeInfo
	resident typeinfer.ResidentFileTypeInfoCache
}

func (p preloadedTypeInfo) LookupFileTypeInfo(path string) (*typeinfer.FileTypeInfo, bool) {
	if info, ok := p.infos[path]; ok {
		return info, true
	}
	if p.resident != nil {
		return p.resident.LookupFileTypeInfo(path)
	}
	return nil, false
}

func (p preloadedTypeInfo) StoreFileTypeInfo(path string, info *typeinfer.FileTypeInfo) {
	if p.resident != nil {
		p.resident.StoreFileTypeInfo(path, info)
	}
}

// residentTypeInfoFor is the resident cache the run's resolver consults:
// the host's, behind the preloaded resolver-only entries when there are any.
func residentTypeInfoFor(in IndexInput) typeinfer.ResidentFileTypeInfoCache {
	if len(in.ResolverOnlyInfos) == 0 {
		return in.ResidentFileTypeInfo
	}
	return preloadedTypeInfo{infos: in.ResolverOnlyInfos, resident: in.ResidentFileTypeInfo}
}

// materializeResolverOnly parses the files of paths that ir holds only as
// resolver-only content and moves them into ir's parsed files, so dispatch can
// re-analyze them. It returns the parsed set, as spelled and absolute.
func materializeResolverOnly(ir *IndexResult, paths map[string]bool, parse func(kotlin, java []string) ([]*scanner.File, []*scanner.File, error)) map[string]bool {
	if parse == nil || len(ir.ResolverOnlyFiles) == 0 || len(paths) == 0 {
		return nil
	}
	var kotlin, java []string
	for _, f := range ir.ResolverOnlyFiles {
		if !paths[f.Path] && !paths[absOrSelf(f.Path)] {
			continue
		}
		if f.Language == scanner.LangJava {
			java = append(java, f.Path)
		} else {
			kotlin = append(kotlin, f.Path)
		}
	}
	if len(kotlin) == 0 && len(java) == 0 {
		return nil
	}
	kt, jv, err := parse(kotlin, java)
	if err != nil {
		return nil // the entries stay cached: the pre-#1778 behavior
	}
	got := map[string]bool{}
	for _, files := range [][]*scanner.File{kt, jv} {
		for _, f := range files {
			if f != nil {
				got[f.Path] = true
				got[absOrSelf(f.Path)] = true
			}
		}
	}
	kept := ir.ResolverOnlyFiles[:0:0]
	for _, f := range ir.ResolverOnlyFiles {
		if !got[f.Path] {
			kept = append(kept, f)
		}
	}
	ir.ResolverOnlyFiles = kept
	ir.ParseResult = mergeParsedFiles(ir.ParseResult, kt, jv)
	ir.ResolverParsed.Kotlin = append(ir.ResolverParsed.Kotlin, kt...)
	ir.ResolverParsed.Java = append(ir.ResolverParsed.Java, jv...)
	return got
}
