package typeinfer

import (
	"slices"
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/scanner"
)

// flatDeclarationAnnotations returns the annotations in a declaration's modifiers, in source order, for
// ClassInfo.Annotations and MemberInfo.Annotations. Each entry is `[target:]name`: the use-site target when written
// (`get:`), then the type name, which an explicit import or alias of the file resolves to its FQN and which is
// otherwise kept as written. A simple name the file's star imports could provide also adds a `?pkg.Name` entry per
// star import, which a reader accepts only when it can rule out a closer declaration.
func flatDeclarationAnnotations(file *scanner.File, idx uint32, it *ImportTable) []string {
	mods := flatFindNamedChildOfType(file, idx, "modifiers")
	if mods == 0 {
		return nil
	}
	var out []string
	for ann := file.FlatFirstChild(mods); ann != 0; ann = file.FlatNextSib(ann) {
		if file.FlatType(ann) != "annotation" {
			continue
		}
		target := ""
		if t := flatFindNamedChildOfType(file, ann, "use_site_target"); t != 0 {
			target = strings.TrimSuffix(strings.TrimSpace(file.FlatNodeText(t)), ":") + ":"
		}
		for _, name := range flatAnnotationTypeNames(file, ann) {
			out = append(out, target+resolveAnnotationName(name, it))
			if !strings.Contains(name, ".") && it != nil {
				if _, ok := it.Explicit[name]; ok {
					continue
				}
				if _, ok := it.Aliases[name]; ok {
					continue
				}
				for _, pkg := range it.Wildcard {
					out = append(out, target+"?"+pkg+"."+name)
				}
			}
		}
	}
	return out
}

// flatAnnotationTypeNames returns the type names an annotation node writes: one, or several for `@get:[A B]`.
func flatAnnotationTypeNames(file *scanner.File, ann uint32) []string {
	var names []string
	add := func(typ uint32) {
		text := strings.TrimSpace(file.FlatNodeText(typ))
		if cut := strings.IndexByte(text, '<'); cut >= 0 {
			text = text[:cut]
		}
		if text != "" {
			names = append(names, text)
		}
	}
	for child := file.FlatFirstChild(ann); child != 0; child = file.FlatNextSib(child) {
		switch file.FlatType(child) {
		case "user_type":
			add(child)
		case "constructor_invocation":
			if typ := flatFindNamedChildOfType(file, child, "user_type"); typ != 0 {
				add(typ)
			}
		}
	}
	return names
}

// resolveAnnotationName qualifies a simple annotation name through the file's explicit imports and aliases; a
// qualified name and an unimported one are returned as written.
func resolveAnnotationName(name string, it *ImportTable) string {
	if it == nil || strings.Contains(name, ".") {
		return name
	}
	if fqn, ok := it.Explicit[name]; ok {
		return fqn
	}
	if fqn, ok := it.Aliases[name]; ok {
		return fqn
	}
	return name
}

// flatBodyMemberAnnotations returns the annotations on the functions and properties a class body declares, merged.
func flatBodyMemberAnnotations(file *scanner.File, body uint32, it *ImportTable) []string {
	var out []string
	visit := func(member uint32) {
		switch file.FlatType(member) {
		case "function_declaration":
			out = append(out, flatDeclarationAnnotations(file, member, it)...)
		case "property_declaration":
			out = append(out, flatPropertyAnnotations(file, member, it)...)
		}
	}
	for child := file.FlatFirstChild(body); child != 0; child = file.FlatNextSib(child) {
		switch file.FlatType(child) {
		case "class_member_declarations", "statements":
			for member := file.FlatFirstChild(child); member != 0; member = file.FlatNextSib(member) {
				visit(member)
			}
		default:
			visit(child)
		}
	}
	return mergeAnnotations(nil, out)
}

// flatConstructorPropertyAnnotations returns the annotations on the val/var parameters of a primary constructor.
func flatConstructorPropertyAnnotations(file *scanner.File, classDecl uint32, it *ImportTable) []string {
	pc, ok := file.FlatFindChild(classDecl, "primary_constructor")
	if !ok {
		return nil
	}
	var out []string
	for param := file.FlatFirstChild(pc); param != 0; param = file.FlatNextSib(param) {
		if file.FlatType(param) != "class_parameter" {
			continue
		}
		if _, binding := file.FlatFindChild(param, "binding_pattern_kind"); binding {
			out = append(out, flatDeclarationAnnotations(file, param, it)...)
		}
	}
	return mergeAnnotations(nil, out)
}

// mergeAnnotations returns the sorted union of a and b without duplicates, nil when both are empty.
func mergeAnnotations(a, b []string) []string {
	if len(a)+len(b) == 0 {
		return nil
	}
	all := append(append([]string(nil), a...), b...)
	sort.Strings(all)
	return slices.Compact(all)
}

// flatPropertyAnnotations is flatDeclarationAnnotations for a property, plus the annotations on its explicit getter
// and setter as `get:` and `set:` entries: those are the methods Kotlin generates for it.
func flatPropertyAnnotations(file *scanner.File, prop uint32, it *ImportTable) []string {
	out := flatDeclarationAnnotations(file, prop, it)
	visit := func(acc uint32) {
		prefix := "get:"
		if file.FlatType(acc) == "setter" {
			prefix = "set:"
		}
		for _, a := range flatDeclarationAnnotations(file, acc, it) {
			if !strings.HasPrefix(a, "get:") && !strings.HasPrefix(a, "set:") {
				a = prefix + a
			}
			out = append(out, a)
		}
	}
	// The grammar puts an accessor inside the property or, after a line break, as its next sibling.
	for child := file.FlatFirstChild(prop); child != 0; child = file.FlatNextSib(child) {
		if t := file.FlatType(child); t == "getter" || t == "setter" {
			visit(child)
		}
	}
	for sib := file.FlatNextSib(prop); sib != 0; sib = file.FlatNextSib(sib) {
		if t := file.FlatType(sib); t == "getter" || t == "setter" {
			visit(sib)
			continue
		}
		if file.FlatIsNamed(sib) {
			break
		}
	}
	return out
}
