package typeinfer

import (
	"sort"
	"strings"

	"github.com/kaeawc/krit/internal/javafacts"
	"github.com/kaeawc/krit/internal/scanner"
)

// StringConstant is a read-only field whose initializer is a plain string literal (#1618).
type StringConstant struct {
	// Value is the literal's text between its quotes. Only literals without escapes or templates are recorded, so
	// the text is the value.
	Value string `json:"v"`
	// Suppress lists the string arguments of the @Suppress, @SuppressLint and @SuppressWarnings annotations on the
	// field, its enclosing classes and, for Kotlin, the file, sorted. A rule that reads the value checks its own ID.
	Suppress []string `json:"s,omitempty"`
}

// suppressionAnnotationNames are the annotations whose string arguments name silenced issues.
var suppressionAnnotationNames = map[string]bool{
	"Suppress": true, "SuppressLint": true, "SuppressWarnings": true,
	"kotlin.Suppress": true, "android.annotation.SuppressLint": true, "java.lang.SuppressWarnings": true,
	"androidx.annotation.SuppressLint": true,
}

// plainStringLiteralValue returns the value of a one-line string literal without escapes or templates.
func plainStringLiteralValue(text string) (string, bool) {
	if len(text) < 2 || text[0] != '"' || text[len(text)-1] != '"' || strings.HasPrefix(text, `"""`) {
		return "", false
	}
	body := text[1 : len(text)-1]
	if strings.ContainsAny(body, "\\$\"\n") {
		return "", false
	}
	return body, true
}

// kotlinStringConstants returns the `val` properties with plain string literal initializers declared directly in a
// class or object body, and those of a class's companion object, which are reachable through the class name.
func kotlinStringConstants(file *scanner.File, body uint32) map[string]StringConstant {
	if body == 0 {
		return nil
	}
	var out map[string]StringConstant
	var visit func(member uint32)
	visitBody := func(body uint32) {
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
	}
	visit = func(member uint32) {
		switch file.FlatType(member) {
		case "companion_object":
			if companionBody := flatFindNamedChildOfType(file, member, "class_body"); companionBody != 0 {
				visitBody(companionBody)
			}
		case "property_declaration":
			name, c, ok := kotlinStringConstant(file, member)
			if !ok {
				return
			}
			if out == nil {
				out = map[string]StringConstant{}
			}
			if _, dup := out[name]; !dup {
				out[name] = c
			}
		}
	}
	visitBody(body)
	return out
}

// kotlinStringConstant reads one property declaration: a `val` without a receiver, getter or delegate whose
// initializer is a plain string literal.
func kotlinStringConstant(file *scanner.File, decl uint32) (string, StringConstant, bool) {
	kind := flatFindNamedChildOfType(file, decl, "binding_pattern_kind")
	if kind == 0 || strings.TrimSpace(file.FlatNodeText(kind)) != "val" {
		return "", StringConstant{}, false
	}
	var name string
	var init uint32
	afterEquals := false
	for child := file.FlatFirstChild(decl); child != 0; child = file.FlatNextSib(child) {
		switch file.FlatType(child) {
		case "variable_declaration":
			if id := flatFindNamedChildOfType(file, child, "simple_identifier"); id != 0 {
				name = file.FlatNodeText(id)
			}
		case "multi_variable_declaration", "property_delegate", "getter", "setter", "type_parameters":
			return "", StringConstant{}, false
		case "=":
			afterEquals = true
		default:
			if afterEquals && init == 0 && file.FlatIsNamed(child) {
				init = child
			}
		}
	}
	if name == "" || init == 0 || file.FlatType(init) != "string_literal" {
		return "", StringConstant{}, false
	}
	value, ok := plainStringLiteralValue(file.FlatNodeText(init))
	if !ok {
		return "", StringConstant{}, false
	}
	return name, StringConstant{Value: value, Suppress: kotlinSuppressions(file, decl)}, true
}

// kotlinSuppressions returns the suppression arguments in effect at decl: on decl, its enclosing declarations and
// the file.
func kotlinSuppressions(file *scanner.File, decl uint32) []string {
	var out []string
	collect := func(owner uint32) {
		mods := flatFindNamedChildOfType(file, owner, "modifiers")
		if mods == 0 {
			return
		}
		for ann := file.FlatFirstChild(mods); ann != 0; ann = file.FlatNextSib(ann) {
			if file.FlatType(ann) == "annotation" {
				out = append(out, suppressionArguments(file, ann, flatAnnotationTypeNames(file, ann))...)
			}
		}
	}
	for cur := decl; cur != 0; {
		collect(cur)
		parent, ok := file.FlatParent(cur)
		if !ok {
			break
		}
		cur = parent
	}
	for child := file.FlatFirstChild(0); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) == "file_annotation" {
			var names []string
			file.FlatWalkNodes(child, "user_type", func(t uint32) {
				if len(names) == 0 {
					names = append(names, strings.TrimSpace(file.FlatNodeText(t)))
				}
			})
			out = append(out, suppressionArguments(file, child, names)...)
		}
	}
	return sortedUnique(out)
}

// suppressionArguments returns the string literal contents inside ann when one of names is a suppression annotation.
func suppressionArguments(file *scanner.File, ann uint32, names []string) []string {
	suppression := false
	for _, n := range names {
		if suppressionAnnotationNames[n] {
			suppression = true
		}
	}
	if !suppression {
		return nil
	}
	var out []string
	file.FlatWalkNodes(ann, "string_literal", func(lit uint32) {
		text := strings.TrimSpace(file.FlatNodeText(lit))
		text = strings.TrimPrefix(strings.TrimSuffix(text, `"`), `"`)
		out = append(out, text)
	})
	return out
}

// javaStringConstants converts the final fields with plain string literal initializers javafacts records for class.
func javaStringConstants(facts *javafacts.JavaFileFacts, class javafacts.JavaClassFact) map[string]StringConstant {
	full, ok := facts.Classes[class.Name]
	if !ok || full.FQN != class.FQN {
		return nil
	}
	var out map[string]StringConstant
	for name, field := range full.Fields {
		if !field.Final || !field.HasStringValue {
			continue
		}
		if out == nil {
			out = map[string]StringConstant{}
		}
		out[name] = StringConstant{Value: field.StringValue, Suppress: sortedUnique(append([]string(nil), field.Suppress...))}
	}
	return out
}

func sortedUnique(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	sort.Strings(in)
	out := in[:1]
	for _, s := range in[1:] {
		if s != out[len(out)-1] {
			out = append(out, s)
		}
	}
	return out
}
