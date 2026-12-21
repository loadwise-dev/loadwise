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

// Port of performance/site-fixes/transaction-io.ts.

const (
	movedAfterNote  = "The call now runs after the transaction commits, so a failure no longer rolls back the writes, and it no longer runs when the transaction fails. If the writes must not stay without it, record it in an outbox table inside the transaction instead."
	movedBeforeNote = "The call now runs just before the transaction opens. It can run even when the transaction fails to start, and a callback retry no longer repeats it. Review those failure and retry semantics before applying."
)

var (
	transactionMethods = map[string]bool{"transaction": true, "$transaction": true}
	whichReachesRe     = jsre.MustCompile(`\bwhich reaches\b`, "")
	splitLineBreakRe   = jsre.MustCompile(`\r?\n`, "")
)

func isTransactionCall(node *ast.Node) bool {
	return node != nil && ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) &&
		transactionMethods[node.Expression().Name().Text()]
}

func isPropAccessName(id *ast.Node) bool {
	parent := tsx.Parent(id)
	return parent != nil && ast.IsPropertyAccessExpression(parent) && parent.Name() == id
}

func referencedNames(node *ast.Node) map[string]bool {
	names := make(map[string]bool)
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if ast.IsIdentifier(current) && !isPropAccessName(current) {
			names[current.Text()] = true
		}
		tsx.ForEachChild(current, visit)
	}
	visit(node)
	return names
}

func declaredNamesIn(callback *ast.Node) map[string]bool {
	names := make(map[string]bool)
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if ast.IsParameterDeclaration(current) || ast.IsVariableDeclaration(current) {
			if name := current.Name(); name != nil {
				collectBindingNames(name, names)
			}
		} else if (ast.IsFunctionDeclaration(current) || ast.IsClassDeclaration(current)) && current.Name() != nil {
			names[current.Name().Text()] = true
		}
		tsx.ForEachChild(current, visit)
	}
	visit(callback)
	return names
}

func containsInSameFunction(node *ast.Node, predicate func(*ast.Node) bool) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if found || (current != node && ast.IsFunctionLike(current)) {
			return
		}
		if predicate(current) {
			found = true
			return
		}
		tsx.ForEachChild(current, visit)
	}
	visit(node)
	return found
}

func isWriteTo(node *ast.Node, names map[string]bool) bool {
	if ast.IsBinaryExpression(node) {
		bin := node.AsBinaryExpression()
		op := bin.OperatorToken.Kind
		return op >= ast.KindFirstAssignment && op <= ast.KindLastAssignment &&
			ast.IsIdentifier(bin.Left) && names[bin.Left.Text()]
	}
	if ast.IsPrefixUnaryExpression(node) {
		op := node.AsPrefixUnaryExpression().Operand
		return ast.IsIdentifier(op) && names[op.Text()]
	}
	if ast.IsPostfixUnaryExpression(node) {
		op := node.AsPostfixUnaryExpression().Operand
		return ast.IsIdentifier(op) && names[op.Text()]
	}
	return false
}

// holdsMultilineTemplate looks only inside node: a template around it keeps its text when node moves.
func holdsMultilineTemplate(source *ast.SourceFile, node *ast.Node) bool {
	isTemplate := ast.IsTemplateExpression(node) || ast.IsNoSubstitutionTemplateLiteral(node)
	if isTemplate && strings.Contains(fixkit.TextOf(source, node), "\n") {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return holdsMultilineTemplate(source, child) })
}

func countNamesIn(node *ast.Node, name string) int {
	count := 0
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if ast.IsIdentifier(current) && current.Text() == name {
			count++
		}
		tsx.ForEachChild(current, visit)
	}
	visit(node)
	return count
}

func moveCallAfterTransaction(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	if whichReachesRe.Test(input.Finding.Str("message")) {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	call := fixkit.CalleeCall(node)
	if call == nil {
		return nil
	}
	awaited := tsx.Parent(call)
	if awaited == nil || !ast.IsAwaitExpression(awaited) || awaited.Expression() != call {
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
	callback := tsx.Parent(block)
	if callback == nil || (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) {
		return nil
	}
	tx := tsx.Parent(callback)
	if !isTransactionCall(tx) || !slices.Contains(tx.Arguments(), callback) {
		return nil
	}
	txAwait := tsx.Parent(tx)
	if txAwait == nil || !ast.IsAwaitExpression(txAwait) || txAwait.Expression() != tx {
		return nil
	}
	txStmt := tsx.Parent(txAwait)
	if txStmt != nil && ast.IsVariableDeclaration(txStmt) && txStmt.Initializer() == txAwait {
		list := tsx.Parent(txStmt)
		if list == nil || !ast.IsVariableDeclarationList(list) || len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 {
			return nil
		}
		txStmt = tsx.Parent(list)
	}
	if txStmt == nil || (!ast.IsExpressionStatement(txStmt) && !ast.IsVariableStatement(txStmt)) {
		return nil
	}
	txParent := tsx.Parent(txStmt)
	if txParent == nil || !ast.IsBlock(txParent) || tsx.Parent(txParent) == nil || !ast.IsFunctionLike(tsx.Parent(txParent)) {
		return nil
	}
	// Safety check
	params := tsx.Parameters(callback)
	clientName := ""
	if len(params) > 0 && ast.IsIdentifier(params[0].Name()) {
		clientName = params[0].Name().Text()
	}
	callNames := referencedNames(call)
	declared := declaredNamesIn(callback)
	for name := range callNames {
		if declared[name] {
			return nil
		}
	}
	if strings.Contains(fixkit.TextOf(source, call), "\n") || containsInSameFunction(call, ast.IsAwaitExpression) {
		return nil
	}
	if !ast.IsArrowFunction(callback) && containsInSameFunction(call, func(n *ast.Node) bool { return n.Kind == ast.KindThisKeyword }) {
		return nil
	}
	if containsInSameFunction(block, func(n *ast.Node) bool { return isWriteTo(n, callNames) }) {
		return nil
	}
	stmts := tsx.Statements(block)
	pos := slices.Index(stmts, statement)
	for _, earlier := range stmts[:pos] {
		if containsInSameFunction(earlier, func(n *ast.Node) bool { return ast.IsReturnStatement(n) || ast.IsThrowStatement(n) }) {
			return nil
		}
	}
	for _, later := range stmts[pos+1:] {
		mentioned := referencedNames(later)
		for name := range callNames {
			if mentioned[name] {
				return nil
			}
		}
		if containsInSameFunction(later, func(n *ast.Node) bool {
			return ast.IsCallExpression(n) && (clientName == "" || !referencedNames(n)[clientName])
		}) {
			return nil
		}
	}
	stmtStart := fixkit.Start(source, statement)
	removeStart := fixkit.LineStart(text, stmtStart)
	removeEndLine := strings.IndexByte(text[statement.End():], '\n')
	removeEnd := len(text)
	if removeEndLine >= 0 {
		removeEnd = statement.End() + removeEndLine + 1
	}
	if jskit.Trim(text[removeStart:stmtStart]) != "" || jskit.Trim(text[statement.End():removeEnd]) != "" {
		return nil
	}
	txEnd := txStmt.End()
	lineRestEnd := strings.IndexByte(text[txEnd:], '\n')
	if lineRestEnd < 0 {
		lineRestEnd = len(text)
	} else {
		lineRestEnd += txEnd
	}
	if jskit.Trim(text[txEnd:lineRestEnd]) != "" {
		return nil
	}
	lineBreak := "\n"
	if strings.Contains(text, "\r\n") {
		lineBreak = "\r\n"
	}
	indent := fixkit.IndentationAt(text, fixkit.Start(source, txStmt))
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			{Start: removeStart, End: removeEnd, NewText: ""},
			{Start: txEnd, End: txEnd, NewText: lineBreak + indent + "await " + fixkit.TextOf(source, call) + ";"},
		},
		Note:           movedAfterNote,
		RequiresReview: true,
	}
}

func isAsyncFuncNode(node *ast.Node) bool {
	return ast.GetCombinedModifierFlags(node)&ast.ModifierFlagsAsync != 0
}

func moveCallBeforeTransaction(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	call := fixkit.CalleeCall(node)
	if call == nil {
		return nil
	}
	callback := fixkit.Ancestor(call, ast.IsFunctionLike)
	if callback == nil || (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) {
		return nil
	}
	block := callback.Body()
	if block == nil || !ast.IsBlock(block) {
		return nil
	}
	tx := tsx.Parent(callback)
	if !isTransactionCall(tx) || !slices.Contains(tx.Arguments(), callback) {
		return nil
	}
	awaited := tsx.Parent(call)
	if awaited == nil || !ast.IsAwaitExpression(awaited) || awaited.Expression() != call {
		return nil
	}
	statement := tsx.Parent(awaited)
	var declared []string
	if statement != nil && ast.IsVariableDeclaration(statement) && statement.Initializer() == awaited {
		list := tsx.Parent(statement)
		if list == nil || !ast.IsVariableDeclarationList(list) ||
			len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
			list.Flags&ast.NodeFlagsConst == 0 {
			return nil
		}
		for name := range declaredNamesIn(statement) {
			declared = append(declared, name)
		}
		statement = tsx.Parent(list)
	}
	if statement == nil || (!ast.IsExpressionStatement(statement) && !ast.IsVariableStatement(statement)) || tsx.Parent(statement) != block {
		return nil
	}
	stmts := tsx.Statements(block)
	stmtIdx := slices.Index(stmts, statement)
	for _, cand := range stmts[:stmtIdx] {
		if !ast.IsVariableStatement(cand) || cand.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst == 0 {
			return nil
		}
		for _, decl := range cand.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if !isPure(decl.Initializer(), nil) {
				return nil
			}
		}
	}
	inside := declaredNamesIn(callback)
	for name := range referencedNames(call) {
		if inside[name] {
			return nil
		}
	}
	if !ast.IsArrowFunction(callback) && containsInSameFunction(call, func(n *ast.Node) bool { return n.Kind == ast.KindThisKeyword }) {
		return nil
	}
	current := tx
	if p := tsx.Parent(current); p != nil && ast.IsAwaitExpression(p) && p.Expression() == current {
		current = p
	}
	holder := tsx.Parent(current)
	var txStmt *ast.Node
	if holder != nil && (ast.IsReturnStatement(holder) || ast.IsExpressionStatement(holder)) {
		txStmt = holder
	} else if holder != nil && ast.IsVariableDeclaration(holder) && holder.Initializer() == current {
		if list := tsx.Parent(holder); list != nil && ast.IsVariableDeclarationList(list) && len(list.AsVariableDeclarationList().Declarations.Nodes) == 1 {
			txStmt = tsx.Parent(list)
		}
	}
	if txStmt == nil || tsx.Parent(txStmt) == nil || !ast.IsBlock(tsx.Parent(txStmt)) {
		return nil
	}
	outerFunc := fixkit.Ancestor(tsx.Parent(txStmt), ast.IsFunctionLike)
	if outerFunc == nil || !isAsyncFuncNode(outerFunc) {
		return nil
	}
	for _, name := range declared {
		if countNamesIn(outerFunc, name) > countNamesIn(callback, name) {
			return nil
		}
	}
	stmtStart := fixkit.Start(source, statement)
	removeStart := fixkit.LineStart(text, stmtStart)
	removeEndLine := strings.IndexByte(text[statement.End():], '\n')
	removeEnd := len(text)
	if removeEndLine >= 0 {
		removeEnd = statement.End() + removeEndLine + 1
	}
	if jskit.Trim(text[removeStart:stmtStart]) != "" || jskit.Trim(text[statement.End():removeEnd]) != "" {
		return nil
	}
	anchorStart := fixkit.Start(source, txStmt)
	if jskit.Trim(text[fixkit.LineStart(text, anchorStart):anchorStart]) != "" {
		return nil
	}
	outer := fixkit.IndentationAt(text, anchorStart)
	inner := fixkit.IndentationAt(text, stmtStart)
	if holdsMultilineTemplate(source, statement) || !strings.HasPrefix(inner, outer) {
		return nil
	}
	extra := inner[len(outer):]
	rawLines := splitLineBreakRe.Split(text[stmtStart:statement.End()])
	lines := make([]string, len(rawLines))
	lines[0] = rawLines[0]
	for i := 1; i < len(rawLines); i++ {
		if jskit.Trim(rawLines[i]) != "" && !strings.HasPrefix(rawLines[i], extra) {
			return nil
		}
		// A blank line can be shorter than the indentation it loses.
		lines[i] = rawLines[i][min(len(extra), len(rawLines[i])):]
	}
	lineBreak := "\n"
	if strings.Contains(text, "\r\n") {
		lineBreak = "\r\n"
	}
	anchorLine := fixkit.LineStart(text, anchorStart)
	prevLineEnd := removeStart - 1
	if removeStart >= 2 && text[removeStart-2] == '\r' {
		prevLineEnd = removeStart - 2
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			{Start: anchorLine, End: anchorLine, NewText: outer + strings.Join(lines, lineBreak) + lineBreak},
			{Start: prevLineEnd, End: statement.End(), NewText: ""},
		},
		Note:           movedBeforeNote,
		RequiresReview: true,
	}
}

func moveExternalCall(input sitefix.Input) *sitefix.Result {
	if res := moveCallBeforeTransaction(input); res != nil {
		return res
	}
	return moveCallAfterTransaction(input)
}
