package typeinfer

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/kaeawc/krit/internal/cacheutil"
	"github.com/kaeawc/krit/internal/fsutil"
	"github.com/kaeawc/krit/internal/hashutil"
	"github.com/kaeawc/krit/internal/scanner"
)

const (
	typeIndexCacheDirName = "type-index-cache"
	// Bumped to 2 when MemberInfo gained Params []ParamInfo and
	// TypeParameters []string. Older cache payloads decode the prior
	// MemberInfo shape and are silently dropped on version mismatch.
	// Bumped to 3 when ResolvedType gained Resolved. Older payloads would
	// decode genuine type evidence as unresolved via the bool zero value.
	// Bumped to 4 when scopes gained declaration and smart-cast start offsets.
	// Bumped to 5 when reattached top-level annotations moved declaration starts.
	// Bumped to 6 when file info gained SuspendFunctions.
	// Bumped to 8 when companion object, object literal and enum bodies gained their own scopes.
	// Bumped to 9 when smart casts stopped leaking onto the root scope from files with several top-level declarations.
	// Bumped to 10 when file info gained FunctionDecls and extensions gained visibility scopes.
	// Bumped to 15 when file info began preserving declarations with duplicate FQNs and distinct scopes.
	// Bumped to 16 when extension scopes gained `this` and implicit-receiver entries and `||` stopped
	// narrowing on `x != null`.
	// Bumped to 17 when scope-function lambdas gained `this`, destructured lambda parameters were declared,
	// and lambdas under returns, call chains and arguments gained scopes.
	// Bumped to 18 when scopes gained start offsets for post-guard type facts.
	// Bumped to 19 when class bodies gained initializer scopes for primary-constructor parameters (#1673).
	// Bumped to 20 when ParamInfo gained Vararg and Annotations and top-level
	// FunctionDecls with annotated parameters gained Params.
	// Bumped to 21 when FunctionDecls gained TopLevel (#1888).
	// Bumped to 22 when ClassInfo gained Outer, the enclosing class's FQN (#1928).
	// Bumped to 23 when Java files gained class facts, JavaPackage and
	// JavaWildcardImports (#1885).
	// Bumped to 24 when ClassInfo gained IsFunInterface (#2033).
	// Bumped to 25 when classes declared in companion objects and enum bodies
	// joined the index (#1944).
	// Bumped to 26 when classes in an enum's companion object joined it.
	// Bumped to 27 when top-level FunctionDecls gained Extension, MinArgs and
	// MaxArgs (#1940).
	// Bumped to 28 when Java supertype resolution changed: member types over
	// single-type imports, java.lang names, known on-demand library classes
	// and the default package (#1983).
	// Bumped to 29 when classes gained Annotations and MemberAnnotations (#1620).
	// Bumped to 30 when classes gained StringConstants (#1618).
	typeIndexCacheVersion = 30
)

var (
	typeIndexHits      atomic.Int64
	typeIndexMisses    atomic.Int64
	typeIndexEntries   atomic.Int64
	typeIndexBytes     atomic.Int64
	typeIndexLastWrite atomic.Int64
)

func init() {
	cacheutil.Register(typeIndexCacheRegistered{})
}

type typeIndexCacheRegistered struct{}

func (typeIndexCacheRegistered) Name() string { return typeIndexCacheDirName }
func (typeIndexCacheRegistered) Clear(ctx cacheutil.ClearContext) error {
	return ClearTypeIndexCache(TypeIndexCacheDir(ctx.RepoDir))
}
func (typeIndexCacheRegistered) Stats() cacheutil.CacheStats {
	return cacheutil.CacheStats{
		Entries:       int(typeIndexEntries.Load()),
		Bytes:         typeIndexBytes.Load(),
		Hits:          typeIndexHits.Load(),
		Misses:        typeIndexMisses.Load(),
		LastWriteUnix: typeIndexLastWrite.Load(),
	}
}

// TypeIndexCacheDir returns the per-file source type-index cache directory.
func TypeIndexCacheDir(repoDir string) string {
	if repoDir == "" {
		return ""
	}
	return filepath.Join(fsutil.ProjectStateDir(repoDir), typeIndexCacheDirName)
}

func ClearTypeIndexCache(dir string) error {
	if dir == "" {
		return nil
	}
	typeIndexEntries.Store(0)
	typeIndexBytes.Store(0)
	return os.RemoveAll(dir)
}

type packedFileTypeInfo struct {
	Version     int
	Path        string
	ImportTable *ImportTable
	RootScope   packedScope
	Classes     []*ClassInfo
	ClassScopes []*ClassInfo
	SealedSubs  map[string][]string
	EnumEntries map[string][]string
	TypeAliases map[string]*ResolvedType
	Functions   map[string]*ResolvedType
	Extensions  []*ExtensionFuncInfo

	FunctionDecls map[string][]FunctionDecl

	SuspendFunctions []string

	JavaPackage         string
	JavaWildcardImports []string
}

type packedScope struct {
	Entries         map[string]*ResolvedType
	EntryStarts     map[string]uint32
	SmartCasts      map[string]bool
	SmartCastStarts map[string]uint32
	SmartCastTypes  map[string]*ResolvedType
	// SmartCastTypeStarts is ScopeTable.SmartCastTypeStarts.
	SmartCastTypeStarts map[string]uint32
	StartByte           uint32
	EndByte             uint32
	Children            []packedScope
}

func packFileTypeInfo(info *FileTypeInfo) packedFileTypeInfo {
	if info == nil {
		return packedFileTypeInfo{Version: typeIndexCacheVersion}
	}
	return packedFileTypeInfo{
		Version:     typeIndexCacheVersion,
		Path:        info.Path,
		ImportTable: info.ImportTable,
		RootScope:   packScope(info.RootScope),
		Classes:     info.Classes,
		ClassScopes: info.ClassScopes,
		SealedSubs:  info.SealedSubs,
		EnumEntries: info.EnumEntries,
		TypeAliases: info.TypeAliases,
		Functions:   info.Functions,
		Extensions:  info.Extensions,

		FunctionDecls: info.FunctionDecls,

		SuspendFunctions: info.SuspendFunctions,

		JavaPackage:         info.JavaPackage,
		JavaWildcardImports: info.JavaWildcardImports,
	}
}

func packScope(scope *ScopeTable) packedScope {
	if scope == nil {
		return packedScope{}
	}
	out := packedScope{
		Entries:             scope.Entries,
		EntryStarts:         scope.EntryStarts,
		SmartCasts:          scope.SmartCasts,
		SmartCastStarts:     scope.SmartCastStarts,
		SmartCastTypes:      scope.SmartCastTypes,
		SmartCastTypeStarts: scope.SmartCastTypeStarts,
		StartByte:           scope.StartByte,
		EndByte:             scope.EndByte,
		Children:            make([]packedScope, 0, len(scope.Children)),
	}
	for _, child := range scope.Children {
		out.Children = append(out.Children, packScope(child))
	}
	return out
}

func unpackFileTypeInfo(p packedFileTypeInfo) (*FileTypeInfo, bool) {
	if p.Version != typeIndexCacheVersion || p.Path == "" {
		return nil, false
	}
	return &FileTypeInfo{
		Path:        p.Path,
		ImportTable: p.ImportTable,
		RootScope:   unpackScope(p.RootScope, nil),
		Classes:     p.Classes,
		ClassScopes: p.ClassScopes,
		SealedSubs:  p.SealedSubs,
		EnumEntries: p.EnumEntries,
		TypeAliases: p.TypeAliases,
		Functions:   p.Functions,
		Extensions:  p.Extensions,

		FunctionDecls: p.FunctionDecls,

		SuspendFunctions: p.SuspendFunctions,

		JavaPackage:         p.JavaPackage,
		JavaWildcardImports: p.JavaWildcardImports,
	}, true
}

func unpackScope(p packedScope, parent *ScopeTable) *ScopeTable {
	scope := &ScopeTable{
		Parent:              parent,
		Entries:             p.Entries,
		EntryStarts:         p.EntryStarts,
		SmartCasts:          p.SmartCasts,
		SmartCastStarts:     p.SmartCastStarts,
		SmartCastTypes:      p.SmartCastTypes,
		SmartCastTypeStarts: p.SmartCastTypeStarts,
		StartByte:           p.StartByte,
		EndByte:             p.EndByte,
		Children:            make([]*ScopeTable, 0, len(p.Children)),
	}
	if scope.Entries == nil {
		scope.Entries = make(map[string]*ResolvedType)
	}
	if scope.EntryStarts == nil {
		scope.EntryStarts = make(map[string]uint32)
	}
	if scope.SmartCasts == nil {
		scope.SmartCasts = make(map[string]bool)
	}
	if scope.SmartCastStarts == nil {
		scope.SmartCastStarts = make(map[string]uint32)
	}
	if scope.SmartCastTypes == nil {
		scope.SmartCastTypes = make(map[string]*ResolvedType)
	}
	for _, child := range p.Children {
		scope.Children = append(scope.Children, unpackScope(child, scope))
	}
	return scope
}

func typeIndexCacheKey(file *scanner.File) string {
	contentHash := hashutil.Default().HashContent(file.Path, file.Content)
	return hashutil.HashHex([]byte(file.Path + "\x00" + contentHash))
}

func typeIndexCachePath(cacheDir, key string) string {
	return filepath.Join(cacheDir, key[:2], key+".gob.zst")
}

// CachedFileTypeInfo returns file's type information without parsing it:
// the resident entry for its path when resident holds one, else the
// type-index entry for its path and content in cacheDir. file needs only
// Path, Language and Content. A disk hit is stored into resident.
func CachedFileTypeInfo(cacheDir string, resident ResidentFileTypeInfoCache, file *scanner.File) (*FileTypeInfo, bool) {
	if file == nil {
		return nil, false
	}
	if resident != nil {
		if info, ok := resident.LookupFileTypeInfo(file.Path); ok {
			return info, true
		}
	}
	info, ok := loadFileTypeInfoCached(cacheDir, file)
	if ok && resident != nil {
		resident.StoreFileTypeInfo(file.Path, info)
	}
	return info, ok
}

func loadFileTypeInfoCached(cacheDir string, file *scanner.File) (*FileTypeInfo, bool) {
	if cacheDir == "" || file == nil {
		typeIndexMisses.Add(1)
		return nil, false
	}
	if err := cacheutil.ResetOnBuildChange(cacheDir); err != nil {
		typeIndexMisses.Add(1)
		return nil, false
	}
	key := typeIndexCacheKey(file)
	path := typeIndexCachePath(cacheDir, key)
	f, err := os.Open(path)
	if err != nil {
		typeIndexMisses.Add(1)
		return nil, false
	}
	defer f.Close()
	var packed packedFileTypeInfo
	if err := cacheutil.DecodeZstdGob(f, &packed); err != nil {
		typeIndexMisses.Add(1)
		return nil, false
	}
	info, ok := unpackFileTypeInfo(packed)
	if !ok || info.Path != file.Path {
		typeIndexMisses.Add(1)
		return nil, false
	}
	if st, err := f.Stat(); err == nil {
		typeIndexBytes.Add(st.Size())
	}
	typeIndexEntries.Add(1)
	typeIndexHits.Add(1)
	return info, true
}

func saveFileTypeInfoCached(cacheDir string, file *scanner.File, info *FileTypeInfo) error {
	if cacheDir == "" || file == nil || info == nil {
		return nil
	}
	// Entries come from krit's own type inference, so another build's entries are stale.
	if err := cacheutil.ResetOnBuildChange(cacheDir); err != nil {
		return fmt.Errorf("reset type-index cache: %w", err)
	}
	key := typeIndexCacheKey(file)
	path := typeIndexCachePath(cacheDir, key)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("mkdir type-index cache: %w", err)
	}
	blob, err := cacheutil.EncodeZstdGob(packFileTypeInfo(info))
	if err != nil {
		return fmt.Errorf("encode type-index cache: %w", err)
	}
	if err := fsutil.WriteFileAtomicNoSync(path, blob, 0o644); err != nil {
		return fmt.Errorf("write type-index cache: %w", err)
	}
	typeIndexLastWrite.Store(time.Now().Unix())
	typeIndexEntries.Add(1)
	typeIndexBytes.Add(int64(len(blob)))
	return nil
}
