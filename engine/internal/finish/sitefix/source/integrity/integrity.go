package integrity

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The datastore integrity builders, excluding pg-transaction-on-pool, and independentSelect.

var (
	poolPerRequestWrapped = fixkit.RequireReview(
		"The pool moves to module scope, so its configuration is read once at load time and its lifecycle changes.",
		poolPerRequest,
		nil,
	)
	transactionClientEscapeWrapped = fixkit.RequireReview(
		"The call now rolls back with the transaction instead of persisting on its own.",
		transactionClientEscape,
		nil,
	)
	prismaScopeUnverifiedWrapped = fixkit.RequireReview(
		"Adds a filter to the query, so it returns or changes fewer rows.",
		prismaScopeUnverified,
		nil,
	)

	independentSelectRe = jsre.MustCompile(`^select\s+(?:[0-9]+|\$[1-9][0-9]*|null|true|false)\s*;?$`, "i")
	sharedInitClientRe  = jsre.MustCompile(`^(?:typeorm|drizzle-orm/[a-z0-9-]+)\.`, "")
	reconnectClientRe   = jsre.MustCompile(`^(?:redis|@redis/client|mongodb|ioredis|mysql2(?:/promise)?)\.`, "")
	prismaScopeFieldRe  = jsre.MustCompile(`Constrain where\.([A-Za-z_][A-Za-z0-9_]*) to`, "")
	splitLineBreakRe    = jsre.MustCompile(`\r?\n`, "")

	closingMethods   = map[string]bool{"end": true, "close": true, "quit": true, "disconnect": true, "$disconnect": true, "destroy": true}
	uniqueOperations = map[string]bool{"findUnique": true, "findUniqueOrThrow": true, "update": true, "delete": true, "upsert": true}
)

func eolOf(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func isDeclarationKind(kind ast.Kind) bool {
	switch kind {
	case ast.KindVariableDeclaration, ast.KindParameter, ast.KindBindingElement,
		ast.KindFunctionDeclaration, ast.KindFunctionExpression,
		ast.KindClassDeclaration, ast.KindClassExpression, ast.KindEnumDeclaration:
		return true
	}
	return false
}

func bindingNamesWithin(root *ast.Node) map[string]bool {
	names := make(map[string]bool)
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		parent := tsx.Parent(child)
		if ast.IsIdentifier(child) && parent != nil && isDeclarationKind(parent.Kind) && parent.Name() == child {
			names[child.Text()] = true
		}
		tsx.ForEachChild(child, visit)
	}
	visit(root)
	return names
}

func isIdentReference(id *ast.Node) bool {
	parent := tsx.Parent(id)
	if parent == nil {
		return true
	}
	if ast.IsPropertyAccessExpression(parent) && parent.Name() == id {
		return false
	}
	if (ast.IsPropertyAssignment(parent) || ast.IsMethodDeclaration(parent)) && parent.Name() == id {
		return false
	}
	return true
}

// ---- pg-unreleased-checkout ----

func unreleasedCheckout(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	connect := fixkit.CalleeCall(node)
	if connect == nil || len(connect.Arguments()) != 0 ||
		!ast.IsPropertyAccessExpression(connect.Expression()) || connect.Expression().Name().Text() != "connect" {
		return nil
	}
	pool := connect.Expression().Expression()
	if !fixkit.IsPlainReference(pool) {
		return nil
	}
	receiver := connect
	for {
		p := tsx.Parent(receiver)
		if p == nil || (!ast.IsParenthesizedExpression(p) && !ast.IsAwaitExpression(p) && !ast.IsNonNullExpression(p)) {
			break
		}
		receiver = p
	}
	access := tsx.Parent(receiver)
	if access == nil || !ast.IsPropertyAccessExpression(access) || access.Expression() != receiver || access.Name().Text() != "query" {
		return nil
	}
	query := tsx.Parent(access)
	if query == nil || !ast.IsCallExpression(query) || query.Expression() != access {
		return nil
	}
	args := query.Arguments()
	if len(args) == 0 || !ast.IsStringLiteralLike(args[0]) || !independentSelectRe.Test(jskit.Trim(args[0].Text())) {
		return nil
	}
	start := fixkit.Start(source, receiver)
	if fixkit.HasCommentBetween(input.File.Text, start, fixkit.Start(source, pool)) ||
		fixkit.HasCommentBetween(input.File.Text, pool.End(), receiver.End()) {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   start,
			End:     receiver.End(),
			NewText: fixkit.TextOf(source, pool),
		}},
		Note: "`pool.query()` checks out a connection for this one statement and releases it afterwards.",
	}
}

// ---- pool-created-per-request-or-item ----

type lineRange struct {
	start, end int
}

func importsName(stmt *ast.Node, name string) bool {
	clause := stmt.AsImportDeclaration().ImportClause
	if clause == nil {
		return false
	}
	if clause.Name() != nil && clause.Name().Text() == name {
		return true
	}
	bindings := clause.AsImportClause().NamedBindings
	if bindings == nil {
		return false
	}
	if ast.IsNamespaceImport(bindings) {
		return bindings.Name().Text() == name
	}
	if ast.IsNamedImports(bindings) {
		for _, elem := range bindings.AsNamedImports().Elements.Nodes {
			if elem.Name().Text() == name {
				return true
			}
		}
	}
	return false
}

func anyDeclares(declarations []*ast.Node, name string) bool {
	for _, declaration := range declarations {
		if bindingNamesWithin(declaration)[name] {
			return true
		}
	}
	return false
}

func topLevelDeclaration(source *ast.SourceFile, name string) *ast.Node {
	for _, stmt := range tsx.Statements(source.AsNode()) {
		if ast.IsVariableStatement(stmt) {
			if anyDeclares(stmt.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes, name) {
				return stmt
			}
			continue
		}
		if ast.IsImportDeclaration(stmt) {
			if bindingNamesWithin(stmt)[name] || importsName(stmt, name) {
				return stmt
			}
			continue
		}
		if ast.IsDeclarationStatement(stmt) && stmt.Name() != nil && stmt.Name().Text() == name {
			return stmt
		}
	}
	return nil
}

func readableAtModuleScope(creation *ast.Node, topLevel *ast.Node, source *ast.SourceFile) bool {
	local := bindingNamesWithin(topLevel)
	readable := true
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if !readable {
			return
		}
		if child.Kind == ast.KindThisKeyword || child.Kind == ast.KindSuperKeyword {
			readable = false
			return
		}
		if ast.IsIdentifier(child) && isIdentReference(child) {
			decl := topLevelDeclaration(source, child.Text())
			hoisted := decl != nil && (ast.IsImportDeclaration(decl) || ast.IsFunctionDeclaration(decl))
			if local[child.Text()] || (decl != nil && !hoisted && decl.Pos() >= topLevel.Pos()) {
				readable = false
				return
			}
		}
		tsx.ForEachChild(child, visit)
	}
	visit(creation)
	return readable
}

func wholeLines(text string, source *ast.SourceFile, stmt *ast.Node) (lineRange, bool) {
	stmtStart := fixkit.Start(source, stmt)
	start := fixkit.LineStart(text, stmtStart)
	lb := strings.IndexByte(text[stmt.End():], '\n')
	end := len(text)
	if lb >= 0 {
		end = stmt.End() + lb
	}
	if end > 0 && text[end-1] == '\r' {
		end--
	}
	if start == 0 || jskit.Trim(text[start:stmtStart]) != "" || jskit.Trim(text[stmt.End():end]) != "" {
		return lineRange{}, false
	}
	delStart := start - 1
	if start >= 2 && text[start-2] == '\r' {
		delStart = start - 2
	}
	return lineRange{start: delStart, end: end}, true
}

func redeclaresName(node *ast.Node, name string) bool {
	opensScope := ast.IsFunctionLike(node) || ast.IsClassLike(node) || ast.IsBlock(node) ||
		ast.IsCaseBlock(node) || ast.IsCatchClause(node) || ast.IsIterationStatement(node, false)
	return opensScope && bindingNamesWithin(node)[name]
}

// closingStatement is the statement that closes the resource through this reference, nil when the reference is not a
// closing call; false when it is one that is not a statement of its own in a block.
func closingStatement(reference *ast.Node) (*ast.Node, bool) {
	access := tsx.Parent(reference)
	if access == nil || !ast.IsPropertyAccessExpression(access) || !closingMethods[access.Name().Text()] {
		return nil, true
	}
	call := tsx.Parent(access)
	if call == nil || !ast.IsCallExpression(call) || call.Expression() != access {
		return nil, true
	}
	if len(call.Arguments()) != 0 {
		return nil, false
	}
	holder := tsx.Parent(call)
	if holder != nil && ast.IsAwaitExpression(holder) {
		holder = tsx.Parent(holder)
	}
	if holder != nil && ast.IsExpressionStatement(holder) && tsx.Parent(holder) != nil && ast.IsBlock(tsx.Parent(holder)) {
		return holder, true
	}
	return nil, false
}

func closingStatements(scope *ast.Node, name string) ([]*ast.Node, bool) {
	var stmts []*ast.Node
	usable := true
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if !usable {
			return
		}
		if child != scope && redeclaresName(child, name) {
			usable = false
			return
		}
		if ast.IsIdentifier(child) && child.Text() == name && isIdentReference(child) {
			statement, movable := closingStatement(child)
			if !movable {
				usable = false
				return
			}
			if statement != nil {
				stmts = append(stmts, statement)
			}
		}
		tsx.ForEachChild(child, visit)
	}
	visit(scope)
	return stmts, usable
}

func connectsIn(scope *ast.Node, name string) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if found {
			return
		}
		if ast.IsPropertyAccessExpression(child) && child.Name().Text() == "connect" &&
			ast.IsIdentifier(child.Expression()) && child.Expression().Text() == name {
			found = true
			return
		}
		tsx.ForEachChild(child, visit)
	}
	visit(scope)
	return found
}

func poolPerRequest(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	creation := node
	if !ast.IsNewExpression(node) {
		creation = fixkit.CalleeCall(node)
	}
	if creation == nil {
		return nil
	}
	decl := tsx.Parent(creation)
	if decl == nil || !ast.IsVariableDeclaration(decl) || decl.Initializer() != creation || !ast.IsIdentifier(decl.Name()) {
		return nil
	}
	name := decl.Name().Text()
	list := tsx.Parent(decl)
	if list == nil || !ast.IsVariableDeclarationList(list) ||
		list.Flags&ast.NodeFlagsConst == 0 ||
		len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return nil
	}
	stmt := tsx.Parent(list)
	if stmt == nil || !ast.IsVariableStatement(stmt) || (stmt.Modifiers() != nil && len(stmt.Modifiers().Nodes) > 0) {
		return nil
	}
	scope := tsx.Parent(stmt)
	if scope == nil || !ast.IsBlock(scope) {
		return nil
	}
	topLevel := fixkit.Ancestor(stmt, func(curr *ast.Node) bool {
		p := tsx.Parent(curr)
		return p != nil && ast.IsSourceFile(p)
	})
	if topLevel == nil || topLevelDeclaration(source, name) != nil {
		return nil
	}
	if !readableAtModuleScope(creation, topLevel, source) {
		return nil
	}
	if fixkit.HasMultilineTemplate(source, fixkit.Start(source, stmt), stmt.End()) {
		return nil
	}
	msg := input.Finding.Str("message")
	if sharedInitClientRe.Test(msg) || (reconnectClientRe.Test(msg) && connectsIn(scope, name)) {
		return nil
	}
	closing, ok := closingStatements(scope, name)
	if !ok {
		return nil
	}
	toRemove := append([]*ast.Node{stmt}, closing...)
	removals := make([]lineRange, len(toRemove))
	for i, rem := range toRemove {
		if rem != stmt && fixkit.HasCommentBetween(text, fixkit.Start(source, rem), rem.End()) {
			return nil
		}
		r, ok := wholeLines(text, source, rem)
		if !ok {
			return nil
		}
		removals[i] = r
	}
	eol := eolOf(text)
	indent := fixkit.IndentationAt(text, fixkit.Start(source, stmt))
	rawLines := splitLineBreakRe.Split(fixkit.TextOf(source, stmt))
	hoistedLines := make([]string, len(rawLines))
	for i, line := range rawLines {
		hoistedLines[i] = strings.TrimPrefix(line, indent)
	}
	hoisted := strings.Join(hoistedLines, eol)
	insertOffset := fixkit.Start(source, topLevel)
	for c := range scanner.GetLeadingCommentRanges(nil, text, topLevel.Pos()) {
		insertOffset = c.Pos()
		break
	}
	insertAt := fixkit.LineStart(text, insertOffset)
	edits := make([]sitefix.Edit, 0, len(removals)+1)
	edits = append(edits, sitefix.Edit{Start: insertAt, End: insertAt, NewText: hoisted + eol + eol})
	for _, r := range removals {
		edits = append(edits, sitefix.Edit{Start: r.start, End: r.end, NewText: ""})
	}
	note := "Created once when the module loads and shared by every call, so its configuration must be available at import time."
	if len(closing) > 0 {
		note += " The per-call close was removed; close it once at shutdown instead."
	} else {
		note += " Close it at shutdown."
	}
	return &sitefix.Result{Edits: edits, Note: note}
}

// ---- prisma-transaction-client-escape ----

func transactionClientEscape(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	method := tsx.Parent(node)
	if method == nil || !ast.IsPropertyAccessExpression(method) || method.Name() != node {
		return nil
	}
	delegate := method.Expression()
	if !ast.IsPropertyAccessExpression(delegate) {
		return nil
	}
	client := delegate.Expression()
	callback := fixkit.Ancestor(method, ast.IsFunctionLike)
	if callback == nil {
		return nil
	}
	arg := callback
	for {
		p := tsx.Parent(arg)
		if p == nil || !ast.IsParenthesizedExpression(p) {
			break
		}
		arg = p
	}
	tx := tsx.Parent(arg)
	if tx == nil || !ast.IsCallExpression(tx) || len(tx.Arguments()) == 0 || tx.Arguments()[0] != arg ||
		!ast.IsPropertyAccessExpression(tx.Expression()) ||
		tx.Expression().Name().Text() != "$transaction" ||
		fixkit.TextOf(source, tx.Expression().Expression()) != fixkit.TextOf(source, client) {
		return nil
	}
	params := tsx.Parameters(callback)
	var edits []sitefix.Edit
	var name string
	if len(params) > 0 {
		param := params[0]
		if !ast.IsIdentifier(param.Name()) {
			return nil
		}
		name = param.Name().Text()
		if body := callback.Body(); body != nil && bindingNamesWithin(body)[name] {
			return nil
		}
	} else {
		fresh, ok := fixkit.FreshName(source, "tx", nil)
		if !ok {
			return nil
		}
		name = fresh
		paramPos := callback.ParameterList().Pos()
		edits = append(edits, sitefix.Edit{Start: paramPos, End: paramPos, NewText: name})
	}
	edits = append(edits, sitefix.Edit{Start: fixkit.Start(source, client), End: client.End(), NewText: name})
	return &sitefix.Result{
		Edits: edits,
		Note:  "The call now runs inside the transaction and rolls back with it. If it must persist when the transaction fails (an audit or failure record), move it after the transaction instead.",
	}
}

// ---- prisma-scope-unverified ----

func isPlainObject(node *ast.Node) bool {
	if !ast.IsObjectLiteralExpression(node) {
		return false
	}
	for _, prop := range node.AsObjectLiteralExpression().Properties.Nodes {
		if (!ast.IsPropertyAssignment(prop) && !ast.IsShorthandPropertyAssignment(prop)) || ast.IsComputedPropertyName(prop.Name()) {
			return false
		}
	}
	return true
}

func scopedPropNamed(obj *ast.Node, name string) *ast.Node {
	for _, prop := range obj.AsObjectLiteralExpression().Properties.Nodes {
		if (ast.IsPropertyAssignment(prop) || ast.IsShorthandPropertyAssignment(prop)) &&
			!ast.IsComputedPropertyName(prop.Name()) && prop.Name().Text() == name {
			return prop
		}
	}
	return nil
}

func addFirstProperty(source *ast.SourceFile, obj *ast.Node, property string, text string) sitefix.Edit {
	props := obj.AsObjectLiteralExpression().Properties.Nodes
	if len(props) == 0 {
		return sitefix.Edit{Start: fixkit.Start(source, obj), End: obj.End(), NewText: "{ " + property + " }"}
	}
	firstStart := fixkit.Start(source, props[0])
	multiline := strings.Contains(text[fixkit.Start(source, obj):firstStart], "\n")
	sep := ", "
	if multiline {
		sep = "," + eolOf(text) + fixkit.IndentationAt(text, firstStart)
	}
	return sitefix.Edit{Start: firstStart, End: firstStart, NewText: property + sep}
}

func prismaScopeUnverified(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	fm := prismaScopeFieldRe.Exec(input.Finding.Str("message"))
	if fm == nil || !fm.Matched[1] {
		return nil
	}
	field := fm.Groups[1]
	access := tsx.Parent(node)
	if access == nil {
		return nil
	}
	call := tsx.Parent(access)
	if call == nil || !ast.IsCallExpression(call) || call.Expression() != access || len(call.Arguments()) != 1 {
		return nil
	}
	options := call.Arguments()[0]
	if !isPlainObject(options) || input.Finding.Str("verifiedScopeField") != field {
		return nil
	}
	where := scopedPropNamed(options, "where")
	operation := ""
	if ast.IsPropertyAccessExpression(access) {
		operation = access.Name().Text()
	} else if ast.IsElementAccessExpression(access) && ast.IsStringLiteralLike(access.AsElementAccessExpression().ArgumentExpression) {
		operation = access.AsElementAccessExpression().ArgumentExpression.Text()
	}
	var edit sitefix.Edit
	if where == nil {
		edit = addFirstProperty(source, options, "where: { "+field+" }", text)
	} else if ast.IsPropertyAssignment(where) && ast.IsObjectLiteralExpression(where.Initializer()) {
		if !isPlainObject(where.Initializer()) || scopedPropNamed(where.Initializer(), field) != nil {
			return nil
		}
		edit = addFirstProperty(source, where.Initializer(), field, text)
	} else {
		if uniqueOperations[operation] {
			return nil
		}
		cond := "where"
		if ast.IsPropertyAssignment(where) {
			cond = fixkit.TextOf(source, where.Initializer())
		}
		edit = sitefix.Edit{
			Start:   fixkit.Start(source, where),
			End:     where.End(),
			NewText: "where: { AND: [" + cond + ", { " + field + " }] }",
		}
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{edit},
		Note:  "Filters by the `" + field + "` declared above. The checker verified its value comes from the configured authorization function.",
	}
}
