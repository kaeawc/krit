package oracle

import (
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// DeclLocation describes where a declaration was defined.
//
// Line and Column are 1-based when known. The current oracle JSON does not
// emit per-declaration source positions, so Line and Column are zero until
// krit-fir starts emitting them; File and Signature are always populated.
type DeclLocation struct {
	FQN       string
	Kind      string
	File      string
	JARPath   string
	Line      int
	Column    int
	Signature string
	// NameStart and NameEnd are the UTF-8 byte span of a top-level
	// declaration's name; zero for other declarations.
	NameStart int
	NameEnd   int
	// OverloadKey is a top-level declaration's TopLevel.Signature, which tells
	// the overloads of one FQN apart; empty for other declarations.
	OverloadKey string
	// Visibility is a top-level declaration's TopLevel.Visibility.
	Visibility string
}

// ReferenceLocation is a single use of a symbol. A declaration record has
// IsDeclaration set and no position. For a call, Line and Column
// mark the start of the whole call expression (the receiver in `repo.load()`),
// and StartByte and EndByte are its UTF-8 byte span as FIR recorded it; both
// are zero when the oracle did not record a span. A callable reference
// (`::load`, IsCallableRef) is located the same way.
type ReferenceLocation struct {
	FQN           string
	File          string
	Line          int
	Column        int
	StartByte     int
	EndByte       int
	IsDeclaration bool
	// OverloadKey is the signature of the top-level overload the use resolved
	// to, as in DeclLocation.OverloadKey; empty for a member target or when the
	// oracle did not record one.
	OverloadKey   string
	IsCallableRef bool
}

// TypeInfo is a parsed expression type, with generic arguments recovered from
// the oracle's textual type representation.
type TypeInfo struct {
	FQN       string
	Nullable  bool
	Arguments []TypeInfo
}

// Index provides O(1) reverse lookups from FQN to declaration and references,
// plus O(1) expression-id to type lookups, over an assembled Data.
//
// Index is safe for concurrent reads alongside ApplyFileUpdate / RemoveFile
// mutations from a single writer (typically the LSP didChange handler).
type Index struct {
	mu          sync.RWMutex
	decls       map[string]*DeclLocation
	refs        map[string][]ReferenceLocation
	exprs       map[string]TypeInfo
	simpleNames map[string][]*DeclLocation
	// topLevel[fqn] holds every top-level declaration of fqn, overloads
	// included; fileTopLevel[path] the FQNs path declares there.
	topLevel     map[string][]*DeclLocation
	fileTopLevel map[string][]string
	// fileMemberRefs[path] holds the FQNs path names only through callable
	// references to members, which fileFQNs leaves out (see ingestFile).
	fileMemberRefs map[string]map[string]struct{}
	// sigPool keeps one copy of each overload signature string.
	sigPool map[string]string

	// fileFQNs[path] holds every FQN that has either a declaration or a
	// reference originating from path. Lets ApplyFileUpdate evict file
	// entries in time linear in the file's contribution rather than the
	// total index size.
	fileFQNs     map[string][]string
	fileExprKeys map[string][]string

	// dropped[path] holds the FQNs path had records for when RemoveFile
	// removed them, until ApplyFileUpdate indexes path again.
	dropped map[string]map[string]struct{}

	// gen counts the RemoveFile and ApplyFileUpdate calls (see Generation).
	gen atomic.Uint64
	// keyGen counts the ApplyFileUpdate calls under new keys (see KeyGeneration).
	keyGen atomic.Uint64
}

// BuildIndex constructs the reverse lookup from an assembled Data. One
// linear pass over declarations and one pass over every file's expressions.
func BuildIndex(raw *Data) *Index {
	if raw == nil {
		return newEmptyIndex()
	}

	declCap := len(raw.Dependencies)
	exprCap := 0
	for _, file := range raw.Files {
		if file == nil {
			continue
		}
		declCap += len(file.Declarations) * 4
		exprCap += len(file.Expressions)
	}
	idx := &Index{
		decls:          make(map[string]*DeclLocation, declCap),
		refs:           make(map[string][]ReferenceLocation, declCap),
		exprs:          make(map[string]TypeInfo, exprCap),
		simpleNames:    make(map[string][]*DeclLocation, declCap),
		topLevel:       map[string][]*DeclLocation{},
		fileTopLevel:   map[string][]string{},
		fileMemberRefs: map[string]map[string]struct{}{},
		sigPool:        map[string]string{},
		fileFQNs:       make(map[string][]string),
		fileExprKeys:   make(map[string][]string),
		dropped:        map[string]map[string]struct{}{},
	}

	for path, file := range raw.Files {
		if file == nil {
			continue
		}
		idx.ingestFile(path, file)
	}

	for fqn, cls := range raw.Dependencies {
		if cls == nil || fqn == "" {
			continue
		}
		if _, exists := idx.decls[fqn]; exists {
			continue
		}
		decl := &DeclLocation{
			FQN:       fqn,
			Kind:      cls.Kind,
			JARPath:   cls.JARPath,
			Signature: renderClassSignature(fqn, cls),
		}
		idx.decls[fqn] = decl
		idx.indexSimpleName(decl)
	}

	return idx
}

func newEmptyIndex() *Index {
	return &Index{
		decls:          map[string]*DeclLocation{},
		refs:           map[string][]ReferenceLocation{},
		exprs:          map[string]TypeInfo{},
		simpleNames:    map[string][]*DeclLocation{},
		topLevel:       map[string][]*DeclLocation{},
		fileTopLevel:   map[string][]string{},
		fileMemberRefs: map[string]map[string]struct{}{},
		sigPool:        map[string]string{},
		fileFQNs:       map[string][]string{},
		fileExprKeys:   map[string][]string{},
		dropped:        map[string]map[string]struct{}{},
	}
}

func (idx *Index) indexSimpleName(decl *DeclLocation) {
	name := simpleName(decl.FQN)
	if name == "" {
		return
	}
	idx.simpleNames[name] = append(idx.simpleNames[name], decl)
}

func (idx *Index) unindexSimpleName(decl *DeclLocation) {
	name := simpleName(decl.FQN)
	if name == "" {
		return
	}
	bucket := idx.simpleNames[name]
	if len(bucket) == 0 {
		return
	}
	filtered := slices.DeleteFunc(bucket, func(d *DeclLocation) bool {
		return d == decl
	})
	if len(filtered) == 0 {
		delete(idx.simpleNames, name)
	} else {
		idx.simpleNames[name] = filtered
	}
}

func simpleName(fqn string) string {
	if i := strings.LastIndexByte(fqn, '.'); i >= 0 {
		return fqn[i+1:]
	}
	return fqn
}

// ingestFile inserts every declaration, reference, and expression entry from
// file into idx. Caller must hold the write lock when invoked from a mutation
// path; safe to call lock-free during BuildIndex.
func (idx *Index) ingestFile(path string, file *File) {
	if file == nil {
		return
	}
	seen := map[string]struct{}{}
	tracked := func(fqn string) bool {
		_, ok := seen[fqn]
		return ok
	}
	track := func(fqn string) {
		if _, ok := seen[fqn]; ok {
			return
		}
		seen[fqn] = struct{}{}
		idx.fileFQNs[path] = append(idx.fileFQNs[path], fqn)
	}

	for _, cls := range file.Declarations {
		if cls == nil || cls.FQN == "" {
			continue
		}
		clsDecl := &DeclLocation{
			FQN:       cls.FQN,
			Kind:      cls.Kind,
			File:      path,
			Line:      cls.Line,
			Column:    cls.Column,
			Signature: renderClassSignature(cls.FQN, cls),
		}
		idx.decls[cls.FQN] = clsDecl
		idx.indexSimpleName(clsDecl)
		idx.refs[cls.FQN] = append(idx.refs[cls.FQN], ReferenceLocation{
			FQN:           cls.FQN,
			File:          path,
			IsDeclaration: true,
		})
		track(cls.FQN)
		for _, m := range cls.Members {
			if m == nil || m.Name == "" {
				continue
			}
			memberFQN := cls.FQN + "." + m.Name
			memberDecl := &DeclLocation{
				FQN:       memberFQN,
				Kind:      m.Kind,
				File:      path,
				Line:      m.Line,
				Column:    m.Column,
				Signature: renderMemberSignature(m),
			}
			idx.decls[memberFQN] = memberDecl
			idx.indexSimpleName(memberDecl)
			idx.refs[memberFQN] = append(idx.refs[memberFQN], ReferenceLocation{
				FQN:           memberFQN,
				File:          path,
				IsDeclaration: true,
			})
			track(memberFQN)
		}
	}
	idx.ingestTopLevel(path, file.TopLevel, track)
	for pos, et := range file.Expressions {
		if et == nil {
			continue
		}
		key, _, ok := parseExpressionKey(pos)
		if !ok {
			continue
		}
		exprKey := path + ":" + pos
		idx.exprs[exprKey] = parseTypeInfo(et.Type, et.Nullable)
		idx.fileExprKeys[path] = append(idx.fileExprKeys[path], exprKey)
		use := func(fqn, overloadKey string, callableRef bool) {
			idx.refs[fqn] = append(idx.refs[fqn], ReferenceLocation{
				FQN:           fqn,
				File:          path,
				Line:          int(key >> 32),
				Column:        int(uint32(key)),
				StartByte:     et.StartByte,
				EndByte:       et.EndByte,
				OverloadKey:   idx.intern(overloadKey),
				IsCallableRef: callableRef,
			})
			// A callable reference to a member stays out of fileFQNs, so
			// DroppedFiles answers a member rename as it did before callable
			// references were recorded; fileMemberRefs still evicts it.
			if callableRef && overloadKey == "" && !tracked(fqn) {
				refs := idx.fileMemberRefs[path]
				if refs == nil {
					refs = map[string]struct{}{}
					idx.fileMemberRefs[path] = refs
				}
				refs[fqn] = struct{}{}
				return
			}
			track(fqn)
		}
		if et.CallTarget != "" {
			use(et.CallTarget, et.CallTargetSignature, false)
		}
		if et.ReferenceTarget != "" {
			use(et.ReferenceTarget, et.ReferenceTargetSignature, true)
		}
	}
}

// ingestTopLevel records the top-level declarations path declares. They stay
// out of decls and simpleNames, so lookups by FQN or simple name do not see
// them; FindTopLevel does. track adds each FQN to fileFQNs, so a file that
// declares only top-level members is listed by Files and marked dropped.
func (idx *Index) ingestTopLevel(path string, decls []*TopLevel, track func(string)) {
	for _, t := range decls {
		if t == nil || t.FQN == "" {
			continue
		}
		if !slices.Contains(idx.fileTopLevel[path], t.FQN) {
			idx.fileTopLevel[path] = append(idx.fileTopLevel[path], t.FQN)
		}
		track(t.FQN)
		idx.topLevel[t.FQN] = append(idx.topLevel[t.FQN], &DeclLocation{
			FQN:         t.FQN,
			Kind:        t.Kind,
			File:        path,
			Signature:   renderTopLevelSignature(t),
			NameStart:   t.NameStartByte,
			NameEnd:     t.NameEndByte,
			OverloadKey: idx.intern(t.Signature),
			Visibility:  t.Visibility,
		})
	}
}

// intern returns the index's one copy of s, so the many uses of one overload
// do not each keep their own signature string. The caller holds the write
// lock or is building the index.
func (idx *Index) intern(s string) string {
	if s == "" {
		return ""
	}
	if c, ok := idx.sigPool[s]; ok {
		return c
	}
	idx.sigPool[s] = s
	return s
}

// RemoveFile evicts every decl, ref, and expression entry that originated from
// path, and remembers the FQNs path had records for (see DroppedFiles). Linear
// in the number of entries removed, not in total index size. Safe to call
// concurrently with reads.
func (idx *Index) RemoveFile(path string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.gen.Add(1)
	idx.dropFileLocked(path)
}

// Generation returns a number that changes whenever RemoveFile or
// ApplyFileUpdate changes the index, so a reader can tell whether the records
// it read are still the index's.
func (idx *Index) Generation() uint64 {
	return idx.gen.Load()
}

func (idx *Index) dropFileLocked(path string) {
	if fqns := idx.fileFQNs[path]; len(fqns) > 0 {
		set := idx.dropped[path]
		if set == nil {
			if idx.dropped == nil {
				idx.dropped = map[string]map[string]struct{}{}
			}
			set = map[string]struct{}{}
			idx.dropped[path] = set
		}
		for _, fqn := range fqns {
			set[fqn] = struct{}{}
		}
	}
	idx.removeFileLocked(path)
}

// DroppedFiles returns, sorted, the files whose records RemoveFile removed
// while they still named fqn, and that have not been indexed again since.
// Their current text may use fqn in places the index no longer records.
func (idx *Index) DroppedFiles(fqn string) []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	var out []string
	for path, fqns := range idx.dropped {
		if _, ok := fqns[fqn]; ok {
			out = append(out, path)
		}
	}
	slices.Sort(out)
	return out
}

// DroppedPaths returns, sorted, every file whose records RemoveFile removed
// and that has not been indexed again since.
func (idx *Index) DroppedPaths() []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := make([]string, 0, len(idx.dropped))
	for path := range idx.dropped {
		out = append(out, path)
	}
	slices.Sort(out)
	return out
}

func (idx *Index) removeFileLocked(path string) {
	memberRefs := make([]string, 0, len(idx.fileMemberRefs[path]))
	for fqn := range idx.fileMemberRefs[path] {
		memberRefs = append(memberRefs, fqn)
	}
	for _, fqn := range slices.Concat(idx.fileFQNs[path], memberRefs) {
		if d, ok := idx.decls[fqn]; ok && d.File == path {
			idx.unindexSimpleName(d)
			delete(idx.decls, fqn)
		}
		refs := idx.refs[fqn]
		if len(refs) == 0 {
			continue
		}
		// In-place filter is safe because FindReferencesByFQN returns a copy.
		filtered := slices.DeleteFunc(refs, func(r ReferenceLocation) bool {
			return r.File == path
		})
		if len(filtered) == 0 {
			delete(idx.refs, fqn)
		} else {
			idx.refs[fqn] = filtered
		}
	}
	delete(idx.fileFQNs, path)
	delete(idx.fileMemberRefs, path)

	for _, fqn := range idx.fileTopLevel[path] {
		kept := slices.DeleteFunc(idx.topLevel[fqn], func(d *DeclLocation) bool { return d.File == path })
		if len(kept) == 0 {
			delete(idx.topLevel, fqn)
		} else {
			idx.topLevel[fqn] = kept
		}
	}
	delete(idx.fileTopLevel, path)

	for _, k := range idx.fileExprKeys[path] {
		delete(idx.exprs, k)
	}
	delete(idx.fileExprKeys, path)
}

// ApplyFileUpdate replaces every entry sourced from path with entries derived
// from file. Passing a nil file is equivalent to RemoveFile(path).
// Safe to call concurrently with reads.
func (idx *Index) ApplyFileUpdate(path string, file *File) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.gen.Add(1)
	if file == nil {
		idx.dropFileLocked(path)
		return
	}
	_, hasDecls := idx.fileFQNs[path]
	_, hasExprs := idx.fileExprKeys[path]
	if _, wasDropped := idx.dropped[path]; !hasDecls && !hasExprs && !wasDropped {
		idx.keyGen.Add(1)
	}
	idx.removeFileLocked(path)
	delete(idx.dropped, path)
	idx.ingestFile(path, file)
}

// KeyGeneration returns a number that changes whenever ApplyFileUpdate records
// a path that Files and DroppedPaths did not list, so a reader can cache keys.
func (idx *Index) KeyGeneration() uint64 {
	return idx.keyGen.Load()
}

// FilesAndDropped returns, in one snapshot, the path of every file with
// indexed entries and of every dropped file, in no order. A file restored
// between two separate reads would otherwise appear in neither.
func (idx *Index) FilesAndDropped() []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	out := idx.filesLocked()
	for path := range idx.dropped {
		out = append(out, path)
	}
	return out
}

// Files returns the path of every file with indexed entries, in no order.
func (idx *Index) Files() []string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.filesLocked()
}

func (idx *Index) filesLocked() []string {
	files := make([]string, 0, len(idx.fileFQNs)+len(idx.fileExprKeys))
	for path := range idx.fileFQNs {
		files = append(files, path)
	}
	for path := range idx.fileExprKeys {
		if _, ok := idx.fileFQNs[path]; !ok {
			files = append(files, path)
		}
	}
	return files
}

// FindDeclarationByFQN returns the declaration record for fqn.
func (idx *Index) FindDeclarationByFQN(fqn string) (*DeclLocation, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	d, ok := idx.decls[fqn]
	return d, ok
}

// ForEachDeclaration calls fn for every declaration in the index, in no
// particular order, until fn returns false. fn runs under the read lock, so
// it must not call back into idx.
func (idx *Index) ForEachDeclaration(fn func(*DeclLocation) bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	for _, d := range idx.decls {
		if !fn(d) {
			return
		}
	}
}

// FindDeclarationBySimpleName returns every declaration whose FQN ends in
// `.name` (or whose FQN equals name for top-level declarations without a
// package).
func (idx *Index) FindDeclarationBySimpleName(name string) []*DeclLocation {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	bucket := idx.simpleNames[name]
	if len(bucket) == 0 {
		return nil
	}
	out := make([]*DeclLocation, len(bucket))
	copy(out, bucket)
	return out
}

// CallTargetAt returns the FQN the oracle resolved for a call recorded in path
// on line (1-based) at a column in [startCol, endCol) whose callee is named
// callee. A constructor target `pkg.C.<init>` has the callee name `C`. It
// returns false when no such call is recorded there or when those calls
// resolve to different FQNs. Columns are 1-based UTF-16 columns, as FIR
// records them.
func (idx *Index) CallTargetAt(path string, line, startCol, endCol int, callee string) (string, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	found := ""
	for _, fqn := range idx.fileFQNs[path] {
		for _, ref := range idx.refs[fqn] {
			if ref.IsDeclaration || ref.IsCallableRef || ref.File != path || ref.Line != line {
				continue
			}
			if ref.Column < startCol || ref.Column >= endCol {
				continue
			}
			if CalleeName(ref.FQN) != callee {
				continue
			}
			if found != "" && found != ref.FQN {
				return "", false
			}
			found = ref.FQN
		}
	}
	return found, found != ""
}

// ConstructorSuffix ends the call target FQN FIR records for a constructor call.
const ConstructorSuffix = ".<init>"

// CalleeName returns the name written at a call site of fqn: its last segment,
// or the class name for a constructor target `pkg.C.<init>`.
func CalleeName(fqn string) string {
	fqn = strings.TrimSuffix(fqn, ConstructorSuffix)
	if i := strings.LastIndexByte(fqn, '.'); i >= 0 {
		return fqn[i+1:]
	}
	return fqn
}

// FindReferencesByFQN returns every recorded call of fqn, including the
// declaration site itself, but no callable reference (see
// FindCallableReferencesByFQN). The returned slice is a copy; the caller may
// retain it across subsequent index mutations.
func (idx *Index) FindReferencesByFQN(fqn string) []ReferenceLocation {
	return idx.referencesByFQN(fqn, false)
}

// FindCallableReferencesByFQN returns every recorded callable reference
// (`::load`, `repo::load`) to fqn. The returned slice is a copy.
func (idx *Index) FindCallableReferencesByFQN(fqn string) []ReferenceLocation {
	return idx.referencesByFQN(fqn, true)
}

// TopLevelUsesInFile returns every recorded call and callable reference in
// path that names a top-level overload (OverloadKey set), in no order. The
// returned slice is a copy.
func (idx *Index) TopLevelUsesInFile(path string) []ReferenceLocation {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	var out []ReferenceLocation
	for _, fqn := range idx.fileFQNs[path] {
		for _, ref := range idx.refs[fqn] {
			if ref.File == path && !ref.IsDeclaration && ref.OverloadKey != "" {
				out = append(out, ref)
			}
		}
	}
	return out
}

func (idx *Index) referencesByFQN(fqn string, callableRefs bool) []ReferenceLocation {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	var out []ReferenceLocation
	for _, ref := range idx.refs[fqn] {
		if ref.IsCallableRef == callableRefs {
			out = append(out, ref)
		}
	}
	return out
}

// FindTopLevel returns every top-level declaration of fqn, one per overload,
// in no particular order. The returned slice is a copy.
func (idx *Index) FindTopLevel(fqn string) []*DeclLocation {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return slices.Clone(idx.topLevel[fqn])
}

// FindTopLevelBySignature returns every top-level declaration of fqn whose
// OverloadKey is signature, sorted by file. More than one is an ambiguity the
// caller must resolve or refuse: two files' private declarations, two
// modules' internal ones, expect and actual, or one per Android flavor.
func (idx *Index) FindTopLevelBySignature(fqn, signature string) []*DeclLocation {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.topLevelBySignatureLocked(fqn, signature)
}

func (idx *Index) topLevelBySignatureLocked(fqn, signature string) []*DeclLocation {
	var out []*DeclLocation
	for _, d := range idx.topLevel[fqn] {
		if d.OverloadKey == signature {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b *DeclLocation) int { return strings.Compare(a.File, b.File) })
	return out
}

// TopLevelTargets returns the top-level declarations ref can resolve to. A
// private declaration matches only a use in its own file, since no other file
// can see it. More than one result is ambiguous (internal declarations of two
// modules, expect and actual), none is unknown.
func (idx *Index) TopLevelTargets(ref ReferenceLocation) []*DeclLocation {
	if ref.OverloadKey == "" {
		return nil
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return slices.DeleteFunc(idx.topLevelBySignatureLocked(ref.FQN, ref.OverloadKey), func(d *DeclLocation) bool {
		return d.Visibility == "private" && d.File != ref.File
	})
}

// TypeAtExpression returns the resolved type for an expression. The exprId is
// "filePath:line:col" using the oracle's 1-based line and column.
func (idx *Index) TypeAtExpression(exprID string) (TypeInfo, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	t, ok := idx.exprs[exprID]
	return t, ok
}

func parseTypeInfo(raw string, nullable bool) TypeInfo {
	raw = strings.TrimSpace(raw)
	if strings.HasSuffix(raw, "?") {
		nullable = true
		raw = strings.TrimSuffix(raw, "?")
	}
	lt := strings.IndexByte(raw, '<')
	if lt < 0 || !strings.HasSuffix(raw, ">") {
		return TypeInfo{FQN: raw, Nullable: nullable}
	}
	out := TypeInfo{FQN: raw[:lt], Nullable: nullable}
	for _, arg := range splitTopLevel(raw[lt+1 : len(raw)-1]) {
		out.Arguments = append(out.Arguments, parseTypeInfo(arg, false))
	}
	return out
}

func splitTopLevel(s string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '<':
			depth++
		case '>':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	parts = append(parts, strings.TrimSpace(s[start:]))
	return parts
}

func renderClassSignature(fqn string, cls *Class) string {
	kind := cls.Kind
	if kind == "" {
		kind = "class"
	}
	return kind + " " + fqn
}

func renderTopLevelSignature(t *TopLevel) string {
	if t.Kind == "property" {
		return "val " + t.Name
	}
	return "fun " + t.Name
}

func renderMemberSignature(m *Member) string {
	switch m.Kind {
	case "function":
		var b strings.Builder
		b.WriteString("fun ")
		b.WriteString(m.Name)
		b.WriteByte('(')
		for i, p := range m.Params {
			if i > 0 {
				b.WriteString(", ")
			}
			if p == nil {
				continue
			}
			b.WriteString(p.Name)
			b.WriteString(": ")
			b.WriteString(p.Type)
			if p.Nullable {
				b.WriteByte('?')
			}
		}
		b.WriteByte(')')
		if m.ReturnType != "" {
			b.WriteString(": ")
			b.WriteString(m.ReturnType)
			if m.Nullable {
				b.WriteByte('?')
			}
		}
		return b.String()
	case "property":
		s := "val " + m.Name
		if m.ReturnType != "" {
			s += ": " + m.ReturnType
			if m.Nullable {
				s += "?"
			}
		}
		return s
	default:
		return m.Kind + " " + m.Name
	}
}
