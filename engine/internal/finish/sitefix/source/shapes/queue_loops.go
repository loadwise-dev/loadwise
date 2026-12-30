package shapes

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	queueAddWrappedFix = fixkit.RequireReview(
		"Jobs are added concurrently or in one bulk call, so their ordering and a partial failure differ from the serial loop.",
		queueAddFix,
		nil,
	)
	leadingBlankLineRe = jsre.MustCompile(`^[ \t]*\r?\n`, "")
)

func collectBindingNames(name *ast.Node, out map[string]bool) {
	if out == nil {
		return
	}
	if ast.IsIdentifier(name) {
		out[name.Text()] = true
		return
	}
	if ast.IsObjectBindingPattern(name) || ast.IsArrayBindingPattern(name) {
		for _, elem := range name.AsBindingPattern().Elements.Nodes {
			// A hole of an array pattern is a binding element without a name.
			if ast.IsBindingElement(elem) && elem.Name() != nil {
				collectBindingNames(elem.Name(), out)
			}
		}
	}
}

func bindingNamesOf(name *ast.Node) map[string]bool {
	out := make(map[string]bool)
	collectBindingNames(name, out)
	return out
}

func mentionsAny(node *ast.Node, names map[string]bool) bool {
	if len(names) == 0 {
		return false
	}
	if ast.IsIdentifier(node) && names[node.Text()] {
		return true
	}
	found := false
	tsx.ForEachChild(node, func(child *ast.Node) {
		if !found && mentionsAny(child, names) {
			found = true
		}
	})
	return found
}

func requiresAsyncMapper(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsAwaitExpression(node) || ast.IsYieldExpression(node) {
		return true
	}
	found := false
	tsx.ForEachChild(node, func(child *ast.Node) {
		if !found && requiresAsyncMapper(child) {
			found = true
		}
	})
	return found
}

func jobObject(source *ast.SourceFile, call *ast.Node) (string, bool) {
	args := call.Arguments()
	if len(args) < 2 || len(args) > 3 {
		return "", false
	}
	for _, arg := range args {
		if ast.IsSpreadElement(arg) || requiresAsyncMapper(arg) {
			return "", false
		}
	}
	name := args[0]
	data := args[1]
	if len(args) == 2 && !ast.IsStringLiteralLike(name) {
		return "", false
	}
	fields := []string{"name: " + fixkit.TextOf(source, name), "data: " + fixkit.TextOf(source, data)}
	if len(args) == 3 {
		fields = append(fields, "opts: "+fixkit.TextOf(source, args[2]))
	}
	return "{ " + strings.Join(fields, ", ") + " }", true
}

func isStableReceiver(receiver *ast.Node, itemNames map[string]bool) bool {
	return fixkit.IsPlainReference(receiver) && !mentionsAny(receiver, itemNames)
}

func mappedCollection(source *ast.SourceFile, loop *ast.Node, collectionKind string, mapperStr string) string {
	expr := loop.AsForInOrOfStatement().Expression
	collection := fixkit.TextOf(source, expr)
	if collectionKind != "array" {
		return "Array.from(" + collection + ", " + mapperStr + ")"
	}
	receiver := "(" + collection + ")"
	if ast.IsLeftHandSideExpression(expr) {
		receiver = collection
	}
	return receiver + ".map(" + mapperStr + ")"
}

type queueLoopSite struct {
	loop           *ast.Node
	block          *ast.Node
	item           *ast.Node
	statement      *ast.Node
	call           *ast.Node
	receiver       *ast.Node
	job            string
	source         *ast.SourceFile
	text           string
	collectionKind string
}

func buildMapper(site queueLoopSite, parameter string, trailing bool) string {
	indent := fixkit.IndentationAt(site.text, fixkit.Start(site.source, site.loop))
	blockStart := fixkit.Start(site.source, site.block)
	stmtStart := fixkit.Start(site.source, site.statement)
	leading := jskit.TrimEnd(leadingBlankLineRe.Replace(site.text[blockStart+1:stmtStart], func(*jsre.Match) string { return "" }))
	after := ""
	if trailing {
		after = jskit.TrimEnd(site.text[site.statement.End() : site.block.End()-1])
	}
	if leading == "" && after == "" {
		return "(" + parameter + ") => (" + site.job + ")"
	}
	var lines []string
	if leading != "" {
		lines = append(lines, leading)
	}
	lines = append(lines, indent+"  return "+site.job+";"+after, indent+"}")
	return "(" + parameter + ") => {\n" + strings.Join(lines, "\n")
}

func counterOf(statement *ast.Node) *ast.Node {
	if !ast.IsExpressionStatement(statement) {
		return nil
	}
	expr := statement.Expression()
	if ast.IsPostfixUnaryExpression(expr) || ast.IsPrefixUnaryExpression(expr) {
		var op ast.Kind
		var operand *ast.Node
		if ast.IsPostfixUnaryExpression(expr) {
			op = expr.AsPostfixUnaryExpression().Operator
			operand = expr.AsPostfixUnaryExpression().Operand
		} else {
			op = expr.AsPrefixUnaryExpression().Operator
			operand = expr.AsPrefixUnaryExpression().Operand
		}
		if op == ast.KindPlusPlusToken && fixkit.IsPlainReference(operand) {
			return operand
		}
	}
	if ast.IsBinaryExpression(expr) {
		bin := expr.AsBinaryExpression()
		if bin.OperatorToken.Kind == ast.KindPlusEqualsToken &&
			ast.IsNumericLiteral(bin.Right) && bin.Right.Text() == "1" &&
			fixkit.IsPlainReference(bin.Left) {
			return bin.Left
		}
	}
	return nil
}

func writtenTarget(node *ast.Node) *ast.Node {
	if ast.IsBinaryExpression(node) {
		op := node.AsBinaryExpression().OperatorToken.Kind
		if op >= ast.KindFirstAssignment && op <= ast.KindLastAssignment {
			return node.AsBinaryExpression().Left
		}
		return nil
	}
	if ast.IsPostfixUnaryExpression(node) {
		op := node.AsPostfixUnaryExpression().Operator
		if op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken {
			return node.AsPostfixUnaryExpression().Operand
		}
	}
	if ast.IsPrefixUnaryExpression(node) {
		op := node.AsPrefixUnaryExpression().Operator
		if op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken {
			return node.AsPrefixUnaryExpression().Operand
		}
	}
	return nil
}

func rootNameOf(node *ast.Node) (string, bool) {
	current := node
	for current != nil && (ast.IsPropertyAccessExpression(current) || ast.IsElementAccessExpression(current)) {
		current = current.Expression()
	}
	if current != nil && ast.IsIdentifier(current) {
		return current.Text(), true
	}
	return "", false
}

// Moving a var into the mapper changes its scope. A using declaration would
// release its resource before the job has been submitted.
func canMoveDeclaration(list *ast.Node) bool {
	scope := list.LoadFlags() & ast.NodeFlagsBlockScoped
	return scope == ast.NodeFlagsConst || scope == ast.NodeFlagsLet
}

func escapesItem(node *ast.Node, locals map[string]bool) bool {
	escapes := false
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if escapes || ast.IsFunctionLike(child) {
			return
		}
		if ast.IsVariableDeclarationList(child) && !canMoveDeclaration(child) ||
			ast.IsAwaitExpression(child) || ast.IsYieldExpression(child) ||
			ast.IsReturnStatement(child) || ast.IsBreakStatement(child) || ast.IsContinueStatement(child) {
			escapes = true
			return
		}
		if written := writtenTarget(child); written != nil {
			root, ok := rootNameOf(written)
			if !ok || !locals[root] {
				escapes = true
				return
			}
		}
		tsx.ForEachChild(child, visit)
	}
	visit(node)
	return escapes
}

func sideStatementsFix(site queueLoopSite) *sitefix.Result {
	loopParent := tsx.Parent(site.loop)
	if loopParent == nil || !fixkit.IsStatementList(loopParent) {
		return nil
	}
	statements := tsx.Statements(site.block)
	addIndex := slices.Index(statements, site.statement)
	if addIndex < 0 {
		return nil
	}
	before := statements[:addIndex]
	var counters []*ast.Node
	for _, later := range statements[addIndex+1:] {
		counter := counterOf(later)
		if counter == nil {
			return nil
		}
		counters = append(counters, counter)
	}
	locals := bindingNamesOf(site.item.Name())
	var visitDecl func(*ast.Node)
	visitDecl = func(n *ast.Node) {
		if ast.IsVariableDeclaration(n) {
			collectBindingNames(n.Name(), locals)
		}
		tsx.ForEachChild(n, visitDecl)
	}
	for _, st := range before {
		visitDecl(st)
	}
	for _, st := range before {
		if escapesItem(st, locals) {
			return nil
		}
	}
	if !isStableReceiver(site.receiver, locals) {
		return nil
	}
	counterNames := make(map[string]bool)
	for _, c := range counters {
		if root, ok := rootNameOf(c); ok {
			counterNames[root] = true
		}
	}
	for _, st := range before {
		if mentionsAny(st, counterNames) {
			return nil
		}
	}
	if mentionsAny(site.call, counterNames) {
		return nil
	}
	lastStmt := statements[len(statements)-1]
	afterText := site.text[site.statement.End():lastStmt.End()]
	if strings.Contains(afterText, "//") || strings.Contains(afterText, "/*") {
		return nil
	}
	if fixkit.HasCommentBetween(site.text, lastStmt.End(), site.loop.End()) {
		return nil
	}
	jobs, ok := fixkit.FreshName(site.source, "jobs", nil)
	if !ok {
		return nil
	}
	indent := fixkit.IndentationAt(site.text, fixkit.Start(site.source, site.loop))
	mapped := buildMapper(site, fixkit.TextOf(site.source, site.item.Name()), false)
	lines := []string{
		"const " + jobs + " = " + mappedCollection(site.source, site.loop, site.collectionKind, mapped) + ";",
		"await " + fixkit.TextOf(site.source, site.receiver) + ".addBulk(" + jobs + ");",
	}
	for _, c := range counters {
		lines = append(lines, fixkit.TextOf(site.source, c)+" += "+jobs+".length;")
	}
	note := "The jobs are now built for every item first and queued in one addBulk call, so a failure queues none of them instead of the ones before it."
	if len(before) > 0 {
		note += " The statements that ran before the add now run for every item before anything is queued."
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(site.source, site.loop, strings.Join(lines, "\n"+indent))},
		Note:  note,
	}
}

func queueLoopFix(call *ast.Node, input sitefix.Input) *sitefix.Result {
	source := input.File.Source
	text := input.File.Text
	awaited := tsx.Parent(call)
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	statement := tsx.Parent(awaited)
	if statement == nil || !ast.IsExpressionStatement(statement) {
		return nil
	}
	block := tsx.Parent(statement)
	if block == nil || !ast.IsBlock(block) {
		return nil
	}
	loop := tsx.Parent(block)
	if loop == nil || !ast.IsForOfStatement(loop) || loop.AsForInOrOfStatement().AwaitModifier != nil {
		return nil
	}
	collectionKind := input.Finding.Str("collectionKind")
	if collectionKind == "" || collectionKind != "array" && fixkit.BindingConflict(loop, "Array", nil) {
		return nil
	}
	init := loop.AsForInOrOfStatement().Initializer
	if !ast.IsVariableDeclarationList(init) || !canMoveDeclaration(init) {
		return nil
	}
	decls := init.AsVariableDeclarationList().Declarations.Nodes
	if len(decls) != 1 {
		return nil
	}
	item := decls[0]
	if requiresAsyncMapper(item.Name()) {
		return nil
	}
	receiver := call.Expression().Expression()
	job, ok := jobObject(source, call)
	if !ok {
		return nil
	}
	if fixkit.HasCommentBetween(text, fixkit.Start(source, loop), fixkit.Start(source, block)) {
		return nil
	}
	if fixkit.HasCommentBetween(text, fixkit.Start(source, statement), statement.End()) {
		return nil
	}
	site := queueLoopSite{
		loop:           loop,
		block:          block,
		item:           item,
		statement:      statement,
		call:           call,
		receiver:       receiver,
		job:            job,
		source:         source,
		text:           text,
		collectionKind: collectionKind,
	}
	if len(tsx.Statements(block)) == 1 {
		if !isStableReceiver(receiver, bindingNamesOf(item.Name())) {
			return nil
		}
		jobs := mappedCollection(source, loop, collectionKind, buildMapper(site, fixkit.TextOf(source, item.Name()), true))
		return &sitefix.Result{
			Edits: []sitefix.Edit{fixkit.ReplaceNode(source, loop, "await "+fixkit.TextOf(source, receiver)+".addBulk("+jobs+");")},
		}
	}
	return sideStatementsFix(site)
}

func queueMapFix(source *ast.SourceFile, call *ast.Node) *sitefix.Result {
	body := call
	if parent := tsx.Parent(call); parent != nil && ast.IsParenthesizedExpression(parent) {
		body = parent
	}
	arrow := tsx.Parent(body)
	if arrow == nil || !ast.IsArrowFunction(arrow) || arrow.Body() != body {
		return nil
	}
	mapCall := tsx.Parent(arrow)
	if mapCall == nil || !ast.IsCallExpression(mapCall) || ast.IsOptionalChain(mapCall) ||
		len(mapCall.Arguments()) != 1 || mapCall.Arguments()[0] != arrow {
		return nil
	}
	if !ast.IsPropertyAccessExpression(mapCall.Expression()) || mapCall.Expression().Name().Text() != "map" {
		return nil
	}
	all := tsx.Parent(mapCall)
	if all == nil || !ast.IsCallExpression(all) || ast.IsOptionalChain(all) ||
		len(all.Arguments()) != 1 || fixkit.TextOf(source, all.Expression()) != "Promise.all" {
		return nil
	}
	if fixkit.HasCommentBetween(source.Text(), fixkit.Start(source, all), all.End()) ||
		fixkit.BindingConflict(all, "Promise", nil) {
		return nil
	}
	receiver := call.Expression().Expression()
	paramNames := make(map[string]bool)
	params := tsx.Parameters(arrow)
	paramTexts := make([]string, len(params))
	for i, p := range params {
		collectBindingNames(p.Name(), paramNames)
		paramTexts[i] = fixkit.TextOf(source, p)
	}
	job, ok := jobObject(source, call)
	if !ok || !isStableReceiver(receiver, paramNames) {
		return nil
	}
	mapped := fixkit.TextOf(source, mapCall.Expression()) + "((" + strings.Join(paramTexts, ", ") + ") => (" + job + "))"
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, all, fixkit.TextOf(source, receiver)+".addBulk("+mapped+")")},
	}
}

func queueAddFix(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	call := fixkit.CalleeCall(node)
	if call == nil || ast.IsOptionalChain(call) || !ast.IsPropertyAccessExpression(call.Expression()) || call.Expression().Name() != node {
		return nil
	}
	if res := queueLoopFix(call, input); res != nil {
		return res
	}
	return queueMapFix(input.File.Source, call)
}
