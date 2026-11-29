package rules

import (
	"strings"

	"github.com/kaeawc/krit/internal/filefacts"
	"github.com/kaeawc/krit/internal/rules/api"
	"github.com/kaeawc/krit/internal/scanner"
)

// Port of Android Lint 32.4.1's TraceSectionDetector (UnclosedTrace). Lint builds a control flow graph of the method
// (ControlFlowGraph, with exception edges for calls that can throw) and searches every path from a
// Trace.beginSection() call for one that leaves the method, or suspends, before the matching endSection(). krit builds
// the same graph from the syntax tree, with Lint's ordering: a node's normal successors come before its exception
// edges, the then branch before the else branch, a loop body before the code after it; and runs Lint's depth-first
// search, which visits each node once, so the first problem it meets decides the message.
//
// Which calls can throw follows Lint's non-strict builder: in Kotlin, any call but the trace calls, a few known-safe
// names, the scope functions and same-file functions whose bodies are simple; in Java, only calls of same-file methods
// that declare `throws` (library methods' throws clauses are not visible from source).

// UnclosedTraceRule mirrors Lint's UnclosedTrace.
type UnclosedTraceRule struct {
	AndroidRule
}

// Confidence reports a medium base confidence: the control flow is built from source, and which library calls throw
// or suspend is approximated.
func (r *UnclosedTraceRule) Confidence() float64 { return api.ConfidenceMedium }

func (r *UnclosedTraceRule) fileMentions() []string { return []string{"Trace"} }

const (
	traceAndroidFQN  = "android.os.Trace"
	traceAndroidxFQN = "androidx.tracing.Trace"
)

// traceFamily tells which begin/end pair a call belongs to.
type traceFamily int

const (
	traceNone traceFamily = iota
	tracePublic
	traceSystem
	traceAndroidx
)

// traceCallKind classifies a call as a trace begin or end of a family.
func traceCallKind(file *scanner.File, call lintCall) (fam traceFamily, begin, end bool) {
	owner := ""
	switch {
	case call.ReceiverNode != 0:
		recv := strings.TrimSpace(call.ReceiverText)
		switch {
		case lintTypeRefMatches(file, recv, traceAndroidFQN):
			owner = traceAndroidFQN
		case lintTypeRefMatches(file, recv, traceAndroidxFQN):
			owner = traceAndroidxFQN
		}
	default:
		if full, ok := lintImportsOf(file).bySimple[call.Name]; ok {
			switch full {
			case traceAndroidFQN + "." + call.Name:
				owner = traceAndroidFQN
			case traceAndroidxFQN + "." + call.Name:
				owner = traceAndroidxFQN
			}
		}
	}
	switch {
	case owner == traceAndroidFQN && (call.Name == "beginSection" || call.Name == "endSection"):
		return tracePublic, call.Name == "beginSection", call.Name == "endSection"
	case owner == traceAndroidFQN && (call.Name == "traceBegin" || call.Name == "traceEnd"):
		return traceSystem, call.Name == "traceBegin", call.Name == "traceEnd"
	case owner == traceAndroidxFQN && (call.Name == "beginSection" || call.Name == "endSection"):
		return traceAndroidx, call.Name == "beginSection", call.Name == "endSection"
	}
	return traceNone, false, false
}

func (r *UnclosedTraceRule) check(ctx *api.Context) {
	file := ctx.File
	switch lintCalleeName(file, ctx.Idx) {
	case "beginSection", "traceBegin":
	default:
		return
	}
	call, ok := lintCallAt(file, ctx.Idx)
	if !ok {
		return
	}
	fam, begin, _ := traceCallKind(file, call)
	if !begin {
		return
	}
	fn, ok := traceEnclosingFunction(file, ctx.Idx)
	if !ok {
		return
	}
	g := buildTraceGraph(file, fn)
	start := g.nodes[ctx.Idx]
	if start == nil {
		return
	}
	var reason string
	switch g.dfs(start, fam, 0, false) {
	case traceFoundReturn:
		reason = "return early"
	case traceFoundException:
		reason = "throw an exception"
	case traceFoundSuspend:
		reason = "suspend"
	default:
		return
	}
	endName := "endSection"
	if call.Name == "traceBegin" {
		endName = "traceEnd"
	}
	at := traceCallNameNode(file, ctx.Idx)
	ctx.Emit(lintFindingAtNode(ctx, at, "", "The `"+call.Name+"()` call is not always closed with a matching `"+endName+
		"()` because the code in between may "+reason))
}

// traceEnclosingFunction returns the function, method, constructor or accessor holding idx, through lambdas.
func traceEnclosingFunction(file *scanner.File, idx uint32) (uint32, bool) {
	for p, ok := file.FlatParent(idx); ok; p, ok = file.FlatParent(p) {
		switch file.FlatType(p) {
		case "function_declaration", "method_declaration", "constructor_declaration", "secondary_constructor",
			"getter", "setter", "anonymous_initializer", "anonymous_function":
			return p, true
		case "class_body", "source_file", "program":
			return 0, false
		}
	}
	return 0, false
}

// traceCallNameNode is where Lint's getCallLocation(includeReceiver = false, includeArguments = false) points: the
// method name.
func traceCallNameNode(file *scanner.File, call uint32) uint32 {
	if file.FlatType(call) == "method_invocation" {
		var name uint32
		for c := file.FlatFirstChild(call); c != 0 && file.FlatType(c) != "argument_list"; c = file.FlatNextSib(c) {
			if file.FlatType(c) == "identifier" {
				name = c
			}
		}
		if name != 0 {
			return name
		}
		return call
	}
	callee := file.FlatFirstChild(call)
	if file.FlatType(callee) == "navigation_expression" {
		if suffix, ok := file.FlatFindChild(callee, "navigation_suffix"); ok {
			if id, ok := file.FlatFindChild(suffix, "simple_identifier"); ok {
				return id
			}
		}
	}
	return callee
}

// ---------------------------------------------------------------------------
// Graph
// ---------------------------------------------------------------------------

type traceEdge struct {
	to  *traceNode
	exc bool
}

type traceNode struct {
	ast        uint32
	exit       bool
	succ       []traceEdge // normal successors
	exceptions []traceEdge
	visited    bool
}

func (n *traceNode) addSucc(to *traceNode) {
	for _, e := range n.succ {
		if e.to == to {
			return
		}
	}
	n.succ = append(n.succ, traceEdge{to: to})
}

func (n *traceNode) addException(to *traceNode) {
	for _, e := range n.exceptions {
		if e.to == to {
			return
		}
	}
	n.exceptions = append(n.exceptions, traceEdge{to: to, exc: true})
}

const (
	traceFoundNothing = iota
	traceFoundReturn
	traceFoundException
	traceFoundSuspend
)

// traceThrow is a node that can throw, with the exception types it throws; finallyKey marks a jump routed through a
// finally block, which Lint records as a throw of the pseudo type "finally".
type traceThrow struct {
	from  *traceNode
	types []string
}

const traceFinallyKey = "finally"

type traceGraph struct {
	file    *scanner.File
	fn      uint32
	exit    *traceNode
	nodes   map[uint32]*traceNode
	pending []*traceNode
	// throws holds the throwing nodes by their nearest enclosing try (or fn for none), as Lint's pendingThrows.
	throws map[uint32][]traceThrow
	// jumps holds the break and return sources by their jump target, as Lint's pendingJumps.
	jumps map[uint32][]*traceNode
	// safe memoizes whether a same-file function cannot throw.
	safe map[uint32]bool
	// funcs and throwingProps are the file's indexes, fetched once per graph so that a lookup per call or name read
	// does not walk the file.
	funcs         map[string][]uint32
	throwingProps map[string]bool
}

func (g *traceGraph) node(ast uint32) *traceNode {
	if n := g.nodes[ast]; n != nil {
		return n
	}
	n := &traceNode{ast: ast}
	g.nodes[ast] = n
	return n
}

// flush links every pending node to n.
func (g *traceGraph) flush(n *traceNode) {
	for _, p := range g.pending {
		p.addSucc(n)
	}
	g.pending = g.pending[:0]
}

// link flushes into the node for ast and makes it the only pending one.
func (g *traceGraph) link(ast uint32) *traceNode {
	n := g.node(ast)
	g.flush(n)
	g.pending = append(g.pending, n)
	return n
}

func (g *traceGraph) setPending(nodes ...*traceNode) {
	g.pending = append(g.pending[:0:0], nodes...)
}

func buildTraceGraph(file *scanner.File, fn uint32) *traceGraph {
	g := &traceGraph{file: file, fn: fn, exit: &traceNode{exit: true}, nodes: map[uint32]*traceNode{},
		throws: map[uint32][]traceThrow{}, jumps: map[uint32][]*traceNode{}, safe: map[uint32]bool{},
		funcs: lintFunctionsByName(file)}
	if file.Language == scanner.LangKotlin {
		g.throwingProps = traceThrowingProperties(file)
	}
	g.link(fn)
	if body := recyclerFunctionBody(file, fn); body != 0 {
		g.visit(body)
	} else if body, ok := file.FlatFindChild(fn, "constructor_body"); ok {
		g.visit(body)
	} else if file.FlatType(fn) == "anonymous_initializer" || file.FlatType(fn) == "getter" || file.FlatType(fn) == "setter" {
		for c := file.FlatFirstChild(fn); c != 0; c = file.FlatNextSib(c) {
			if file.FlatIsNamed(c) {
				g.visit(c)
			}
		}
	}
	// Jumps to targets outside the method, and throws no handler takes, leave the method.
	for _, sources := range g.jumps {
		for _, s := range sources {
			s.addSucc(g.exit)
		}
	}
	for _, list := range g.throws {
		for _, t := range list {
			t.from.addException(g.exit)
		}
	}
	for _, p := range g.pending {
		p.addSucc(g.exit)
	}
	return g
}

// dfs ports TraceSectionDetector.dfs.
func (g *traceGraph) dfs(n *traceNode, fam traceFamily, open int, viaException bool) int {
	if n.visited {
		return traceFoundNothing
	}
	n.visited = true
	if open > 0 && n.exit {
		if viaException {
			return traceFoundException
		}
		return traceFoundReturn
	}
	if !n.exit && n.ast != 0 && g.isCall(n.ast) {
		call, _ := lintCallAt(g.file, n.ast)
		f, begin, end := traceCallKind(g.file, call)
		switch {
		case end && f == fam:
			open--
			if open <= 0 {
				return traceFoundNothing
			}
		case begin:
			if f == fam {
				open++
			}
		case f == traceNone && g.isSuspendCall(call):
			return traceFoundSuspend
		}
	}
	for _, e := range append(append([]traceEdge(nil), n.succ...), n.exceptions...) {
		if r := g.dfs(e.to, fam, open, viaException || e.exc); r != traceFoundNothing {
			return r
		}
	}
	return traceFoundNothing
}

func (g *traceGraph) isCall(ast uint32) bool {
	switch g.file.FlatType(ast) {
	case "call_expression", "method_invocation", "object_creation_expression":
		return true
	}
	return false
}

// ---------------------------------------------------------------------------
// Building
// ---------------------------------------------------------------------------

// visit adds the flow of one statement or expression, as Lint's UAST visitor does for the matching element.
func (g *traceGraph) visit(n uint32) {
	file := g.file
	if n == 0 {
		return
	}
	switch t := file.FlatType(n); t {
	case "line_comment", "multiline_comment", "block_comment", "{", "}", "(", ")", ";", ",":
		return
	case "function_declaration", "class_declaration", "object_declaration", "lambda_literal", "lambda_expression",
		"anonymous_function", "object_literal", "class_body", "interface_declaration":
		// Declarations and lambdas do not run where they are written; calls flow into lambdas explicitly.
		return
	case "if_expression", "if_statement", "ternary_expression":
		g.visitIf(n)
	case "when_expression", "switch_expression", "switch_statement":
		g.visitWhen(n)
	case "for_statement", "enhanced_for_statement", "while_statement":
		g.visitLoop(n)
	case "do_while_statement", "do_statement":
		g.visitDoWhile(n)
	case "try_expression", "try_statement", "try_with_resources_statement":
		g.visitTry(n)
	case "jump_expression", "return_statement", "throw_statement", "break_statement", "continue_statement":
		g.visitJump(n)
	case "labeled_statement":
		// A labeled block's `break label;` lands after it.
		g.visitChildren(n)
		g.takeJumps(n)
	case "call_expression", "method_invocation", "object_creation_expression":
		g.visitCall(n)
	case "navigation_expression":
		g.visitNavigation(n)
	case "elvis_expression":
		g.visitElvis(n)
	case "conjunction_expression", "disjunction_expression":
		g.visitShortCircuit(n)
	case "binary_expression":
		parts := sdkNamedParts(file, n)
		if len(parts) == 2 {
			op := strings.TrimSpace(string(file.Content[file.FlatEndByte(parts[0]):file.FlatStartByte(parts[1])]))
			if op == "&&" || op == "||" {
				g.visitShortCircuit(n)
				return
			}
		}
		g.visitChildren(n)
	case "simple_identifier":
		if g.propertyReadThrows(n) {
			g.addThrow(g.link(n), []string{"java.lang.Exception"})
		}
	case "additive_expression", "multiplicative_expression", "prefix_expression", "indexing_expression", "range_test",
		"infix_expression", "check_expression":
		g.visitChildren(n)
		if g.operatorThrows(n) {
			g.addThrow(g.link(n), []string{"java.lang.Exception"})
		}
	default:
		g.visitChildren(n)
	}
}

func (g *traceGraph) visitChildren(n uint32) {
	for c := g.file.FlatFirstChild(n); c != 0; c = g.file.FlatNextSib(c) {
		if g.file.FlatIsNamed(c) {
			g.visit(c)
		}
	}
}

// visitIf ports visitIfExpression: the condition, then each branch from it, Trace.isEnabled() conditions taking only
// the then branch.
func (g *traceGraph) visitIf(n uint32) {
	file := g.file
	g.link(n)
	cond, then, els := sdkIfParts(file, n)
	if file.FlatType(n) == "ternary_expression" {
		if parts := sdkNamedParts(file, n); len(parts) == 3 {
			cond, then, els = parts[0], parts[1], parts[2]
		}
	}
	g.visit(cond)
	thenOnly := g.isTraceEnabledCheck(cond)
	before := append([]*traceNode(nil), g.pending...)
	g.visit(then)
	afterThen := append([]*traceNode(nil), g.pending...)
	if thenOnly {
		return
	}
	g.setPending(before...)
	if els != 0 {
		g.visit(els)
	}
	g.pending = append(g.pending, afterThen...)
}

// isTraceEnabledCheck reports a condition whose selector is Trace.isEnabled() or Trace.isTagEnabled(), which Lint
// assumes true.
func (g *traceGraph) isTraceEnabledCheck(cond uint32) bool {
	cond = trimSkipParens(g.file, cond)
	call, ok := lintCallAt(g.file, cond)
	if !ok || (call.Name != "isEnabled" && call.Name != "isTagEnabled") {
		return false
	}
	recv := strings.TrimSpace(call.ReceiverText)
	if call.Name == "isTagEnabled" {
		return lintTypeRefMatches(g.file, recv, traceAndroidFQN)
	}
	return lintTypeRefMatches(g.file, recv, traceAndroidFQN) || lintTypeRefMatches(g.file, recv, traceAndroidxFQN)
}

// visitWhen adds a when or switch: the subject, then each entry from the one before (its conditions, then its body),
// and, without an else, a way past every entry.
func (g *traceGraph) visitWhen(n uint32) {
	file := g.file
	g.link(n)
	var exits []*traceNode
	hasElse := false
	for c := file.FlatFirstChild(n); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "when_subject", "parenthesized_expression":
			g.visit(c)
		case "when_entry", "switch_block_statement_group", "switch_rule":
			before := append([]*traceNode(nil), g.pending...)
			for e := file.FlatFirstChild(c); e != 0; e = file.FlatNextSib(e) {
				switch file.FlatType(e) {
				case "else", "default":
					hasElse = true
				case "switch_label":
					if strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(e)), "default") {
						hasElse = true
					}
				case "when_condition":
					g.visit(e)
				default:
					if file.FlatIsNamed(e) {
						g.visit(e)
					}
				}
			}
			exits = append(exits, g.pending...)
			g.setPending(before...)
		case "switch_block":
			g.visitWhen(c)
			return
		}
	}
	if !hasElse {
		exits = append(exits, g.pending...)
	}
	g.setPending(exits...)
	g.takeJumps(n)
}

// visitLoop ports visitForEachExpression / visitWhileExpression: the loop node, its body back to it, then the code
// after from the loop node. Like Lint, a for-each loop's iterable and a while loop's condition are not evaluated.
func (g *traceGraph) visitLoop(n uint32) {
	file := g.file
	loop := g.link(n)
	if file.FlatType(n) == "for_statement" && file.Language == scanner.LangJava {
		// for (init; cond; update): the init and condition, the body, the update back to the condition. The `;`
		// tokens separate the header's parts; a declaration init holds its own `;`.
		var updates []uint32
		body := g.javaForBody(n)
		part := 0
		for c := file.FlatFirstChild(n); c != 0 && c != body; c = file.FlatNextSib(c) {
			switch {
			case file.FlatType(c) == ";":
				part++
			case !file.FlatIsNamed(c):
			case file.FlatType(c) == "local_variable_declaration":
				g.visit(c)
				part = 1
			case part < 2:
				g.visit(c)
			default:
				updates = append(updates, c)
			}
		}
		condExit := append([]*traceNode(nil), g.pending...)
		g.visit(body)
		for _, u := range updates {
			g.visit(u)
		}
		for _, p := range g.pending {
			p.addSucc(loop)
		}
		g.setPending(condExit...)
		g.takeJumps(n)
		return
	}
	g.visit(traceLoopBody(file, n))
	for _, p := range g.pending {
		p.addSucc(loop)
	}
	g.setPending(loop)
	g.takeJumps(n)
}

func (g *traceGraph) javaForBody(n uint32) uint32 {
	parts := sdkNamedParts(g.file, n)
	if len(parts) == 0 {
		return 0
	}
	return parts[len(parts)-1]
}

// traceLoopBody returns a loop's body.
func traceLoopBody(file *scanner.File, n uint32) uint32 {
	if b, ok := file.FlatFindChild(n, "control_structure_body"); ok {
		return b
	}
	parts := sdkNamedParts(file, n)
	if len(parts) == 0 {
		return 0
	}
	return parts[len(parts)-1]
}

// visitDoWhile ports visitDoWhileExpression: the body, then the condition, back to the loop node.
func (g *traceGraph) visitDoWhile(n uint32) {
	file := g.file
	loop := g.link(n)
	var cond uint32
	for c := file.FlatFirstChild(n); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "control_structure_body", "block":
			g.visit(c)
		default:
			if file.FlatIsNamed(c) {
				cond = c
			}
		}
	}
	g.visit(cond)
	exits := append([]*traceNode(nil), g.pending...)
	for _, p := range g.pending {
		p.addSucc(loop)
	}
	g.setPending(exits...)
	g.takeJumps(n)
}

// takeJumps makes the break sources recorded for target pending, as Lint's processPendingJumps.
func (g *traceGraph) takeJumps(target uint32) {
	if sources, ok := g.jumps[target]; ok {
		g.pending = append(g.pending, sources...)
		delete(g.jumps, target)
	}
}

// visitJump ports the jump handling: a return, break or continue goes through each try/finally between it and its
// target (as a "finally" throw), a Kotlin break or continue leaves the method (UAST does not resolve its target), and a
// throw goes to the nearest handler.
func (g *traceGraph) visitJump(n uint32) {
	file := g.file
	text := strings.TrimSpace(file.FlatNodeText(n))
	kind := "return"
	switch {
	case strings.HasPrefix(text, "throw"):
		kind = "throw"
	case strings.HasPrefix(text, "break"):
		kind = "break"
	case strings.HasPrefix(text, "continue"):
		kind = "continue"
	}
	g.visitChildren(n)
	node := g.node(n)
	g.flush(node)
	if kind == "throw" {
		g.addThrow(node, []string{traceThrownType(file, n)})
		return
	}
	target := g.jumpTarget(n, kind, text)
	if target == 0 {
		node.addSucc(g.exit)
		return
	}
	// A try/finally between the jump and its target routes it through the finally block.
	for p, ok := file.FlatParent(n); ok && p != target; p, ok = file.FlatParent(p) {
		if traceIsTry(file, p) && traceFinally(file, p) != 0 && !traceInside(file, n, traceFinally(file, p)) {
			g.throws[p] = append(g.throws[p], traceThrow{from: node, types: []string{traceFinallyKey}})
			return
		}
	}
	switch kind {
	case "continue":
		node.addSucc(g.node(target))
	default:
		g.jumps[target] = append(g.jumps[target], node)
	}
}

// jumpTarget returns what a jump leaves: the function (or labeled lambda) of a return, the loop of a Java break or
// continue; 0 for a Kotlin break or continue, whose target UAST leaves unresolved.
func (g *traceGraph) jumpTarget(n uint32, kind, text string) uint32 {
	file := g.file
	if kind == "return" {
		if strings.HasPrefix(text, "return@") {
			label := strings.Fields(strings.TrimPrefix(text, "return@"))[0]
			for p, ok := file.FlatParent(n); ok && p != g.fn; p, ok = file.FlatParent(p) {
				if file.FlatType(p) == "lambda_literal" && traceLambdaLabel(file, p) == label {
					return p
				}
			}
		}
		return g.fn
	}
	if file.Language != scanner.LangJava {
		return 0
	}
	if id := file.FlatNamedChild(n, 0); id != 0 && file.FlatType(id) == "identifier" {
		// `break outer;` / `continue outer;` leave the statement labeled outer: its loop, or the labeled statement.
		label := file.FlatNodeText(id)
		for p, ok := file.FlatParent(n); ok && p != g.fn; p, ok = file.FlatParent(p) {
			if file.FlatType(p) != "labeled_statement" {
				continue
			}
			if l := file.FlatNamedChild(p, 0); l == 0 || file.FlatNodeText(l) != label {
				continue
			}
			if stmt := file.FlatNamedChild(p, 1); stmt != 0 {
				switch file.FlatType(stmt) {
				case "for_statement", "enhanced_for_statement", "while_statement", "do_statement":
					return stmt
				}
			}
			return p
		}
		return 0
	}
	for p, ok := file.FlatParent(n); ok && p != g.fn; p, ok = file.FlatParent(p) {
		switch file.FlatType(p) {
		case "for_statement", "enhanced_for_statement", "while_statement", "do_statement":
			return p
		case "switch_expression", "switch_statement":
			if kind == "break" {
				return p
			}
		}
	}
	return 0
}

// traceLambdaLabel returns the label of a lambda: an explicit `label@`, or the name of the function it is passed to.
func traceLambdaLabel(file *scanner.File, lambda uint32) string {
	annotated, ok := file.FlatParent(lambda)
	if !ok {
		return ""
	}
	if l, ok := file.FlatFindChild(annotated, "label"); ok {
		return strings.TrimSuffix(strings.TrimSpace(file.FlatNodeText(l)), "@")
	}
	for p, ok := file.FlatParent(annotated); ok; p, ok = file.FlatParent(p) {
		if file.FlatType(p) == "call_expression" {
			return lintCalleeName(file, p)
		}
		if t := file.FlatType(p); t != "call_suffix" && t != "value_argument" && t != "value_arguments" {
			return ""
		}
	}
	return ""
}

// traceThrownType is the type a throw throws, qualified for the common exceptions: Lint routes it to the catch clause
// of that type or a supertype.
func traceThrownType(file *scanner.File, n uint32) string {
	value := file.FlatNamedChild(n, 0)
	if value == 0 {
		return "java.lang.Exception"
	}
	call, ok := lintCallAt(file, trimSkipParens(file, value))
	if !ok || call.Name == "" {
		return "java.lang.Exception"
	}
	if q := traceExceptionFQN(file, call.TypeText); q != "" {
		return q
	}
	return "java.lang.Exception"
}

// traceExceptionSupertypes maps the common java.lang exceptions to their supertype.
var traceExceptionSupertypes = map[string]string{
	"java.lang.Exception": "java.lang.Throwable", "java.lang.Error": "java.lang.Throwable",
	"java.lang.RuntimeException": "java.lang.Exception", "java.lang.IllegalStateException": "java.lang.RuntimeException",
	"java.lang.IllegalArgumentException": "java.lang.RuntimeException", "java.lang.UnsupportedOperationException": "java.lang.RuntimeException",
	"java.lang.NullPointerException": "java.lang.RuntimeException", "java.lang.IndexOutOfBoundsException": "java.lang.RuntimeException",
	"java.lang.ArithmeticException": "java.lang.RuntimeException", "java.lang.ClassCastException": "java.lang.RuntimeException",
	"java.lang.NumberFormatException": "java.lang.IllegalArgumentException", "java.io.IOException": "java.lang.Exception",
	"java.lang.InterruptedException": "java.lang.Exception", "java.lang.Throwable": "",
}

// traceExceptionFQN resolves a written exception type: an import, a qualified name, or a java.lang (Kotlin: kotlin)
// default.
func traceExceptionFQN(file *scanner.File, text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	if full, ok := lintImportsOf(file).bySimple[text]; ok {
		return full
	}
	if strings.Contains(text, ".") {
		return text
	}
	if _, known := traceExceptionSupertypes["java.lang."+text]; known && lintSameFileClass(file, text) == 0 {
		return "java.lang." + text
	}
	return ""
}

// traceIsSubtype reports whether type is sup or one of its known subtypes.
func traceIsSubtype(typ, sup string) bool {
	for i := 0; typ != "" && i < 8; i++ {
		if typ == sup {
			return true
		}
		typ = traceExceptionSupertypes[typ]
	}
	return false
}

// addThrow records a throwing node at its nearest enclosing try (or the function), as Lint's addThrowingCall.
func (g *traceGraph) addThrow(from *traceNode, types []string) {
	g.addThrowAt(from, types, from.ast)
}

func (g *traceGraph) addThrowAt(from *traceNode, types []string, context uint32) {
	file := g.file
	for p, ok := file.FlatParent(context); ok && p != g.fn; p, ok = file.FlatParent(p) {
		if traceIsTry(file, p) {
			g.throws[p] = append(g.throws[p], traceThrow{from: from, types: types})
			return
		}
	}
	g.throws[g.fn] = append(g.throws[g.fn], traceThrow{from: from, types: types})
}

func traceIsTry(file *scanner.File, n uint32) bool {
	switch file.FlatType(n) {
	case "try_expression", "try_statement", "try_with_resources_statement":
		return true
	}
	return false
}

func traceInside(file *scanner.File, n, scope uint32) bool {
	return scope != 0 && file.FlatStartByte(n) >= file.FlatStartByte(scope) && file.FlatEndByte(n) <= file.FlatEndByte(scope)
}

// traceTryParts returns a try's block, catch clauses and finally block.
func traceTryParts(file *scanner.File, n uint32) (block uint32, catches []uint32, finally uint32) {
	for c := file.FlatFirstChild(n); c != 0; c = file.FlatNextSib(c) {
		switch file.FlatType(c) {
		case "block", "statements":
			if block == 0 {
				block = c
			}
		case "catch_block", "catch_clause":
			catches = append(catches, c)
		case "finally_block", "finally_clause":
			finally = c
		}
	}
	return block, catches, finally
}

func traceFinally(file *scanner.File, n uint32) uint32 {
	_, _, f := traceTryParts(file, n)
	return f
}

// traceCatchTypes returns the qualified types a catch clause catches.
func traceCatchTypes(file *scanner.File, c uint32) []string {
	var out []string
	file.FlatWalkAllNodes(c, func(n uint32) {
		switch file.FlatType(n) {
		case "user_type", "catch_type":
			if p, ok := file.FlatParent(n); ok && (file.FlatType(p) == "catch_block" || file.FlatType(p) == "catch_formal_parameter") {
				for _, part := range strings.Split(file.FlatNodeText(n), "|") {
					if q := traceExceptionFQN(file, part); q != "" {
						out = append(out, q)
					}
				}
			}
		}
	})
	return out
}

// visitTry ports visitTryExpression and its routing of the throws recorded inside the try.
func (g *traceGraph) visitTry(n uint32) {
	file := g.file
	block, catches, finally := traceTryParts(file, n)
	g.link(n)
	if file.FlatType(n) == "try_with_resources_statement" {
		if res, ok := file.FlatFindChild(n, "resource_specification"); ok {
			g.visit(res)
		}
	}
	g.visit(block)
	normalExits := append([]*traceNode(nil), g.pending...)
	g.pending = g.pending[:0]
	for _, c := range catches {
		g.setPending(g.node(c))
		g.visit(traceClauseBody(file, c))
		normalExits = append(normalExits, g.pending...)
	}
	g.setPending(normalExits...)
	var finallyNode *traceNode
	if finally != 0 {
		finallyNode = g.link(finally)
		g.visit(traceClauseBody(file, finally))
	}
	finallyExits := append([]*traceNode(nil), g.pending...)
	pairs := g.throws[n]
	delete(g.throws, n)
	parent, _ := file.FlatParent(n)
	for _, t := range pairs {
		inBlock := traceInside(file, t.from.ast, block) || t.from.ast == block
		inFinally := finally != 0 && traceInside(file, t.from.ast, finally)
		switch {
		case inBlock && len(catches) > 0:
			var unhandled []string
			for _, typ := range t.types {
				if typ == traceFinallyKey {
					// Lint finds no handler for a jump through the finally block here, so the path ends.
					break
				}
				caught := false
				for _, c := range catches {
					for _, ct := range traceCatchTypes(file, c) {
						if ct == typ || traceIsSubtype(typ, ct) {
							caught = true
							t.from.addException(g.node(c))
							break
						} else if traceIsSubtype(ct, typ) {
							t.from.addException(g.node(c))
						}
					}
					if caught {
						break
					}
				}
				if !caught {
					unhandled = append(unhandled, typ)
				}
			}
			if len(unhandled) > 0 {
				if finallyNode != nil {
					t.from.addException(finallyNode)
					for _, e := range finallyExits {
						g.addThrowAt(e, unhandled, parent)
					}
				} else {
					g.addThrowAt(t.from, unhandled, parent)
				}
			}
		case inFinally:
			g.addThrowAt(t.from, t.types, parent)
		case finallyNode != nil:
			for _, e := range normalExits {
				if e == t.from {
					t.from.addSucc(finallyNode)
				}
			}
			t.from.addException(finallyNode)
			for _, e := range finallyExits {
				g.addThrowAt(e, t.types, parent)
			}
			// No default: Lint 32.4.1 routes a throw from a catch clause only through a finally block, so without one
			// the path ends there (`catch (e: Exception) { throw e }` is not reported; shapes Review.kt, JReview.java).
		}
	}
}

// traceClauseBody returns the block of a catch or finally clause.
func traceClauseBody(file *scanner.File, c uint32) uint32 {
	for x := file.FlatFirstChild(c); x != 0; x = file.FlatNextSib(x) {
		switch file.FlatType(x) {
		case "block", "statements":
			return x
		}
	}
	return 0
}

// visitNavigation adds a Kotlin member access: the receiver, then the member. Through `?.` the member can be skipped.
func (g *traceGraph) visitNavigation(n uint32) {
	file := g.file
	recv := file.FlatFirstChild(n)
	g.visit(recv)
	suffix, ok := file.FlatFindChild(n, "navigation_suffix")
	if ok && strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(suffix)), "?.") {
		bypass := append([]*traceNode(nil), g.pending...)
		g.visitChildren(suffix)
		g.pending = append(g.pending, bypass...)
		return
	}
	if ok {
		g.visitChildren(suffix)
	}
}

// visitElvis adds `a ?: b`: a, then b when a is null.
func (g *traceGraph) visitElvis(n uint32) {
	parts := sdkNamedParts(g.file, n)
	if len(parts) != 2 {
		g.visitChildren(n)
		return
	}
	g.visit(parts[0])
	skip := append([]*traceNode(nil), g.pending...)
	g.visit(parts[1])
	g.pending = append(g.pending, skip...)
}

// visitShortCircuit ports the && and || flow: the right side can be skipped.
func (g *traceGraph) visitShortCircuit(n uint32) {
	parts := sdkNamedParts(g.file, n)
	if len(parts) != 2 {
		g.visitChildren(n)
		return
	}
	g.link(n)
	g.visit(parts[0])
	skip := append([]*traceNode(nil), g.pending...)
	g.visit(parts[1])
	g.pending = append(g.pending, skip...)
}

// traceScopeFunctions run their lambda in place, once.
var traceScopeFunctions = map[string]bool{"let": true, "run": true, "with": true, "apply": true, "also": true}

// visitCall ports visitCallExpression: the receiver, the call node (with its exception edges when it can throw), then
// its lambdas (a scope function's in place) and arguments.
func (g *traceGraph) visitCall(n uint32) {
	file := g.file
	call, ok := lintCallAt(file, n)
	if !ok {
		g.visitChildren(n)
		return
	}
	if file.FlatType(n) == "call_expression" {
		callee := file.FlatFirstChild(n)
		switch file.FlatType(callee) {
		case "navigation_expression":
			recv := file.FlatFirstChild(callee)
			g.visit(recv)
			if suffix, ok := file.FlatFindChild(callee, "navigation_suffix"); ok && strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(suffix)), "?.") {
				bypass := append([]*traceNode(nil), g.pending...)
				g.visitCallNode(n, call)
				g.pending = append(g.pending, bypass...)
				return
			}
		case "call_expression":
			g.visit(callee)
		}
	} else if call.ReceiverNode != 0 {
		g.visit(call.ReceiverNode)
	}
	g.visitCallNode(n, call)
}

func (g *traceGraph) visitCallNode(n uint32, call lintCall) {
	file := g.file
	node := g.link(n)
	if g.callThrows(call) {
		g.addThrow(node, g.callThrownTypes(call))
	}
	var lambdas []uint32
	for _, a := range traceCallArgs(file, call) {
		if l := traceLambdaOf(file, a); l != 0 {
			lambdas = append(lambdas, l)
		}
	}
	scope := traceScopeFunctions[call.Name] && len(lambdas) == 1 && file.Language == scanner.LangKotlin
	if scope {
		for _, a := range call.Args {
			if traceLambdaOf(file, a) == 0 {
				g.visit(a)
			}
		}
		g.visitLambda(lambdas[0])
		return
	}
	if len(lambdas) > 0 {
		// Lint (not strict) flows from the call into each lambda and back.
		for _, l := range lambdas {
			g.setPending(node)
			g.visitLambda(l)
			for _, e := range g.pending {
				if e != node {
					e.addSucc(node)
				}
			}
		}
		g.setPending(node)
	}
	for _, a := range call.Args {
		if traceLambdaOf(file, a) == 0 {
			g.visit(a)
		}
	}
}

// traceCallArgs lists a call's arguments, a Kotlin call's trailing lambdas last.
func traceCallArgs(file *scanner.File, call lintCall) []uint32 {
	args := append([]uint32(nil), call.Args...)
	if file.FlatType(call.Idx) != "call_expression" {
		return args
	}
	if suffix, ok := file.FlatFindChild(call.Idx, "call_suffix"); ok {
		for c := file.FlatFirstChild(suffix); c != 0; c = file.FlatNextSib(c) {
			if file.FlatType(c) == "annotated_lambda" {
				args = append(args, c)
			}
		}
	}
	return args
}

// traceLambdaOf returns the lambda an argument is, or 0.
func traceLambdaOf(file *scanner.File, arg uint32) uint32 {
	switch file.FlatType(arg) {
	case "lambda_literal", "lambda_expression":
		return arg
	case "annotated_lambda":
		if l, ok := file.FlatFindChild(arg, "lambda_literal"); ok {
			return l
		}
	}
	return 0
}

// visitLambda ports handleLambdaExpression: the lambda node, its body, and the returns that leave the lambda.
func (g *traceGraph) visitLambda(l uint32) {
	file := g.file
	g.link(l)
	if body, ok := file.FlatFindChild(l, "statements"); ok {
		g.visit(body)
	} else {
		for c := file.FlatFirstChild(l); c != 0; c = file.FlatNextSib(c) {
			switch file.FlatType(c) {
			case "block", "statements":
				g.visit(c)
			default:
				if file.FlatIsNamed(c) && file.FlatType(c) != "lambda_parameters" && file.FlatType(c) != "inferred_parameters" &&
					file.FlatType(c) != "identifier" && file.FlatType(c) != "formal_parameters" {
					g.visit(c)
				}
			}
		}
	}
	g.takeJumps(l)
}

func (g *traceGraph) defaultException() string {
	if g.file.Language == scanner.LangJava {
		return "java.lang.RuntimeException"
	}
	return "java.lang.Exception"
}

// callThrows follows Lint's non-strict canThrow: trace calls and known-safe calls do not throw; in Kotlin every other
// call does, in Java only a call of a same-file method that declares `throws`.
func (g *traceGraph) callThrows(call lintCall) bool {
	file := g.file
	if fam, begin, end := traceCallKind(file, call); fam != traceNone || begin || end || g.isTraceQuery(call) {
		return false
	}
	switch call.Name {
	case "emptyList", "isEmpty", "listOf", "equals":
		return false
	}
	if file.Language == scanner.LangJava {
		if fn := g.sameFileFunction(call); fn != 0 {
			_, declares := file.FlatFindChild(fn, "throws")
			return declares
		}
		return false
	}
	if traceScopeFunctions[call.Name] {
		return false
	}
	if fn := g.sameFileFunction(call); fn != 0 {
		return !g.functionIsSafe(fn)
	}
	return true
}

// callThrownTypes returns the exception types a throwing call throws: a same-file Java method's declared `throws`
// types, as Lint routes them to the catch clauses, or the default.
func (g *traceGraph) callThrownTypes(call lintCall) []string {
	file := g.file
	if file.Language == scanner.LangJava {
		if fn := g.sameFileFunction(call); fn != 0 {
			if throws, ok := file.FlatFindChild(fn, "throws"); ok {
				var types []string
				for c := file.FlatFirstChild(throws); c != 0; c = file.FlatNextSib(c) {
					if !file.FlatIsNamed(c) {
						continue
					}
					if q := traceExceptionFQN(file, file.FlatNodeText(c)); q != "" {
						types = append(types, q)
					} else {
						return []string{g.defaultException()}
					}
				}
				if len(types) > 0 {
					return types
				}
			}
		}
	}
	return []string{g.defaultException()}
}

func (g *traceGraph) isTraceQuery(call lintCall) bool {
	if call.Name != "isEnabled" && call.Name != "isTagEnabled" {
		return false
	}
	recv := strings.TrimSpace(call.ReceiverText)
	return lintTypeRefMatches(g.file, recv, traceAndroidFQN) || lintTypeRefMatches(g.file, recv, traceAndroidxFQN)
}

// sameFileFunction returns the function of this file an unqualified (or this-qualified) call runs, or 0.
func (g *traceGraph) sameFileFunction(call lintCall) uint32 {
	if call.ReceiverNode != 0 && strings.TrimSpace(call.ReceiverText) != "this" {
		return 0
	}
	return lintPickSameFileFunction(g.file, g.funcs[call.Name], len(call.Args)+webViewTrailingLambdas(g.file, call.Idx), call.Idx)
}

// functionIsSafe ports Builder.isSafe for a same-file function: its body is empty or holds only literals, names,
// returns and conditionals of those, and locals initialized with them.
func (g *traceGraph) functionIsSafe(fn uint32) bool {
	if v, ok := g.safe[fn]; ok {
		return v
	}
	g.safe[fn] = false
	file := g.file
	if strings.Contains(file.FlatNodeText(fn), "throws") && file.Language == scanner.LangJava {
		return false
	}
	body := recyclerFunctionBody(file, fn)
	safe := body == 0 || g.exprIsSafe(body, 0)
	g.safe[fn] = safe
	return safe
}

func (g *traceGraph) exprIsSafe(n uint32, depth int) bool {
	file := g.file
	if n == 0 {
		return true
	}
	if depth > 16 {
		return false
	}
	switch file.FlatType(n) {
	case "function_body", "block", "statements", "control_structure_body", "parenthesized_expression", "if_expression",
		"jump_expression", "return_statement", "expression_statement", "property_declaration", "variable_declaration",
		"local_variable_declaration", "variable_declarator", "comparison_expression", "equality_expression",
		"conjunction_expression", "disjunction_expression":
		if t := file.FlatType(n); t == "jump_expression" && !strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(n)), "return") {
			return false
		}
		for c := file.FlatFirstChild(n); c != 0; c = file.FlatNextSib(c) {
			if file.FlatIsNamed(c) && !g.exprIsSafe(c, depth+1) {
				return false
			}
		}
		return true
	case "integer_literal", "real_literal", "boolean_literal", "string_literal", "character_literal", "null_literal",
		"decimal_integer_literal", "decimal_floating_point_literal", "true", "false", "null", "simple_identifier", "identifier",
		"line_comment", "multiline_comment", "block_comment", "binding_pattern_kind", "user_type", "type_identifier",
		"integral_type", "boolean_type", "floating_point_type", "this_expression", "this", "string_content":
		return true
	case "additive_expression", "multiplicative_expression":
		return !g.operatorThrows(n) && g.childrenSafe(n, depth)
	case "navigation_expression":
		// `this.x` and `a?.b` of safe parts; any other qualified access may throw.
		recv := file.FlatFirstChild(n)
		suffix, _ := file.FlatFindChild(n, "navigation_suffix")
		safeCall := strings.HasPrefix(strings.TrimSpace(file.FlatNodeText(suffix)), "?.")
		return (safeCall || file.FlatType(recv) == "this_expression") && g.exprIsSafe(recv, depth+1) && g.childrenSafe(suffix, depth)
	case "navigation_suffix":
		return g.childrenSafe(n, depth)
	}
	return false
}

func (g *traceGraph) childrenSafe(n uint32, depth int) bool {
	for c := g.file.FlatFirstChild(n); c != 0; c = g.file.FlatNextSib(c) {
		if g.file.FlatIsNamed(c) && !g.exprIsSafe(c, depth+1) {
			return false
		}
	}
	return true
}

// operatorThrows reports a Kotlin operator Lint treats as a throwing call: one other than plus, minus, times,
// comparisons, ranges and equality on primitives (so division, remainder, `!`, unary minus, indexing, `in`, and string
// concatenation). Java operators are not calls.
func (g *traceGraph) operatorThrows(n uint32) bool {
	file := g.file
	if file.Language == scanner.LangJava {
		return false
	}
	switch file.FlatType(n) {
	case "multiplicative_expression":
		parts := sdkNamedParts(file, n)
		if len(parts) == 2 {
			op := strings.TrimSpace(string(file.Content[file.FlatEndByte(parts[0]):file.FlatStartByte(parts[1])]))
			return op == "/" || op == "%"
		}
	case "additive_expression":
		for _, p := range sdkNamedParts(file, n) {
			if file.FlatType(trimSkipParens(file, p)) == "string_literal" {
				return true
			}
		}
	case "prefix_expression":
		op := strings.TrimSpace(file.FlatNodeText(file.FlatFirstChild(n)))
		return op == "!" || op == "-"
	case "indexing_expression":
		return true
	case "range_test":
		return true
	case "check_expression":
		// `x in c` and `x !in c` call contains(); `is` is a type check.
		for c := file.FlatFirstChild(n); c != 0; c = file.FlatNextSib(c) {
			if t := strings.TrimSpace(file.FlatNodeText(c)); !file.FlatIsNamed(c) && (t == "in" || t == "!in") {
				return true
			}
		}
	}
	return false
}

// propertyReadThrows ports visitSimpleNameReferenceExpression: reading a same-file Kotlin property with a delegate,
// or with a custom accessor whose body is not simple, is a call that can throw.
func (g *traceGraph) propertyReadThrows(id uint32) bool {
	file := g.file
	if file.Language != scanner.LangKotlin {
		return false
	}
	if p, ok := file.FlatParent(id); ok {
		switch file.FlatType(p) {
		case "variable_declaration", "parameter", "class_parameter", "function_declaration", "user_type", "value_argument_label",
			"lambda_parameters", "label", "import_header", "package_header", "type_identifier":
			return false
		case "value_argument":
			if flatValueArgumentExpression(file, p) != id {
				return false
			}
		}
	}
	return g.throwingProps[file.FlatNodeText(id)]
}

// traceThrowingProperties returns the names of the file's top-level and class-body Kotlin properties whose read Lint
// treats as a throwing call: those with a delegate, or with a getter whose body is not simple.
func traceThrowingProperties(file *scanner.File) map[string]bool {
	return filefacts.FileFact(fileFactsCache(), file, slotTraceThrowingProperties, func() map[string]bool {
		out := map[string]bool{}
		probe := &traceGraph{file: file, safe: map[uint32]bool{}}
		file.FlatWalkNodes(0, "property_declaration", func(decl uint32) {
			vd, ok := file.FlatFindChild(decl, "variable_declaration")
			if !ok {
				return
			}
			if scope, ok := file.FlatParent(decl); !ok || (file.FlatType(scope) != "class_body" && file.FlatType(scope) != "source_file") {
				return
			}
			if _, ok := file.FlatFindChild(decl, "property_delegate"); ok {
				out[lintDeclaredName(file, vd)] = true
				return
			}
			if getter, ok := file.FlatFindChild(decl, "getter"); ok {
				if body, hasBody := file.FlatFindChild(getter, "function_body"); hasBody && !probe.exprIsSafe(body, 0) {
					out[lintDeclaredName(file, vd)] = true
				}
			}
		})
		return out
	})
}

// traceSuspendFunctions maps the top-level coroutine suspend functions recognized inside a suspend function to their
// package.
var traceSuspendFunctions = map[string]string{
	"delay": "kotlinx.coroutines", "yield": "kotlinx.coroutines", "withContext": "kotlinx.coroutines",
	"withTimeout": "kotlinx.coroutines", "withTimeoutOrNull": "kotlinx.coroutines", "coroutineScope": "kotlinx.coroutines",
	"supervisorScope": "kotlinx.coroutines", "awaitAll": "kotlinx.coroutines", "joinAll": "kotlinx.coroutines",
	"awaitCancellation": "kotlinx.coroutines", "suspendCancellableCoroutine": "kotlinx.coroutines",
	"suspendCoroutine": "kotlin.coroutines",
}

// isSuspendCall reports a call of a suspend function: a same-file `suspend fun`, or a known coroutine one imported from
// its package (by name or a star import), in a suspend function. A same-named function imported from elsewhere is an
// ordinary call.
func (g *traceGraph) isSuspendCall(call lintCall) bool {
	file := g.file
	if file.Language != scanner.LangKotlin || !traceIsSuspend(file, g.fn) {
		return false
	}
	if fn := g.sameFileFunction(call); fn != 0 {
		return traceIsSuspend(file, fn)
	}
	pkg, known := traceSuspendFunctions[call.Name]
	if call.ReceiverNode != 0 || !known {
		return false
	}
	imp := lintImportsOf(file)
	if full, ok := imp.bySimple[call.Name]; ok {
		return full == pkg+"."+call.Name
	}
	for _, star := range imp.stars {
		if star == pkg {
			return true
		}
	}
	return false
}

func traceIsSuspend(file *scanner.File, fn uint32) bool {
	return file.FlatType(fn) == "function_declaration" && declHasModifier(file, fn, "suspend")
}
