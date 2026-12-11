package typeinfer

import (
	"slices"
	"strings"

	"github.com/kaeawc/krit/internal/scanner"
)

func (r *defaultResolver) indexDeclarationsFlat(idx uint32, file *scanner.File, scope *ScopeTable, it *ImportTable, pkg string) {
	if file == nil || file.FlatTree == nil || int(idx) >= file.FlatTree.Len() || scope == nil || it == nil {
		return
	}

	switch file.FlatType(idx) {
	case "property_declaration":
		r.indexPropertyFlat(idx, file, scope, it)
	case "function_declaration":
		r.indexFunctionFlat(idx, file, it, pkg)
	case "class_declaration":
		r.indexClassFlat(idx, file, it, pkg)
	case "object_declaration":
		r.indexObjectFlat(idx, file, it, pkg)
	case "type_alias":
		r.indexTypeAliasFlat(idx, file, it, pkg)
	}

	switch file.FlatType(idx) {
	case "source_file", "class_body", "class_member_declarations", "statements",
		"function_declaration", "function_body", "lambda_literal", "control_structure_body",
		"catch_block", "finally_block", "primary_constructor",
		"secondary_constructor", "anonymous_initializer", "object_declaration",
		"class_declaration":
		if idx == 0 {
			for i := 0; i < file.FlatNamedChildCount(0); i++ {
				child := file.FlatNamedChild(0, i)
				if child == 0 {
					continue
				}
				switch file.FlatType(child) {
				case "property_declaration", "function_declaration", "class_declaration",
					"object_declaration", "type_alias", "class_body", "class_member_declarations",
					"statements", "function_body", "lambda_literal", "control_structure_body",
					"catch_block", "finally_block", "primary_constructor", "secondary_constructor",
					"anonymous_initializer":
					r.indexDeclarationsFlat(child, file, scope, it, pkg)
				}
			}
			return
		}
		flatForEachRelevantDeclarationChild(file, idx, func(child uint32) {
			r.indexDeclarationsFlat(child, file, scope, it, pkg)
		})
	case "companion_object":
		// Only the classes and objects declared in a companion object or after
		// an enum's entries: their functions and properties are members,
		// which the class's own indexing records (#1944).
		if body := flatFindNamedChildOfType(file, idx, "class_body"); body != 0 {
			flatForEachNestedTypeDeclaration(file, body, func(child uint32) {
				r.indexDeclarationsFlat(child, file, scope, it, pkg)
			})
		}
	case "enum_class_body":
		flatForEachNestedTypeDeclaration(file, idx, func(child uint32) {
			r.indexDeclarationsFlat(child, file, scope, it, pkg)
		})
		// An enum's companion object, whose classes the companion branch above
		// indexes (#2038 review).
		file.FlatForEachNamedChild(idx, func(child uint32) {
			if file.FlatType(child) == "companion_object" {
				r.indexDeclarationsFlat(child, file, scope, it, pkg)
			}
		})
	}
}

// flatForEachNestedTypeDeclaration calls fn for each class or object
// declared directly in body.
func flatForEachNestedTypeDeclaration(file *scanner.File, body uint32, fn func(child uint32)) {
	file.FlatForEachNamedChild(body, func(child uint32) {
		switch file.FlatType(child) {
		case "class_declaration", "object_declaration":
			fn(child)
		}
	})
}

func (r *defaultResolver) indexTypeAliasFlat(aliasIdx uint32, file *scanner.File, it *ImportTable, pkg string) {
	if file == nil || aliasIdx == 0 || r == nil {
		return
	}
	name := flatTypeAliasName(file, aliasIdx)
	targetIdx := flatTypeAliasTargetType(file, aliasIdx)
	if name == "" || targetIdx == 0 {
		return
	}
	targetType := r.resolveTypeNodeFlat(targetIdx, file, it)
	if targetType == nil || targetType.Kind == TypeUnknown {
		return
	}
	targetCopy := *targetType
	if r.typeAliases == nil {
		r.typeAliases = make(map[string]*ResolvedType)
	}
	if pkg == "" {
		r.typeAliases[name] = &targetCopy
	} else {
		fqnCopy := targetCopy
		r.typeAliases[pkg+"."+name] = &fqnCopy
	}
}

func (r *defaultResolver) indexPropertyFlat(propIdx uint32, file *scanner.File, scope *ScopeTable, it *ImportTable) {
	if file == nil || propIdx == 0 || scope == nil || it == nil {
		return
	}

	if multiVar := flatFindNamedChildOfType(file, propIdx, "multi_variable_declaration"); multiVar != 0 {
		r.indexDestructuringDeclarationFlat(propIdx, multiVar, file, scope, it)
		return
	}

	if varDecl, ok := file.FlatFindChild(propIdx, "variable_declaration"); ok {
		if varName := flatMemberName(file, varDecl); varName != "" {
			scope.Declare(varName, r.resolvePropertyTypeFlat(propIdx, file, it))
			return
		}
	}

	if varDecl := flatFindNamedChildOfType(file, propIdx, "variable_declaration"); varDecl != 0 {
		if varName, typeIdx := flatVariableDeclNameAndType(file, varDecl); varName != "" {
			if typeIdx != 0 {
				scope.Declare(varName, r.resolveTypeNodeFlat(typeIdx, file, it))
				return
			}
			scope.Declare(varName, r.resolvePropertyTypeFlat(propIdx, file, it))
		}
	}
}

func (r *defaultResolver) inferDelegateTypeFlat(delegateIdx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	var callIdx uint32
	file.FlatWalkAllNodes(delegateIdx, func(idx uint32) {
		if callIdx == 0 && file.FlatType(idx) == "call_expression" {
			callIdx = idx
		}
	})
	if callIdx == 0 {
		return UnknownType()
	}
	return r.inferDelegateCallFlat(callIdx, file, it)
}

func (r *defaultResolver) inferDelegateCallFlat(callIdx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	funcName := flatLastIdentifierText(file, file.FlatChild(callIdx, 0))

	if funcName == "lazy" || funcName == "remember" {
		var lambdaIdx uint32
		file.FlatWalkAllNodes(callIdx, func(idx uint32) {
			if lambdaIdx == 0 && file.FlatType(idx) == "lambda_literal" {
				lambdaIdx = idx
			}
		})
		if lambdaIdx != 0 {
			return r.inferLambdaLastExpressionFlat(lambdaIdx, file, it)
		}
	}

	if funcName == "mutableStateOf" || funcName == "stateOf" {
		var valueArgs uint32
		file.FlatWalkAllNodes(callIdx, func(idx uint32) {
			if valueArgs == 0 && file.FlatType(idx) == "value_arguments" {
				valueArgs = idx
			}
		})
		if valueArgs != 0 {
			for i := 0; i < file.FlatNamedChildCount(valueArgs); i++ {
				arg := file.FlatNamedChild(valueArgs, i)
				if file.FlatType(arg) != "value_argument" {
					continue
				}
				for j := 0; j < file.FlatChildCount(arg); j++ {
					inner := file.FlatChild(arg, j)
					switch file.FlatType(inner) {
					case "(", ")", ",":
						continue
					default:
						return r.inferExpressionTypeFlat(inner, file, it)
					}
				}
			}
		}
	}

	return UnknownType()
}

func (r *defaultResolver) inferLambdaLastExpressionFlat(lambdaIdx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	stmts := flatFindNamedChildOfType(file, lambdaIdx, "statements")
	if stmts == 0 {
		return UnknownType()
	}

	var lastExpr uint32
	var priorDecls []uint32
	for i := 0; i < file.FlatChildCount(stmts); i++ {
		child := file.FlatChild(stmts, i)
		switch file.FlatType(child) {
		case "property_declaration":
			priorDecls = append(priorDecls, child)
		case "call_expression", "simple_identifier", "string_literal",
			"line_string_literal", "multi_line_string_literal",
			"integer_literal", "long_literal", "real_literal",
			"boolean_literal", "character_literal", "null_literal",
			"navigation_expression", "if_expression", "when_expression",
			"parenthesized_expression", "as_expression",
			"additive_expression", "multiplicative_expression",
			"comparison_expression", "equality_expression",
			"prefix_expression", "range_expression":
			lastExpr = child
		}
	}
	if lastExpr == 0 {
		return UnknownType()
	}

	restore := r.installLambdaPreludeScope(file, func(scope *ScopeTable) {
		for _, decl := range priorDecls {
			if file.FlatStartByte(decl) >= file.FlatStartByte(lastExpr) {
				break
			}
			if name := flatMemberName(file, decl); name != "" {
				scope.Declare(name, r.resolvePropertyTypeFlat(decl, file, it))
			}
		}
	})
	if restore != nil {
		defer restore()
	}

	return r.inferExpressionTypeFlat(lastExpr, file, it)
}

func (r *defaultResolver) installLambdaPreludeScope(file *scanner.File, populate func(scope *ScopeTable)) func() {
	if file == nil || populate == nil {
		return nil
	}
	prevScope := r.scopes[file.Path]
	tempScope := &ScopeTable{
		Parent:         prevScope,
		Entries:        make(map[string]*ResolvedType),
		SmartCasts:     make(map[string]bool),
		SmartCastTypes: make(map[string]*ResolvedType),
	}
	populate(tempScope)
	if len(tempScope.Entries) == 0 {
		return nil
	}
	r.scopes[file.Path] = tempScope
	return func() {
		if prevScope != nil {
			r.scopes[file.Path] = prevScope
		} else {
			delete(r.scopes, file.Path)
		}
	}
}

// indexCompanionMembersFlat registers the typed members of each companion object in bodyIdx as className.member.
func (r *defaultResolver) indexCompanionMembersFlat(bodyIdx uint32, file *scanner.File, it *ImportTable, className string) {
	for i := 0; i < file.FlatNamedChildCount(bodyIdx); i++ {
		child := file.FlatNamedChild(bodyIdx, i)
		if child == 0 || file.FlatType(child) != "companion_object" {
			continue
		}
		companionBody := flatFindNamedChildOfType(file, child, "class_body")
		if companionBody == 0 {
			continue
		}
		companionLocal, scopeStart, scopeEnd := flatDeclarationVisibility(file, child)
		for _, m := range r.extractMembersFlat(companionBody, file, it) {
			decl := FunctionDecl{Type: m.Type, FileLocal: companionLocal, ScopeStart: scopeStart, ScopeEnd: scopeEnd}
			if !companionLocal && m.Visibility == "private" {
				// A private companion member is reachable from the class that holds the companion.
				decl.FileLocal = true
				if owner, ok := file.FlatParent(bodyIdx); ok && owner != 0 {
					decl.ScopeStart, decl.ScopeEnd = file.FlatStartByte(owner), file.FlatEndByte(owner)
				}
			}
			r.addFunctionDecl(file.Path, className+"."+m.Name, decl)
			if m.Type != nil && m.Type.Kind != TypeUnknown {
				r.functions[className+"."+m.Name] = m.Type
			}
		}
	}
}

func (r *defaultResolver) indexClassFlat(flatIdx uint32, file *scanner.File, it *ImportTable, pkg string) {
	if file == nil || flatIdx == 0 {
		return
	}

	name := flatDeclarationName(file, flatIdx)
	supertypes := flatDeclarationSupertypes(file, flatIdx)
	mods := flatReadModifierFlags(file, flatIdx)
	isInterface := flatClassIsInterface(file, flatIdx)
	kind := r.classKind(mods.enum, mods.sealed, isInterface)

	if name == "" {
		return
	}

	name = scanner.InternString(name)
	fqn := name
	if pkg != "" {
		fqn = pkg + "." + name
	}
	fqn = scanner.InternString(fqn)

	info := &ClassInfo{
		Name:             name,
		FQN:              fqn,
		Kind:             kind,
		IsFunInterface:   isInterface && flatIsFunInterfaceDecl(file, flatIdx),
		Supertypes:       supertypes,
		DirectSupertypes: flatDeclarationDirectSupertypes(file, flatIdx),
		IsSealed:         mods.sealed,
		IsData:           mods.data,
		IsInner:          mods.inner,
		IsAbstract:       mods.abstract,
		IsOpen:           mods.open,
		IsNested:         false,
		File:             file.Path,
		Line:             declarationLine(file, flatIdx),
		Annotations:      flatDeclarationAnnotations(file, flatIdx, it),
	}
	parentIdx, hasParent := file.FlatParent(flatIdx)
	info.IsNested = hasParent && parentIdx != 0
	if info.IsNested {
		info.Outer = flatEnclosingClassFQN(file, flatIdx, pkg)
	}

	info.Members = r.primaryConstructorMembersFlat(flatIdx, file, it)
	info.MemberAnnotations = flatConstructorPropertyAnnotations(file, flatIdx, it)
	if bodyIdx := flatFindNamedChildOfType(file, flatIdx, "class_body"); bodyIdx != 0 {
		info.Members = append(info.Members, r.extractMembersFlat(bodyIdx, file, it)...)
		info.MemberAnnotations = mergeAnnotations(info.MemberAnnotations, flatBodyMemberAnnotations(file, bodyIdx, it))
		info.StringConstants = kotlinStringConstants(file, bodyIdx)
		r.indexCompanionMembersFlat(bodyIdx, file, it, name)
	}

	r.classes[name] = info
	r.classFQN[fqn] = info
	if hasParent && parentIdx != 0 {
		info.NameScopeStart, info.NameScopeEnd = flatClassNameScope(file, flatIdx, parentIdx)
	} else if mods.visibility == "private" {
		info.NameScopeEnd = file.FlatEndByte(0)
	}
	r.recordClassScope(fqn, info)

	if mods.enum {
		entries := flatExtractEnumEntries(file, flatIdx)
		if len(entries) > 0 {
			r.enumEntries[name] = entries
			r.enumEntries[fqn] = entries
		}
	}

	if mods.sealed {
		// Sealed intermediates are not variants of their parent, but a `when` over the parent must still cover them.
		for _, st := range supertypes {
			r.sealedVariants[SealedIntermediateKey(st)] = append(r.sealedVariants[SealedIntermediateKey(st)], name)
			parts := strings.Split(st, ".")
			if len(parts) > 1 {
				key := SealedIntermediateKey(parts[len(parts)-1])
				r.sealedVariants[key] = append(r.sealedVariants[key], name)
			}
		}
	}
	if !mods.sealed {
		for _, st := range supertypes {
			r.sealedVariants[st] = append(r.sealedVariants[st], name)
			parts := strings.Split(st, ".")
			if len(parts) > 1 {
				r.sealedVariants[parts[len(parts)-1]] = append(r.sealedVariants[parts[len(parts)-1]], name)
			}
		}
	}
}

// flatEnclosingClassFQN returns the FQN krit-fir gives the class or object
// whose body declares flatIdx, pkg.Outer. A companion object is named by its
// own name, or Companion when it has none (pkg.Outer.Companion), and a class
// declared after an enum's entries belongs to the enum (pkg.E, #1944). A
// declaration in a function body or an object literal is local and gets "".
func flatEnclosingClassFQN(file *scanner.File, flatIdx uint32, pkg string) string {
	var names []string
	for cur := flatIdx; ; {
		body, ok := file.FlatParent(cur)
		if !ok || body == 0 {
			break
		}
		owner, ok := file.FlatParent(body)
		if !ok || owner == 0 {
			return ""
		}
		switch file.FlatType(body) {
		case "class_body", "enum_class_body":
		default:
			return ""
		}
		var name string
		switch file.FlatType(owner) {
		case "class_declaration", "object_declaration":
			name = flatDeclarationName(file, owner)
		case "companion_object":
			if name = flatDeclarationName(file, owner); name == "" {
				name = "Companion"
			}
		default:
			return ""
		}
		if name == "" {
			return ""
		}
		names = append(names, name)
		cur = owner
	}
	if len(names) == 0 {
		return ""
	}
	if pkg != "" {
		names = append(names, pkg)
	}
	slices.Reverse(names)
	return scanner.InternString(strings.Join(names, "."))
}

func flatClassNameScope(file *scanner.File, flatIdx, parentIdx uint32) (uint32, uint32) {
	start, end := file.FlatStartByte(parentIdx), file.FlatEndByte(parentIdx)
	if file.FlatType(parentIdx) == "statements" {
		return file.FlatStartByte(flatIdx), end
	}
	if owner, ok := file.FlatParent(parentIdx); ok && owner != 0 {
		switch file.FlatType(owner) {
		case "class_declaration", "object_declaration":
			return file.FlatStartByte(owner), file.FlatEndByte(owner)
		}
	}
	return start, end
}

func (r *defaultResolver) indexObjectFlat(flatIdx uint32, file *scanner.File, it *ImportTable, pkg string) {
	if file == nil || flatIdx == 0 {
		return
	}

	name := flatDeclarationName(file, flatIdx)
	if name == "" {
		return
	}

	name = scanner.InternString(name)
	fqn := name
	if pkg != "" {
		fqn = pkg + "." + name
	}
	fqn = scanner.InternString(fqn)

	supertypes := flatDeclarationSupertypes(file, flatIdx)
	mods := flatReadModifierFlags(file, flatIdx)

	info := &ClassInfo{
		Name:             name,
		FQN:              fqn,
		Kind:             "object",
		Supertypes:       supertypes,
		DirectSupertypes: flatDeclarationDirectSupertypes(file, flatIdx),
		IsSealed:         mods.sealed,
		IsData:           mods.data,
		IsInner:          mods.inner,
		IsAbstract:       mods.abstract,
		IsOpen:           mods.open,
		IsNested:         false,
		File:             file.Path,
		Line:             declarationLine(file, flatIdx),
	}
	parentIdx, hasParent := file.FlatParent(flatIdx)
	info.IsNested = hasParent && parentIdx != 0
	if info.IsNested {
		info.Outer = flatEnclosingClassFQN(file, flatIdx, pkg)
	}

	if bodyIdx := flatFindNamedChildOfType(file, flatIdx, "class_body"); bodyIdx != 0 {
		info.Members = r.extractMembersFlat(bodyIdx, file, it)
		info.StringConstants = kotlinStringConstants(file, bodyIdx)
	}

	r.classes[name] = info
	r.classFQN[fqn] = info
	if hasParent && parentIdx != 0 {
		info.NameScopeStart, info.NameScopeEnd = flatClassNameScope(file, flatIdx, parentIdx)
	} else if mods.visibility == "private" {
		info.NameScopeEnd = file.FlatEndByte(0)
	}
	r.recordClassScope(fqn, info)

	// An object can be a permitted subtype of a sealed parent, so it is one of that parent's variants.
	for _, st := range supertypes {
		r.sealedVariants[st] = append(r.sealedVariants[st], name)
		parts := strings.Split(st, ".")
		if len(parts) > 1 {
			r.sealedVariants[parts[len(parts)-1]] = append(r.sealedVariants[parts[len(parts)-1]], name)
		}
	}
}

func (r *defaultResolver) classKind(isEnum, isSealed, isInterface bool) string {
	if isEnum {
		return "enum"
	}
	if isSealed && isInterface {
		return "sealed interface"
	}
	if isSealed {
		return "sealed class"
	}
	if isInterface {
		return "interface"
	}
	return "class"
}

func flatDeclarationName(file *scanner.File, idx uint32) string {
	if file == nil || idx == 0 {
		return ""
	}
	for i := 0; i < file.FlatNamedChildCount(idx); i++ {
		child := file.FlatNamedChild(idx, i)
		switch file.FlatType(child) {
		case "type_identifier", "simple_identifier":
			return file.FlatNodeText(child)
		}
	}
	return ""
}

func flatDeclarationSupertypes(file *scanner.File, idx uint32) []string {
	var supertypes []string
	if file == nil || idx == 0 {
		return supertypes
	}
	for i := 0; i < file.FlatNamedChildCount(idx); i++ {
		child := file.FlatNamedChild(idx, i)
		switch file.FlatType(child) {
		case "delegation_specifier", "delegation_specifiers":
			supertypes = append(supertypes, flatExtractSupertypes(file, child)...)
		}
	}
	// A user_type and the type_identifier inside it spell the same name.
	return dedupeKeepOrder(supertypes)
}

// dedupeKeepOrder drops repeated strings, keeping each one's first position.
func dedupeKeepOrder(list []string) []string {
	if len(list) < 2 {
		return list
	}
	seen := make(map[string]bool, len(list))
	out := list[:0]
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func flatExtractSupertypes(file *scanner.File, idx uint32) []string {
	if file == nil || idx == 0 {
		return nil
	}
	var supertypes []string
	file.FlatWalkAllNodes(idx, func(node uint32) {
		switch file.FlatType(node) {
		case "user_type", "type_identifier":
			text := file.FlatNodeText(node)
			if cut := strings.Index(text, "<"); cut >= 0 {
				text = text[:cut]
			}
			text = strings.TrimSpace(text)
			if text != "" {
				supertypes = append(supertypes, scanner.InternString(text))
			}
		}
	})
	return supertypes
}

func flatDeclarationDirectSupertypes(file *scanner.File, idx uint32) []string {
	var supertypes []string
	for i := 0; i < file.FlatNamedChildCount(idx); i++ {
		child := file.FlatNamedChild(idx, i)
		switch file.FlatType(child) {
		case "delegation_specifier", "delegation_specifiers":
			supertypes = append(supertypes, flatExtractDirectSupertypes(file, child)...)
		}
	}
	return supertypes
}

func flatExtractDirectSupertypes(file *scanner.File, idx uint32) []string {
	if file.FlatType(idx) == "delegation_specifiers" {
		var supertypes []string
		for spec := file.FlatFirstChild(idx); spec != 0; spec = file.FlatNextSib(spec) {
			if file.FlatType(spec) == "delegation_specifier" {
				supertypes = append(supertypes, flatExtractDirectSupertypes(file, spec)...)
			}
		}
		return supertypes
	}
	userType := flatFindNamedChildOfType(file, idx, "user_type")
	if userType == 0 {
		if call := flatFindNamedChildOfType(file, idx, "constructor_invocation"); call != 0 {
			userType = flatFindNamedChildOfType(file, call, "user_type")
		}
	}
	if userType == 0 {
		return nil
	}
	name := file.FlatNodeText(userType)
	if cut := strings.Index(name, "<"); cut >= 0 {
		name = name[:cut]
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	return []string{scanner.InternString(name)}
}

func flatExtractEnumEntries(file *scanner.File, idx uint32) []string {
	if file == nil || idx == 0 {
		return nil
	}
	var entries []string
	file.FlatWalkAllNodes(idx, func(node uint32) {
		if file.FlatType(node) != "enum_entry" {
			return
		}
		for i := 0; i < file.FlatNamedChildCount(node); i++ {
			child := file.FlatNamedChild(node, i)
			if file.FlatType(child) == "simple_identifier" {
				entries = append(entries, file.FlatNodeText(child))
			}
		}
	})
	return entries
}

// flatClassIsInterface reports whether the given class_declaration node is an
// interface declaration. Tree-sitter Kotlin emits the keyword as an
// anonymous child token of type "interface" (or, in some grammar variants,
// a "class" token whose text is literally "interface"). Iterating direct
// children avoids matching the keyword inside the body, string literals,
// comments, or nested declarations the way a raw text scan would.
func flatClassIsInterface(file *scanner.File, idx uint32) bool {
	if file == nil || idx == 0 {
		return false
	}
	for child := file.FlatFirstChild(idx); child != 0; child = file.FlatNextSib(child) {
		switch file.FlatType(child) {
		case "interface":
			return true
		case "class":
			if file.FlatNodeTextEquals(child, "interface") {
				return true
			}
		case "class_body":
			return false
		}
	}
	return false
}

func declarationLine(file *scanner.File, flatIdx uint32) int {
	if file == nil {
		return 0
	}
	return file.FlatRow(flatIdx) + 1
}

func flatMemberName(file *scanner.File, idx uint32) string {
	if file == nil || idx == 0 {
		return ""
	}
	switch file.FlatType(idx) {
	case "property_declaration":
		if varDecl, ok := file.FlatFindChild(idx, "variable_declaration"); ok {
			return flatMemberName(file, varDecl)
		}
	case "variable_declaration", "function_declaration", "class_declaration", "object_declaration":
		return flatDeclarationName(file, idx)
	}
	return ""
}

func flatFunctionSignature(file *scanner.File, idx uint32) (receiverType, funcName string, foundDot bool) {
	if file == nil || idx == 0 {
		return "", "", false
	}
	for i := 0; i < file.FlatChildCount(idx); i++ {
		child := file.FlatChild(idx, i)
		switch file.FlatType(child) {
		case "user_type":
			if funcName == "" {
				receiverType = file.FlatNodeText(child)
			}
		case ".":
			if receiverType != "" && funcName == "" {
				foundDot = true
			}
		case "simple_identifier":
			if funcName == "" {
				funcName = file.FlatNodeText(child)
			}
		}
	}
	return receiverType, funcName, foundDot
}

func (r *defaultResolver) extractMembersFlat(bodyIdx uint32, file *scanner.File, it *ImportTable) []MemberInfo {
	var members []MemberInfo
	inInterface := flatBodyOwnerIsInterface(file, bodyIdx)
	appendMember := func(memberIdx uint32) {
		if memberIdx == 0 {
			return
		}
		switch file.FlatType(memberIdx) {
		case "function_declaration":
			name := flatMemberName(file, memberIdx)
			if name == "" {
				name = flatFindIdentifier(file, memberIdx)
			}
			if name == "" {
				return
			}
			mods := flatReadModifierFlags(file, memberIdx)
			retType := r.extractFunctionReturnTypeFlat(memberIdx, file, it)
			params := r.extractFunctionParamsFlat(memberIdx, file, it)
			typeParams := flatExtractFunctionTypeParameters(file, memberIdx)
			members = append(members, MemberInfo{
				Name:           name,
				Kind:           "function",
				Type:           retType,
				Visibility:     mods.visibility,
				IsOverride:     mods.override,
				IsAbstract:     mods.abstract || (inInterface && !file.FlatHasChildOfType(memberIdx, "function_body")),
				Params:         params,
				TypeParameters: typeParams,
			})
		case "property_declaration":
			name := flatMemberName(file, memberIdx)
			if name == "" {
				name = flatFindIdentifier(file, memberIdx)
			}
			if name == "" {
				if varDecl := flatFindNamedChildOfType(file, memberIdx, "variable_declaration"); varDecl != 0 {
					name, _ = flatVariableDeclNameAndType(file, varDecl)
				}
			}
			if name == "" {
				return
			}
			mods := flatReadModifierFlags(file, memberIdx)
			typ := r.resolvePropertyTypeFlat(memberIdx, file, it)
			members = append(members, MemberInfo{
				Name:       name,
				Kind:       "property",
				Type:       typ,
				Visibility: mods.visibility,
				IsOverride: mods.override,
				IsAbstract: mods.abstract || (inInterface && flatInterfacePropertyIsAbstract(file, memberIdx)),
			})
		}
	}

	for i := 0; i < file.FlatNamedChildCount(bodyIdx); i++ {
		child := file.FlatNamedChild(bodyIdx, i)
		if child == 0 {
			continue
		}
		switch file.FlatType(child) {
		case "class_member_declarations", "statements":
			for j := 0; j < file.FlatNamedChildCount(child); j++ {
				appendMember(file.FlatNamedChild(child, j))
			}
		default:
			appendMember(child)
		}
	}

	return members
}

func (r *defaultResolver) extractFunctionReturnTypeFlat(funcIdx uint32, file *scanner.File, it *ImportTable) *ResolvedType {
	foundParams := false
	for i := 0; i < file.FlatNamedChildCount(funcIdx); i++ {
		child := file.FlatNamedChild(funcIdx, i)
		switch file.FlatType(child) {
		case "function_value_parameters":
			foundParams = true
			continue
		}
		if foundParams {
			switch file.FlatType(child) {
			case "user_type", "nullable_type", "type_identifier":
				return r.resolveTypeNodeFlat(child, file, it)
			case "function_body", "{":
				return nil
			}
		}
	}
	return nil
}

// extractFunctionParamsFlat extracts the parameter list from a
// function_declaration. Returns nil for parameter-less functions or
// declarations whose parameter list cannot be located. Each parameter's
// type is resolved best-effort: same-workspace and stdlib types yield
// concrete ResolvedType values; library-only types return TypeUnknown
// values until classpath-aware resolution lands.
func (r *defaultResolver) extractFunctionParamsFlat(funcIdx uint32, file *scanner.File, it *ImportTable) []ParamInfo {
	if file == nil || funcIdx == 0 {
		return nil
	}
	params := flatFindNamedChildOfType(file, funcIdx, "function_value_parameters")
	if params == 0 {
		return nil
	}
	var out []ParamInfo
	for child := file.FlatFirstChild(params); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) != "parameter" {
			continue
		}
		info := r.parameterInfoFlat(child, file, it)
		if info.Name == "" {
			continue
		}
		out = append(out, info)
	}
	return out
}

func (r *defaultResolver) parameterInfoFlat(parameterIdx uint32, file *scanner.File, it *ImportTable) ParamInfo {
	name, typeNode := flatParameterNameAndType(file, parameterIdx)
	if name == "" {
		return ParamInfo{}
	}
	var typ *ResolvedType
	if typeNode != 0 {
		typ = r.resolveTypeNodeFlat(typeNode, file, it)
	}
	if typ == nil {
		typ = UnknownType()
	}
	annotations, vararg := flatParameterModifiers(file, parameterIdx)
	return ParamInfo{Name: name, Type: typ, HasDefault: flatParameterHasDefault(file, parameterIdx),
		Vararg: vararg, Annotations: annotations}
}

// flatParameterModifiers returns the annotation simple names and the vararg
// flag from the parameter_modifiers before a parameter.
func flatParameterModifiers(file *scanner.File, parameterIdx uint32) (annotations []string, vararg bool) {
	mods, ok := file.FlatPrevSibling(parameterIdx)
	if !ok || file.FlatType(mods) != "parameter_modifiers" {
		return nil, false
	}
	for m := file.FlatFirstChild(mods); m != 0; m = file.FlatNextSib(m) {
		switch file.FlatType(m) {
		case "annotation":
			if name := flatAnnotationSimpleName(file, m); name != "" {
				annotations = append(annotations, name)
			}
		case "parameter_modifier":
			if strings.TrimSpace(file.FlatNodeText(m)) == "vararg" {
				vararg = true
			}
		}
	}
	return annotations, vararg
}

// flatAnnotationSimpleName returns the last identifier of an annotation's
// type: "CompileTimeConstant" for `@com.google.errorprone.annotations.CompileTimeConstant`.
func flatAnnotationSimpleName(file *scanner.File, ann uint32) string {
	typ := flatFindNamedChildOfType(file, ann, "user_type")
	if typ == 0 {
		if call := flatFindNamedChildOfType(file, ann, "constructor_invocation"); call != 0 {
			typ = flatFindNamedChildOfType(file, call, "user_type")
		}
	}
	if typ == 0 {
		return ""
	}
	text := strings.TrimSpace(file.FlatNodeText(typ))
	if cut := strings.IndexByte(text, '<'); cut >= 0 {
		text = text[:cut]
	}
	return text[strings.LastIndexByte(text, '.')+1:]
}

// flatFunctionHasAnnotatedParam reports whether any value parameter of the
// function at funcIdx carries an annotation, without resolving parameter types.
func flatFunctionHasAnnotatedParam(file *scanner.File, funcIdx uint32) bool {
	params := flatFindNamedChildOfType(file, funcIdx, "function_value_parameters")
	if params == 0 {
		return false
	}
	for c := file.FlatFirstChild(params); c != 0; c = file.FlatNextSib(c) {
		if file.FlatType(c) == "parameter_modifiers" && flatFindNamedChildOfType(file, c, "annotation") != 0 {
			return true
		}
	}
	return false
}

func flatParameterNameAndType(file *scanner.File, parameterIdx uint32) (name string, typeNode uint32) {
	seenColon := false
	for sub := file.FlatFirstChild(parameterIdx); sub != 0; sub = file.FlatNextSib(sub) {
		switch file.FlatType(sub) {
		case "simple_identifier":
			if name == "" && !seenColon {
				name = strings.TrimSpace(file.FlatNodeText(sub))
			}
		case ":":
			seenColon = true
		case "user_type", "nullable_type", "type_identifier", "function_type":
			if seenColon && typeNode == 0 {
				typeNode = sub
			}
		}
	}
	return name, typeNode
}

// flatParameterHasDefault reports whether the parameter at parameterIdx
// is followed by `=` (its default-value expression) before the next
// parameter delimiter. Tree-sitter Kotlin emits the `=` as a sibling of
// the parameter node, not a child.
// flatFunctionArity returns how many arguments a call can pass the function:
// at least its parameters without a default value or vararg, and at most all
// of them, or -1 with a vararg.
func flatFunctionArity(file *scanner.File, funcIdx uint32) (minArgs, maxArgs int) {
	params := flatFindNamedChildOfType(file, funcIdx, "function_value_parameters")
	if params == 0 {
		return 0, 0
	}
	for child := file.FlatFirstChild(params); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) != "parameter" {
			continue
		}
		if _, vararg := flatParameterModifiers(file, child); vararg {
			maxArgs = -1
			continue
		}
		if maxArgs >= 0 {
			maxArgs++
		}
		if !flatParameterHasDefault(file, child) {
			minArgs++
		}
	}
	return minArgs, maxArgs
}

func flatParameterHasDefault(file *scanner.File, parameterIdx uint32) bool {
	for next := file.FlatNextSib(parameterIdx); next != 0; next = file.FlatNextSib(next) {
		t := file.FlatType(next)
		if t == "," || t == ")" {
			return false
		}
		if t == "=" {
			return true
		}
	}
	return false
}

// flatExtractFunctionTypeParameters returns the simple names of generic
// type parameters declared on a function. Returns nil when the function
// has no type parameters.
func flatExtractFunctionTypeParameters(file *scanner.File, funcIdx uint32) []string {
	if file == nil || funcIdx == 0 {
		return nil
	}
	tp := flatFindNamedChildOfType(file, funcIdx, "type_parameters")
	if tp == 0 {
		return nil
	}
	var out []string
	for child := file.FlatFirstChild(tp); child != 0; child = file.FlatNextSib(child) {
		if file.FlatType(child) != "type_parameter" {
			continue
		}
		for sub := file.FlatFirstChild(child); sub != 0; sub = file.FlatNextSib(sub) {
			if file.FlatType(sub) == "type_identifier" || file.FlatType(sub) == "simple_identifier" {
				if name := strings.TrimSpace(file.FlatNodeText(sub)); name != "" {
					out = append(out, name)
					break
				}
			}
		}
	}
	return out
}

// flatBodyOwnerIsInterface reports whether the class body belongs to an interface declaration.
func flatBodyOwnerIsInterface(file *scanner.File, bodyIdx uint32) bool {
	owner, ok := file.FlatParent(bodyIdx)
	if !ok || file.FlatType(owner) != "class_declaration" {
		return false
	}
	for c := file.FlatFirstChild(owner); c != 0; c = file.FlatNextSib(c) {
		if file.FlatType(c) == "interface" {
			return true
		}
	}
	return false
}

// flatInterfacePropertyIsAbstract reports an interface property with no initializer and no getter body.
func flatInterfacePropertyIsAbstract(file *scanner.File, prop uint32) bool {
	for c := file.FlatFirstChild(prop); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "=", "getter", "property_delegate":
			return false
		}
	}
	if next, ok := file.FlatNextSibling(prop); ok && file.FlatType(next) == "getter" {
		return false
	}
	return true
}

// flatIsFunInterfaceDecl reports whether the class declaration is a Kotlin
// `fun interface`. tree-sitter keeps the `fun` keyword out of the tree, so it
// is read from the source between the modifiers and the `interface` token.
func flatIsFunInterfaceDecl(file *scanner.File, decl uint32) bool {
	iface, ok := file.FlatFindChild(decl, "interface")
	if !ok {
		return false
	}
	start := file.FlatStartByte(decl)
	if mods, ok := file.FlatFindChild(decl, "modifiers"); ok {
		start = file.FlatEndByte(mods)
	}
	end := file.FlatStartByte(iface)
	return start <= end && int(end) <= len(file.Content) && strings.TrimSpace(string(file.Content[start:end])) == "fun"
}
