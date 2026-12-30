package rel

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const resourceReviewNote = "The statements after the acquisition now sit in a try block, so the release also runs when one of them throws. Re-indent them with your formatter and check that nothing declared inside is used after the block."

var mjsMtsRe = jsre.MustCompile(`\.m[jt]s$`, "i")

type releaseSpec struct {
	methods []string
	call    string
}

func releaseSpecFor(ruleID string, declaration *ast.Node) *releaseSpec {
	if ruleID == "query-runner-not-released" {
		return &releaseSpec{methods: []string{"release"}, call: "release"}
	}
	if ruleID == "file-handle-not-closed" {
		return &releaseSpec{methods: []string{"close"}, call: "close"}
	}
	var init *ast.Node
	if declaration.Initializer() != nil {
		init = ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	}
	var call *ast.Node
	if init != nil && ast.IsAwaitExpression(init) {
		call = ast.SkipOuterExpressions(init.Expression(), ast.OEKAll)
	}
	var callee *ast.Node
	if call != nil && ast.IsCallExpression(call) {
		callee = ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	}
	connects := callee != nil && ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "connect"
	connectsByName := callee != nil && ast.IsIdentifier(callee) && callee.Text() == "connect"
	if connects || connectsByName {
		return &releaseSpec{methods: []string{"disconnect", "close"}, call: "disconnect"}
	}
	return &releaseSpec{methods: []string{"close"}, call: "close"}
}

func hasAsyncKeyword(node *ast.Node) bool {
	if !ast.CanHaveModifiers(node) {
		return false
	}
	mods := node.Modifiers()
	if mods == nil {
		return false
	}
	for _, m := range mods.Nodes {
		if m.Kind == ast.KindAsyncKeyword {
			return true
		}
	}
	return false
}

func isAsyncContext(source *ast.SourceFile, statement *ast.Node) bool {
	owner := fixkit.Ancestor(tsx.Parent(statement), func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsClassStaticBlockDeclaration(node)
	})
	if owner == nil {
		return mjsMtsRe.Test(source.FileName())
	}
	return ast.IsFunctionLike(owner) && hasAsyncKeyword(owner)
}

func walkNodes(root *ast.Node, fn func(*ast.Node)) {
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		fn(node)
		tsx.ForEachChild(node, visit)
	}
	visit(root)
}

func callsOnVariable(statements []*ast.Node, name string, methods []string) []*ast.Node {
	var calls []*ast.Node
	collect := func(node *ast.Node) {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) {
			pa := node.Expression().AsPropertyAccessExpression()
			if ast.IsIdentifier(pa.Expression) && pa.Expression.Text() == name && slices.Contains(methods, pa.Name().Text()) {
				calls = append(calls, node)
			}
		}
	}
	for _, stmt := range statements {
		walkNodes(stmt, collect)
	}
	return calls
}

func resourceEscapes(node *ast.Node, name string) bool {
	if !ast.IsIdentifier(node) || node.Text() != name {
		return false
	}
	access := tsx.Parent(node)
	if access == nil || !ast.IsPropertyAccessExpression(access) || access.Expression() != node {
		return true
	}
	call := tsx.Parent(access)
	if call == nil || !ast.IsCallExpression(call) || call.Expression() != access {
		return true
	}
	callParent := tsx.Parent(call)
	if callParent != nil && ast.IsAwaitExpression(callParent) {
		return false
	}
	if callParent == nil || !ast.IsVariableDeclaration(callParent) || !ast.IsIdentifier(callParent.Name()) {
		return true
	}
	declList := tsx.Parent(callParent)
	if declList == nil {
		return true
	}
	stmt := tsx.Parent(declList)
	if stmt == nil || !ast.IsVariableStatement(stmt) || tsx.Parent(stmt) == nil ||
		!ast.IsBlock(tsx.Parent(stmt)) || len(declList.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return true
	}
	siblings := tsx.Statements(tsx.Parent(stmt))
	idx := slices.Index(siblings, stmt)
	if idx < 0 || idx+1 >= len(siblings) {
		return true
	}
	next := siblings[idx+1]
	var value *ast.Node
	if ast.IsReturnStatement(next) || ast.IsExpressionStatement(next) {
		value = tsx.Unreparse(next.Expression())
	}
	return value == nil || !ast.IsAwaitExpression(value) || !ast.IsIdentifier(value.Expression()) ||
		value.Expression().Text() != callParent.Name().Text()
}

func containsUnawaitedCall(expr *ast.Node, pending *jskit.Set[string]) bool {
	if ast.IsAwaitExpression(expr) || ast.IsFunctionLike(expr) {
		return false
	}
	if ast.IsIdentifier(expr) {
		return pending.Has(expr.Text())
	}
	if ast.IsCallExpression(expr) || ast.IsNewExpression(expr) || ast.IsTaggedTemplateExpression(expr) {
		return true
	}
	return tsx.ForEachChildUntil(expr, func(child *ast.Node) bool {
		return containsUnawaitedCall(child, pending)
	})
}

func unsafeToRelease(statements []*ast.Node, resourceName string) bool {
	pending := jskit.NewSet[string]()
	found := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsFunctionLike(node) {
			walkNodes(node, func(child *ast.Node) {
				if ast.IsIdentifier(child) && child.Text() == resourceName {
					found = true
				}
			})
			return
		}
		if resourceEscapes(node, resourceName) {
			found = true
		}
		if ast.IsVariableDeclarationList(node) && (node.Flags&ast.NodeFlagsBlockScoped) == 0 {
			found = true
		}
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && node.Initializer() != nil {
			if containsUnawaitedCall(node.Initializer(), pending) {
				pending.Add(node.Name().Text())
			}
		}
		if ast.IsBinaryExpression(node) {
			bin := node.AsBinaryExpression()
			if bin.OperatorToken.Kind == ast.KindEqualsToken && ast.IsIdentifier(bin.Left) {
				if containsUnawaitedCall(bin.Right, pending) {
					pending.Add(bin.Left.Text())
				}
			}
		}
		if ast.IsReturnStatement(node) && node.Expression() != nil && containsUnawaitedCall(node.Expression(), pending) {
			found = true
		}
		tsx.ForEachChild(node, visit)
	}
	for _, stmt := range statements {
		visit(stmt)
	}
	return found
}

func releaseStatementOf(call *ast.Node) *ast.Node {
	parent := tsx.Parent(call)
	stmt := parent
	if parent != nil && ast.IsAwaitExpression(parent) {
		stmt = tsx.Parent(parent)
	}
	if stmt != nil && ast.IsExpressionStatement(stmt) {
		return stmt
	}
	return nil
}

// An earlier closure can capture a later declaration even if the closure is
// called only after initialization. A new try block would hide that binding.
func hidesEarlierReference(statements []*ast.Node, boundary int) bool {
	names := jskit.NewSet[string]()
	for _, stmt := range statements[boundary:] {
		switch stmt.Kind {
		case ast.KindVariableStatement:
			for _, declaration := range stmt.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
				coresyntaxast.BindingNames(declaration.Name(), names)
			}
		case ast.KindFunctionDeclaration, ast.KindClassDeclaration, ast.KindEnumDeclaration,
			ast.KindInterfaceDeclaration, ast.KindTypeAliasDeclaration, ast.KindModuleDeclaration:
			if name := stmt.Name(); name != nil {
				names.Add(name.Text())
			}
		}
	}
	if names.Len() == 0 {
		return false
	}
	var refsName func(*ast.Node) bool
	refsName = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && names.Has(node.Text()) {
			parent := tsx.Parent(node)
			return parent.Name() != node || ast.IsShorthandPropertyAssignment(parent)
		}
		return tsx.ForEachChildUntil(node, refsName)
	}
	for _, stmt := range statements[:boundary] {
		if refsName(stmt) {
			return true
		}
	}
	return false
}

func wrapInFinally(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	declaration := fixkit.Ancestor(input.Node, ast.IsVariableDeclaration)
	if declaration == nil || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	declList := tsx.Parent(declaration)
	if declList == nil {
		return nil
	}
	statement := tsx.Parent(declList)
	if statement == nil || !ast.IsVariableStatement(statement) || statement.Modifiers() != nil ||
		len(declList.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return nil
	}
	block := tsx.Parent(statement)
	if block == nil || !ast.IsBlock(block) {
		return nil
	}
	stmts := tsx.Statements(block)
	boundary := slices.Index(stmts, statement) + 1
	if boundary <= 0 || hidesEarlierReference(stmts, boundary) {
		return nil
	}
	following := stmts[boundary:]
	if len(following) == 0 {
		return nil
	}
	last := following[len(following)-1]
	ruleID := input.Finding.Str("ruleId")
	spec := releaseSpecFor(ruleID, declaration)
	if spec == nil || !isAsyncContext(source, statement) {
		return nil
	}
	name := declaration.Name().Text()
	if unsafeToRelease(following, name) {
		return nil
	}
	indentation := fixkit.IndentationAt(text, fixkit.Start(source, statement))
	existing := callsOnVariable(following, name, spec.methods)
	releaseText := "await " + name + "." + spec.call + "();"
	open := sitefix.Edit{Start: statement.End(), End: statement.End(), NewText: "\n" + indentation + "try {"}
	if len(existing) == 0 {
		closeEdit := sitefix.Edit{
			Start:   last.End(),
			End:     last.End(),
			NewText: "\n" + indentation + "} finally {\n" + indentation + "  " + releaseText + "\n" + indentation + "}",
		}
		return &sitefix.Result{Edits: []sitefix.Edit{open, closeEdit}, Note: resourceReviewNote, RequiresReview: true}
	}
	if len(existing) != 1 {
		return nil
	}
	releaseStmt := releaseStatementOf(existing[0])
	if releaseStmt == nil || releaseStmt != last || len(following) < 2 {
		return nil
	}
	releaseSource := fixkit.TextOf(source, releaseStmt)
	closeEdit := sitefix.Edit{
		Start:   fixkit.Start(source, releaseStmt),
		End:     releaseStmt.End(),
		NewText: "} finally {\n" + indentation + "  " + releaseSource + "\n" + indentation + "}",
	}
	return &sitefix.Result{Edits: []sitefix.Edit{open, closeEdit}, Note: resourceReviewNote, RequiresReview: true}
}
