package oracle

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/kaeawc/krit/internal/scanner"
	"github.com/kaeawc/krit/internal/typeinfer"
)

// Lookup is the interface for querying oracle type information.
// Implementations: *Oracle (real), *FakeOracle (test double).
type Lookup interface {
	LookupClass(name string) *typeinfer.ClassInfo
	LookupSealedVariants(name string) []string
	LookupEnumEntries(name string) []string
	IsSubtype(a, b string) bool
	Dependencies() map[string]*Class
	LookupFunction(key string) *typeinfer.ResolvedType
	LookupExpression(filePath string, line, col int) *typeinfer.ResolvedType
	LookupAnnotations(key string) []string
	LookupCallTarget(filePath string, line, col int) string
	// LookupCallTargetSuspend returns suspend-call evidence for a resolved
	// callable at the given source position. The second return value is false
	// when the oracle has no resolved callable metadata for the position.
	LookupCallTargetSuspend(filePath string, line, col int) (bool, bool)
	// LookupCallTargetAnnotations returns the annotation FQNs recorded directly
	// on the resolved call-target symbol at the given source position. Unlike
	// LookupAnnotations, which reads a declaration's member annotations, these
	// are captured during call resolution.
	LookupCallTargetAnnotations(filePath string, line, col int) []string
	LookupDiagnostics(filePath string) []Diagnostic
}

// Oracle holds pre-computed type information from the Kotlin compiler.
type Oracle struct {
	raw                   *Data
	blobHashes            map[string]string
	classByFQN            map[string]*typeinfer.ClassInfo
	classBySimple         map[string]*typeinfer.ClassInfo
	sealedVariants        map[string][]string
	enumEntries           map[string][]string
	functions             map[string]*typeinfer.ResolvedType
	supertypeMap          map[string][]string                           // FQN → all ancestor FQNs (transitive)
	subtypeSet            map[string]map[string]bool                    // FQN → set of ancestor FQNs for O(1) IsSubtype
	expressions           map[string]map[uint64]*typeinfer.ResolvedType // file path → (packed line:col → type)
	expressionRanges      map[string][]expressionRange                  // file path → byte-range keyed expression facts
	annotations           map[string][]string                           // "ClassName.memberName" → annotation FQNs
	callTargets           map[string]map[uint64]string                  // file path → (packed line:col → call target FQN)
	callTargetResolved    map[string]map[uint64]bool                    // file path → (packed line:col → oracle-resolved target marker)
	callTargetSuspend     map[string]map[uint64]bool                    // file path → (packed line:col → suspend callable marker)
	callTargetAnnotations map[string]map[uint64][]string                // file path → (packed line:col → annotation FQNs on resolved symbol)

	// exprTypes interns expression types during indexing; cleared afterwards.
	exprTypes map[exprTypeKey]*typeinfer.ResolvedType

	// absFileKeys memoizes fileKey's relative → absolute resolutions.
	absFileKeys sync.Map

	// Hit/miss counters, updated by LookupClass/LookupExpression/LookupFunction.
	exprHits    atomic.Int64
	exprMisses  atomic.Int64
	classHits   atomic.Int64
	classMisses atomic.Int64
	funcHits    atomic.Int64
	funcMisses  atomic.Int64
}

type expressionRange struct {
	start, end int32
	typ        *typeinfer.ResolvedType
	target     string
	resolved   bool
	suspend    bool
	// extra holds the rarely set slices so the common range stays small.
	extra *expressionRangeExtra
}

type expressionRangeExtra struct {
	ann []string
	// smartCastDecls are the files whose properties the smart cast behind typ relies on.
	smartCastDecls []string
}

func (r *expressionRange) annotations() []string {
	if r.extra == nil {
		return nil
	}
	return r.extra.ann
}

func (r *expressionRange) smartCastDecls() []string {
	if r.extra == nil {
		return nil
	}
	return r.extra.smartCastDecls
}

// Stats is a snapshot of Oracle lookup hit/miss counters.
type Stats struct {
	ExprHits, ExprMisses   int64
	ClassHits, ClassMisses int64
	FuncHits, FuncMisses   int64
}

// Stats returns a snapshot of hit/miss counters for Oracle lookups.
// Not part of the Lookup interface (no fake wiring required).
func (o *Oracle) Stats() Stats {
	return Stats{
		ExprHits:    o.exprHits.Load(),
		ExprMisses:  o.exprMisses.Load(),
		ClassHits:   o.classHits.Load(),
		ClassMisses: o.classMisses.Load(),
		FuncHits:    o.funcHits.Load(),
		FuncMisses:  o.funcMisses.Load(),
	}
}

// packLineCol packs a 1-based source position into a single uint64 so that
// expression and call-target lookups avoid allocating a "line:col" string on
// every call.
func packLineCol(line, col int) uint64 {
	return uint64(line)<<32 | uint64(col)
}

// parseExpressionKey parses an expression key: "line:col", or "line:col@endByte" for an
// expression that starts where another recorded one starts. Only the byte-range
// index may hold the second form, since its line:col belongs to the other expression.
func parseExpressionKey(s string) (key uint64, sharedStart bool, ok bool) {
	if at := strings.IndexByte(s, '@'); at >= 0 {
		if _, err := strconv.Atoi(s[at+1:]); err != nil {
			return 0, false, false
		}
		key, ok = parseLineCol(s[:at])
		return key, true, ok
	}
	key, ok = parseLineCol(s)
	return key, false, ok
}

// parseLineCol parses a "line:col" string (from the oracle JSON) into a
// packed uint64 key. Returns false if the string is malformed or contains
// negative numbers.
func parseLineCol(s string) (uint64, bool) {
	colon := strings.IndexByte(s, ':')
	if colon <= 0 || colon == len(s)-1 {
		return 0, false
	}
	line, err := strconv.Atoi(s[:colon])
	if err != nil || line < 0 {
		return 0, false
	}
	col, err := strconv.Atoi(s[colon+1:])
	if err != nil || col < 0 {
		return 0, false
	}
	return uint64(line)<<32 | uint64(col), true
}

// blobHashesOf hashes every file's facts. Each hash depends on one file only, so they run on all CPUs.
func blobHashesOf(files map[string]*File) map[string]string {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	hashes := make([]string, len(paths))
	workers := min(runtime.GOMAXPROCS(0), len(paths))
	var wg sync.WaitGroup
	next := make(chan int)
	for range max(workers, 1) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				hashes[i] = BlobHash(files[paths[i]])
			}
		}()
	}
	for i := range paths {
		next <- i
	}
	close(next)
	wg.Wait()
	out := make(map[string]string, len(paths))
	for i, path := range paths {
		out[path] = hashes[i]
	}
	return out
}

// newOracleShell allocates an Oracle with all empty indexes wired to raw.
func newOracleShell(raw *Data) *Oracle {
	blobHashes := blobHashesOf(raw.Files)
	return &Oracle{
		raw:                   raw,
		blobHashes:            blobHashes,
		classByFQN:            make(map[string]*typeinfer.ClassInfo),
		classBySimple:         make(map[string]*typeinfer.ClassInfo),
		sealedVariants:        make(map[string][]string),
		enumEntries:           make(map[string][]string),
		functions:             make(map[string]*typeinfer.ResolvedType),
		supertypeMap:          make(map[string][]string),
		subtypeSet:            make(map[string]map[string]bool),
		expressions:           make(map[string]map[uint64]*typeinfer.ResolvedType),
		expressionRanges:      make(map[string][]expressionRange),
		annotations:           make(map[string][]string),
		callTargets:           make(map[string]map[uint64]string),
		callTargetResolved:    make(map[string]map[uint64]bool),
		callTargetSuspend:     make(map[string]map[uint64]bool),
		callTargetAnnotations: make(map[string]map[uint64][]string),
	}
}

// fileKey returns the spelling of path that keys the per-file indexes. The
// JVM helpers are sent absolute paths and report facts under them, while a
// scan of a relative root (`krit .`, `krit samples/app`) hands rules relative
// File.Path values. A path the oracle holds facts for is used as spelled;
// any other relative path is resolved against the working directory, so the
// two spellings of one file reach the same facts.
func (o *Oracle) fileKey(path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	// Facts are keyed by clean paths, but a single-file scan argument
	// (`krit ./src/A.kt`) reaches rules as spelled.
	path = filepath.Clean(path)
	if _, ok := o.blobHashes[path]; ok {
		return path
	}
	if abs, ok := o.absFileKeys.Load(path); ok {
		return abs.(string)
	}
	abs := AbsolutePath(path)
	o.absFileKeys.Store(path, abs)
	return abs
}

// HasFileFacts reports whether the compiler analyzed path, so a missing diagnostic for it means the
// compiler found nothing to report.
func (o *Oracle) HasFileFacts(path string) bool {
	if o == nil {
		return false
	}
	_, ok := o.blobHashes[o.fileKey(path)]
	return ok
}

// BlobHash returns the canonical fact hash captured for path before the
// Oracle releases its raw declaration/expression payloads after indexing.
func (o *Oracle) BlobHash(path string) string {
	if o == nil {
		return ""
	}
	if hash, ok := o.blobHashes[o.fileKey(path)]; ok {
		return hash
	}
	return BlobHash(nil)
}

// indexFileExpressions indexes all expression/call-target entries for one file.
func newExpressionRange(et *ExpressionType, typ *typeinfer.ResolvedType) expressionRange {
	rng := expressionRange{
		start:    int32(et.StartByte),
		end:      int32(et.EndByte),
		typ:      typ,
		target:   et.CallTarget,
		resolved: et.CallTargetResolved,
		suspend:  et.CallTargetSuspend,
	}
	if len(et.Annotations) > 0 || len(et.SmartCastDecls) > 0 {
		rng.extra = &expressionRangeExtra{
			ann:            append([]string(nil), et.Annotations...),
			smartCastDecls: append([]string(nil), et.SmartCastDecls...),
		}
	}
	return rng
}

func (o *Oracle) indexFileExpressions(path string, file *File) {
	if len(file.Expressions) == 0 {
		return
	}
	exprMap := make(map[uint64]*typeinfer.ResolvedType, len(file.Expressions))
	var ctMap map[uint64]string
	var ctrMap map[uint64]bool
	var ctsMap map[uint64]bool
	var ctaMap map[uint64][]string
	var ranges []expressionRange
	for pos, et := range file.Expressions {
		key, sharedStart, ok := parseExpressionKey(pos)
		if !ok {
			continue
		}
		typ := o.internExprType(et.Type, et.Nullable)
		if !sharedStart {
			exprMap[key] = typ
		}
		if et.EndByte > et.StartByte {
			rng := newExpressionRange(et, typ)
			ranges = append(ranges, rng)
		}
		if sharedStart {
			continue
		}
		if et.CallTarget != "" {
			if ctMap == nil {
				ctMap = make(map[uint64]string)
			}
			ctMap[key] = et.CallTarget
		}
		if et.CallTargetResolved {
			if ctrMap == nil {
				ctrMap = make(map[uint64]bool)
			}
			ctrMap[key] = true
			if et.CallTargetSuspend {
				if ctsMap == nil {
					ctsMap = make(map[uint64]bool)
				}
				ctsMap[key] = true
			}
		}
		if len(et.Annotations) > 0 {
			if ctaMap == nil {
				ctaMap = make(map[uint64][]string)
			}
			ctaMap[key] = et.Annotations
		}
	}
	o.expressions[path] = exprMap
	if len(ranges) > 0 {
		o.expressionRanges[path] = ranges
	}
	if ctMap != nil {
		o.callTargets[path] = ctMap
	}
	if ctrMap != nil {
		o.callTargetResolved[path] = ctrMap
	}
	if ctsMap != nil {
		o.callTargetSuspend[path] = ctsMap
	}
	if ctaMap != nil {
		o.callTargetAnnotations[path] = ctaMap
	}
}

// indexFiles indexes declarations and expressions for all source files, in path order for the same
// reason as indexDependencies.
func (o *Oracle) indexFiles(files map[string]*File) {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		file := files[path]
		for _, cls := range file.Declarations {
			if cls.FQN != "" {
				o.indexClass(cls.FQN, cls)
			}
		}
		o.indexFileExpressions(path, file)
	}
}

// freeRawFileData zeroes per-file declaration and expression slices to reduce
// memory after indexing. Dependencies and Diagnostics are intentionally retained.
func (o *Oracle) freeRawFileData() {
	o.exprTypes = nil
	for _, f := range o.raw.Files {
		f.Declarations = nil
		f.Expressions = nil
		f.TopLevel = nil
	}
}

// Load reads a JSON oracle file and builds lookup indexes.
func Load(path string) (*Oracle, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read oracle: %w", err)
	}

	var raw Data
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse oracle JSON: %w", err)
	}

	if raw.Version < 1 {
		return nil, fmt.Errorf("unsupported oracle version: %d", raw.Version)
	}

	o := newOracleShell(&raw)

	o.indexDependencies(raw.Dependencies)

	o.indexFiles(raw.Files)

	o.buildSupertypeMap()

	o.freeRawFileData()

	return o, nil
}

// LoadFromData builds an Oracle from an already-parsed Data struct
// (e.g., from a daemon response) without reading from disk.
func LoadFromData(raw *Data) (*Oracle, error) {
	if raw == nil {
		return nil, fmt.Errorf("nil oracle data")
	}
	if raw.Version < 1 {
		return nil, fmt.Errorf("unsupported oracle version: %d", raw.Version)
	}

	o := newOracleShell(raw)

	o.indexDependencies(raw.Dependencies)

	o.indexFiles(raw.Files)

	o.buildSupertypeMap()

	o.freeRawFileData()

	return o, nil
}

// indexDependencies indexes classes in FQN order. Classes that share a simple name replace each
// other in the simple-name index, so a fixed order keeps lookups by simple name the same on every
// load.
func (o *Oracle) indexDependencies(deps map[string]*Class) {
	fqns := make([]string, 0, len(deps))
	for fqn := range deps {
		fqns = append(fqns, fqn)
	}
	sort.Strings(fqns)
	for _, fqn := range fqns {
		o.indexClass(fqn, deps[fqn])
	}
}

func (o *Oracle) indexClass(fqn string, cls *Class) {
	info := convertClassInfo(fqn, cls)
	o.classByFQN[fqn] = info

	simpleName := fqn
	if idx := strings.LastIndex(fqn, "."); idx >= 0 {
		simpleName = fqn[idx+1:]
	}
	o.classBySimple[simpleName] = info

	// Track sealed variants
	if !cls.IsSealed {
		for _, raw := range cls.Supertypes {
			// A supertype such as `Result<Nothing>` names the same parent as `Result<T>`, so key on the bare name.
			st := stripTypeArguments(raw)
			if slices.Contains(o.sealedVariants[st], simpleName) {
				continue
			}
			o.sealedVariants[st] = append(o.sealedVariants[st], simpleName)
			if stSimple := simpleNameOf(st); stSimple != st {
				o.sealedVariants[stSimple] = append(o.sealedVariants[stSimple], simpleName)
			}
		}
	}

	// Track enum entries from members
	if cls.Kind == "enum" {
		var entries []string
		for _, m := range cls.Members {
			if m.Kind == "enum_entry" {
				entries = append(entries, m.Name)
			}
		}
		if len(entries) > 0 {
			o.enumEntries[fqn] = entries
			o.enumEntries[simpleName] = entries
		}
	}

	// Index member functions with their return types, and member annotations
	for _, m := range cls.Members {
		if m.Kind == "function" && m.ReturnType != "" {
			key := simpleName + "." + m.Name
			o.functions[key] = makeResolvedType(m.ReturnType, m.Nullable)
			fqnKey := fqn + "." + m.Name
			o.functions[fqnKey] = makeResolvedType(m.ReturnType, m.Nullable)
		}
		if len(m.Annotations) > 0 {
			key := simpleName + "." + m.Name
			o.annotations[key] = m.Annotations
			fqnKey := fqn + "." + m.Name
			o.annotations[fqnKey] = m.Annotations
		}
	}

	// Index class-level annotations
	if len(cls.Annotations) > 0 {
		o.annotations[simpleName] = cls.Annotations
		o.annotations[fqn] = cls.Annotations
	}
}

func (o *Oracle) buildSupertypeMap() {
	cache := make(map[string][]string)
	var visit func(fqn string) []string
	visit = func(fqn string) []string {
		if a, ok := cache[fqn]; ok {
			return a
		}
		cache[fqn] = nil // sentinel to break cycles
		info, ok := o.classByFQN[fqn]
		if !ok {
			return nil
		}
		seen := make(map[string]bool)
		var result []string
		for _, st := range info.Supertypes {
			if seen[st] {
				continue
			}
			seen[st] = true
			result = append(result, st)
			for _, anc := range visit(st) {
				if !seen[anc] {
					seen[anc] = true
					result = append(result, anc)
				}
			}
		}
		cache[fqn] = result
		return result
	}
	for fqn := range o.classByFQN {
		if a := visit(fqn); len(a) > 0 {
			o.supertypeMap[fqn] = a
			set := make(map[string]bool, len(a))
			for _, anc := range a {
				set[anc] = true
			}
			o.subtypeSet[fqn] = set
		}
	}
}

// Dependencies returns the raw dependency map for reporting.
func (o *Oracle) Dependencies() map[string]*Class {
	return o.raw.Dependencies
}

// LookupClass returns ClassInfo for a type by FQN or simple name.
func (o *Oracle) LookupClass(name string) *typeinfer.ClassInfo {
	if info, ok := o.classByFQN[name]; ok {
		o.classHits.Add(1)
		return info
	}
	if info, ok := o.classBySimple[name]; ok {
		o.classHits.Add(1)
		return info
	}
	o.classMisses.Add(1)
	return nil
}

// LookupSealedVariants returns known sealed variants.
func (o *Oracle) LookupSealedVariants(name string) []string {
	return o.sealedVariants[stripTypeArguments(name)]
}

// stripTypeArguments removes a trailing `<...>` argument list from a type name.
func stripTypeArguments(name string) string {
	if i := strings.IndexByte(name, '<'); i > 0 {
		return name[:i]
	}
	return name
}

// LookupEnumEntries returns known enum entries.
func (o *Oracle) LookupEnumEntries(name string) []string {
	return o.enumEntries[name]
}

// IsSubtype checks if type a is a subtype of type b using the precomputed
// ancestor set. Constant-time after Load.
func (o *Oracle) IsSubtype(a, b string) bool {
	if a == b {
		return true
	}
	if set, ok := o.subtypeSet[a]; ok {
		return set[b]
	}
	return false
}

func convertClassInfo(fqn string, cls *Class) *typeinfer.ClassInfo {
	simpleName := simpleNameOf(fqn)

	var members []typeinfer.MemberInfo
	for _, m := range cls.Members {
		mi := typeinfer.MemberInfo{
			Name:       m.Name,
			Kind:       m.Kind,
			Visibility: m.Visibility,
			IsOverride: m.IsOverride,
			IsAbstract: m.IsAbstract,
		}
		if m.ReturnType != "" {
			mi.Type = makeResolvedType(m.ReturnType, m.Nullable)
		}
		members = append(members, mi)
	}

	return &typeinfer.ClassInfo{
		Name:       simpleName,
		FQN:        fqn,
		Kind:       cls.Kind,
		Supertypes: cls.Supertypes,
		IsSealed:   cls.IsSealed,
		IsData:     cls.IsData,
		IsOpen:     cls.IsOpen,
		IsAbstract: cls.IsAbstract,
		Members:    members,
	}
}

// isErrorType reports whether an oracle type string is a compiler error /
// unresolved type. krit-fir renders such types with a
// leading "<error>" sentinel — e.g. "<error>", "<error>?", "<error><<error>>".
// These carry no reliable nullability: the backend resolves them without the
// full classpath (Android SDK, binary deps), so a "<error>" with nullable=false
// must NOT be read as a proven non-null type. Only the top-level position
// matters here; a resolved outer type with an unresolved argument (e.g.
// "kotlin.collections.List<<error>>") is still a non-null List and is left
// alone — its own nullability is trustworthy.
func isErrorType(fqn string) bool {
	return strings.HasPrefix(fqn, "<error>")
}

// trimNullableMarker strips the `?` that makes a whole type nullable. A
// function type's trailing `?` belongs to its return type (`(Int) -> Unit?`),
// so one with a top-level arrow is left alone; a parenthesized nullable
// function type, `((Int) -> Unit)?`, is stripped.
func trimNullableMarker(fqn string) (string, bool) {
	if !strings.HasSuffix(fqn, "?") {
		return fqn, false
	}
	depth := 0
	for i := 0; i < len(fqn); i++ {
		switch fqn[i] {
		case '(', '<', '[':
			depth++
		case ')', ']':
			depth--
		case '>':
			if i > 0 && fqn[i-1] == '-' {
				if depth == 0 {
					return fqn, false
				}
				continue
			}
			depth--
		}
	}
	return strings.TrimSuffix(fqn, "?"), true
}

type exprTypeKey struct {
	fqn      string
	nullable bool
}

// internExprType returns one shared ResolvedType per distinct (type, nullable)
// pair, since most expressions repeat a few thousand types. Callers treat
// looked-up types as read-only. Only the sequential indexing pass calls it.
func (o *Oracle) internExprType(fqn string, nullable bool) *typeinfer.ResolvedType {
	key := exprTypeKey{fqn: fqn, nullable: nullable}
	if t, ok := o.exprTypes[key]; ok {
		return t
	}
	t := makeResolvedType(fqn, nullable)
	if o.exprTypes == nil {
		o.exprTypes = make(map[exprTypeKey]*typeinfer.ResolvedType)
	}
	o.exprTypes[key] = t
	return t
}

func makeResolvedType(fqn string, nullable bool) *typeinfer.ResolvedType {
	// krit-fir writes a nullable type with its marker (`kotlin.String?`) as
	// well as nullable=true, where source inference keeps FQN and Name bare
	// and sets Nullable. Strip it so a rule comparing FQNs sees the same type
	// with and without the oracle (#1869).
	if bare, ok := trimNullableMarker(fqn); ok {
		fqn, nullable = bare, true
	}
	if isErrorType(fqn) {
		// Unresolved type: report unknown nullability so nullability-based
		// rules fall through / skip instead of treating it as non-null.
		return typeinfer.UnknownType()
	}
	name := simpleNameOf(fqn)
	kind := typeinfer.TypeClass
	if _, ok := typeinfer.PrimitiveTypes[name]; ok {
		kind = typeinfer.TypePrimitive
	}
	if name == "Unit" {
		kind = typeinfer.TypeUnit
	}
	if name == "Nothing" {
		kind = typeinfer.TypeNothing
	}
	if nullable {
		kind = typeinfer.TypeNullable
	}
	return &typeinfer.ResolvedType{
		Name:     name,
		FQN:      fqn,
		Kind:     kind,
		Nullable: nullable,
		Resolved: true,
	}
}

// LookupFunction returns the return type of a function by key (e.g., "ClassName.methodName").
func (o *Oracle) LookupFunction(key string) *typeinfer.ResolvedType {
	if rt, ok := o.functions[key]; ok {
		o.funcHits.Add(1)
		return rt
	}
	o.funcMisses.Add(1)
	return nil
}

// LookupExpression returns the compiler-resolved type for an expression at a
// specific source position (1-based line and column).
func (o *Oracle) LookupExpression(filePath string, line, col int) *typeinfer.ResolvedType {
	fileExprs := o.expressions[o.fileKey(filePath)]
	if fileExprs == nil {
		o.exprMisses.Add(1)
		return nil
	}
	if rt, ok := fileExprs[packLineCol(line, col)]; ok {
		o.exprHits.Add(1)
		return rt
	}
	o.exprMisses.Add(1)
	return nil
}

// LookupExpressionFlat returns the compiler-resolved type for the FlatNode's
// byte range when byte-range oracle data is available, falling back to the
// legacy line/column lookup otherwise.
func (o *Oracle) LookupExpressionFlat(file *scanner.File, idx uint32) *typeinfer.ResolvedType {
	if file == nil {
		return nil
	}
	if fact := o.lookupRangeFact(file, idx); fact != nil && fact.typ != nil {
		o.exprHits.Add(1)
		return fact.typ
	}
	// With byte ranges, a missing fact means the compiler recorded nothing for this node. The line:col
	// key would return the fact of a different expression that starts at the same position, such as the
	// call `x.orEmpty()` for its receiver `x`.
	if len(o.expressionRanges[o.fileKey(file.Path)]) > 0 {
		return nil
	}
	return o.LookupExpression(file.Path, file.FlatRow(idx)+1, file.FlatCol(idx)+1)
}

// LookupExpressionSmartCastDeclsFlat returns the files declaring the properties
// a stable smart cast behind LookupExpressionFlat's type relies on.
func (o *Oracle) LookupExpressionSmartCastDeclsFlat(file *scanner.File, idx uint32) []string {
	if fact := o.lookupRangeFact(file, idx); fact != nil && fact.typ != nil {
		return fact.smartCastDecls()
	}
	return nil
}

// LookupAnnotations returns annotation FQNs for a class or member key
// (e.g., "ClassName" or "ClassName.memberName").
func (o *Oracle) LookupAnnotations(key string) []string {
	return o.annotations[key]
}

// LookupCallTargetAnnotations returns annotation FQNs recorded directly on the
// resolved call-target symbol at the given source position. These are captured
// during krit-fir call resolution and require no declaration extraction.
func (o *Oracle) LookupCallTargetAnnotations(filePath string, line, col int) []string {
	fileCTAs := o.callTargetAnnotations[o.fileKey(filePath)]
	if fileCTAs == nil {
		return nil
	}
	return fileCTAs[packLineCol(line, col)]
}

// LookupCallTargetAnnotationsFlat returns annotations recorded on the resolved
// symbol for the FlatNode's byte range, falling back to line/column lookup.
func (o *Oracle) LookupCallTargetAnnotationsFlat(file *scanner.File, idx uint32) []string {
	if file == nil {
		return nil
	}
	if fact := o.lookupRangeFact(file, idx); fact != nil {
		if ann := fact.annotations(); len(ann) > 0 {
			return append([]string(nil), ann...)
		}
		if fact.spans(file, idx) {
			return nil
		}
	}
	return o.LookupCallTargetAnnotations(file.Path, file.FlatRow(idx)+1, file.FlatCol(idx)+1)
}

// LookupCallTarget returns the FQN of the resolved call target for an
// expression at a specific source position (1-based line and column).
func (o *Oracle) LookupCallTarget(filePath string, line, col int) string {
	fileCTs := o.callTargets[o.fileKey(filePath)]
	if fileCTs == nil {
		return ""
	}
	return fileCTs[packLineCol(line, col)]
}

// LookupCallTargetFlat returns the FQN of the resolved call target for a
// FlatNode's byte range, falling back to line/column lookup.
func (o *Oracle) LookupCallTargetFlat(file *scanner.File, idx uint32) string {
	if file == nil {
		return ""
	}
	if fact := o.lookupRangeFact(file, idx); fact != nil {
		if fact.target != "" {
			return fact.target
		}
		if fact.spans(file, idx) {
			return ""
		}
	}
	return o.LookupCallTarget(file.Path, file.FlatRow(idx)+1, file.FlatCol(idx)+1)
}

// LookupCallTargetSuspend returns whether an oracle-resolved callable target is
// suspend at a specific source position. ok is false when the target is absent
// or came from lexical fallback rather than oracle resolution.
func (o *Oracle) LookupCallTargetSuspend(filePath string, line, col int) (isSuspend bool, ok bool) {
	key := packLineCol(line, col)
	fileResolved := o.callTargetResolved[o.fileKey(filePath)]
	if fileResolved == nil || !fileResolved[key] {
		return false, false
	}
	fileSuspend := o.callTargetSuspend[o.fileKey(filePath)]
	return fileSuspend != nil && fileSuspend[key], true
}

// LookupCallTargetSuspendFlat returns suspend-call evidence for the FlatNode's
// byte range, falling back to line/column lookup.
func (o *Oracle) LookupCallTargetSuspendFlat(file *scanner.File, idx uint32) (bool, bool) {
	if file == nil {
		return false, false
	}
	if fact := o.lookupRangeFact(file, idx); fact != nil {
		if fact.resolved {
			return fact.suspend, true
		}
		if fact.spans(file, idx) {
			return false, false
		}
	}
	return o.LookupCallTargetSuspend(file.Path, file.FlatRow(idx)+1, file.FlatCol(idx)+1)
}

// spans reports whether the fact covers exactly the node. The line:col fallback must not answer
// for such a node: its key can hold another expression starting at the same position.
func (r *expressionRange) spans(file *scanner.File, idx uint32) bool {
	return int(r.start) == int(file.FlatStartByte(idx)) && int(r.end) == int(file.FlatEndByte(idx))
}

func (o *Oracle) lookupRangeFact(file *scanner.File, idx uint32) *expressionRange {
	if file == nil {
		return nil
	}
	ranges := o.expressionRanges[o.fileKey(file.Path)]
	if len(ranges) == 0 {
		return nil
	}
	start := int(file.FlatStartByte(idx))
	end := int(file.FlatEndByte(idx))
	if end <= start {
		return nil
	}
	var best *expressionRange
	bestSpan := -1
	for i := range ranges {
		r := &ranges[i]
		rStart, rEnd := int(r.start), int(r.end)
		if rStart < start || rEnd > end {
			continue
		}
		if rStart == start && rEnd == end {
			return r
		}
		// A fact for a part of the node speaks for the node only when the rest is a wrapper such as
		// `!!`, `?` or parentheses. A call argument or index key is a different expression.
		if !onlyWrapperBytes(file.Content, start, rStart) || !onlyWrapperBytes(file.Content, rEnd, end) {
			continue
		}
		// Prefer the LARGEST contained fact — the sub-expression closest to
		// the whole queried node. The smallest contained fact is an inner
		// token (a call argument, an index key, a cast source) whose type is
		// not the type of the outer expression; returning it made the
		// redundant-null-safety rules read `getX(arg)!!` / `m[k]!!` /
		// `x as? T` as non-null (the argument/key/source type) and emit false
		// positives, discarding the correctly-resolved nullable outer type.
		span := rEnd - rStart
		if span > bestSpan {
			best = r
			bestSpan = span
		}
	}
	return best
}

// onlyWrapperBytes reports whether content[from:to] holds only whitespace, parentheses and the `!`/`?`
// postfix markers.
func onlyWrapperBytes(content []byte, from, to int) bool {
	if from < 0 || to > len(content) || from > to {
		return false
	}
	for _, b := range content[from:to] {
		switch b {
		case ' ', '\t', '\n', '\r', '(', ')', '!', '?':
		default:
			return false
		}
	}
	return true
}

// LookupDiagnostics returns compiler diagnostics for a source file.
func (o *Oracle) LookupDiagnostics(filePath string) []Diagnostic {
	file := o.raw.Files[o.fileKey(filePath)]
	if file == nil || len(file.Diagnostics) == 0 {
		return nil
	}
	result := make([]Diagnostic, len(file.Diagnostics))
	for i, d := range file.Diagnostics {
		result[i] = *d
	}
	return result
}

// LookupDiagnosticsForFlatRange returns diagnostics whose byte range is inside
// the FlatNode. When old oracle data has no byte ranges it falls back to row
// containment so existing caches remain usable.
func (o *Oracle) LookupDiagnosticsForFlatRange(file *scanner.File, idx uint32) []Diagnostic {
	if file == nil {
		return nil
	}
	diags := o.LookupDiagnostics(file.Path)
	if len(diags) == 0 {
		return nil
	}
	start := int(file.FlatStartByte(idx))
	end := int(file.FlatEndByte(idx))
	startLine := file.FlatRow(idx) + 1
	endLine := startLine
	if end > start {
		for i := start; i < end && i < len(file.Content); i++ {
			if file.Content[i] == '\n' {
				endLine++
			}
		}
	}
	out := make([]Diagnostic, 0, len(diags))
	for _, d := range diags {
		if d.EndByte > d.StartByte {
			if d.StartByte >= start && d.EndByte <= end {
				out = append(out, d)
			}
			continue
		}
		if d.Line >= startLine && d.Line <= endLine {
			out = append(out, d)
		}
	}
	return out
}

// Compile-time check that Oracle implements Lookup.
var _ Lookup = (*Oracle)(nil)

func simpleNameOf(fqn string) string {
	if idx := strings.LastIndex(fqn, "."); idx >= 0 {
		return fqn[idx+1:]
	}
	return fqn
}
