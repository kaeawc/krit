package rules

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	api "github.com/kaeawc/krit/internal/rules/api"
)

// TestRegistryIsSortedAndUnique pins the order finalizeRegistry establishes:
// api.Registry is sorted by rule ID and holds each ID once, so listing,
// SARIF and schema output do not depend on file names or init order (#2193).
func TestRegistryIsSortedAndUnique(t *testing.T) {
	if len(api.Registry) == 0 {
		t.Fatal("rule registry is empty")
	}
	for i := 1; i < len(api.Registry); i++ {
		prev, cur := api.Registry[i-1].ID, api.Registry[i].ID
		if prev == cur {
			t.Errorf("rule %q is registered more than once", cur)
		}
		if prev > cur {
			t.Errorf("api.Registry is not sorted by ID: %q precedes %q", prev, cur)
		}
	}
}

// TestMetaProvidersAreSortedAndUnique checks the derived meta-provider list.
func TestMetaProvidersAreSortedAndUnique(t *testing.T) {
	providers := AllMetaProviders()
	if len(providers) == 0 {
		t.Fatal("no meta providers")
	}
	ids := make([]string, len(providers))
	for i, p := range providers {
		ids[i] = p.Meta().ID
	}
	if !sort.StringsAreSorted(ids) {
		t.Error("AllMetaProviders is not sorted by Meta().ID")
	}
	for i := 1; i < len(ids); i++ {
		if ids[i] == ids[i-1] {
			t.Errorf("meta provider %q appears more than once", ids[i])
		}
	}
}

// TestSecurityTaxonomyApplied fails when finalizeRegistry runs before some
// rule file's init(), which would leave a mapped rule without its taxonomy.
func TestSecurityTaxonomyApplied(t *testing.T) {
	byID := make(map[string]*api.Rule, len(api.Registry))
	for _, r := range api.Registry {
		byID[r.ID] = r
	}
	for id := range securityTaxonomyByRuleID {
		r, ok := byID[id]
		if !ok {
			continue
		}
		if r.Security == nil {
			t.Errorf("rule %s has a security taxonomy mapping but Security is nil", id)
		}
	}
}

type rulesPackageFile struct {
	name string
	file *ast.File
}

func parseRulesPackageFiles(t *testing.T) []rulesPackageFile {
	t.Helper()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []rulesPackageFile
	fset := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, path, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, rulesPackageFile{name: path, file: f})
	}
	return out
}

func receiverTypeName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return ""
	}
	expr := fd.Recv.List[0].Type
	if star, ok := expr.(*ast.StarExpr); ok {
		expr = star.X
	}
	if ident, ok := expr.(*ast.Ident); ok {
		return ident.Name
	}
	return ""
}

// TestEveryMetaTypeIsRegistered replaces the hand-maintained
// AllMetaProviders list: a type in this package that declares Meta() must be
// the Implementation of some registered rule, or its descriptor is never read.
func TestEveryMetaTypeIsRegistered(t *testing.T) {
	registered := map[string]bool{}
	for _, r := range api.Registry {
		if r.Implementation == nil {
			continue
		}
		typ := reflect.TypeOf(r.Implementation)
		for typ.Kind() == reflect.Pointer {
			typ = typ.Elem()
		}
		if typ.PkgPath() == reflect.TypeOf(rulesPackageFile{}).PkgPath() {
			registered[typ.Name()] = true
		}
	}
	for _, pf := range parseRulesPackageFiles(t) {
		for _, decl := range pf.file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Name.Name != "Meta" {
				continue
			}
			name := receiverTypeName(fd)
			if name == "" || registered[name] {
				continue
			}
			t.Errorf("%s: %s declares Meta() but no registered rule uses it as Implementation; register the rule from an init() in its file", pf.name, name)
		}
	}
}

// TestNoCentralRegistrationList keeps rule registration local to each file:
// an init() may call at most one register* function, so no file becomes a
// list every rule PR edits (#2193).
func TestNoCentralRegistrationList(t *testing.T) {
	for _, pf := range parseRulesPackageFiles(t) {
		for _, decl := range pf.file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Recv != nil || fd.Name.Name != "init" || fd.Body == nil {
				continue
			}
			calls := 0
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if ident, ok := call.Fun.(*ast.Ident); ok && strings.HasPrefix(ident.Name, "register") {
					calls++
				}
				return true
			})
			if calls > 1 {
				t.Errorf("%s: an init() calls %d register functions; give each registration function its own init() in its own file instead of a central list", pf.name, calls)
			}
		}
	}
}
