package integrity

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The await-before-early-exit fix and guardAfterAwait.

var (
	awaitBeforeEarlyExitWrapped = fixkit.RequireReview(
		"The awaited call no longer runs when the guard rejects, and the guard error now wins over a failure of that call.",
		awaitBeforeEarlyExitFix,
		nil,
	)
	errorTypeNameRe      = jsre.MustCompile(`(?:Error|Exception)$`, "")
	volatileStateCheckRe = jsre.MustCompile(`^is(?:Mounted|Unmounted|Cancell?ed|Aborted|Closed)$`, "")
	nonWhitespaceRe      = jsre.MustCompile(`\S`, "")
	volatileMemberNames  = map[string]bool{
		"aborted": true, "cancelled": true, "canceled": true, "current": true,
		"destroyed": true, "closed": true, "disposed": true, "throwIfAborted": true,
	}
)

func outsideWrappers(node *ast.Node) *ast.Node {
	curr := node
	for {
		p := tsx.Parent(curr)
		if p == nil || (!ast.IsParenthesizedExpression(p) && !ast.IsAsExpression(p) && !ast.IsNonNullExpression(p) && !ast.IsSatisfiesExpression(p) && !ast.IsTypeAssertion(p)) {
			return curr
		}
		curr = p
	}
}

func isExitStmt(stmt *ast.Node) bool {
	return ast.IsReturnStatement(stmt) || ast.IsThrowStatement(stmt)
}

func exitsEarly(stmt *ast.Node) bool {
	if ast.IsBlock(stmt) {
		stmts := tsx.Statements(stmt)
		return len(stmts) > 0 && isExitStmt(stmts[len(stmts)-1])
	}
	return isExitStmt(stmt)
}

func boundNamesInto(name *ast.Node, out map[string]bool) {
	if ast.IsIdentifier(name) {
		out[name.Text()] = true
		return
	}
	if ast.IsObjectBindingPattern(name) || ast.IsArrayBindingPattern(name) {
		for _, elem := range name.AsBindingPattern().Elements.Nodes {
			if ast.IsBindingElement(elem) && elem.Name() != nil {
				boundNamesInto(elem.Name(), out)
			}
		}
	}
}

func mentionsAnyName(root *ast.Node, names map[string]bool) bool {
	if len(names) == 0 {
		return false
	}
	found := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsIdentifier(node) && names[node.Text()] {
			found = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return found
}

func containsAwaitOrYield(root *ast.Node) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsAwaitExpression(node) || ast.IsYieldExpression(node) {
			found = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return found
}

func readsVolatileState(root *ast.Node) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsPropertyAccessExpression(node) {
			n := node.Name().Text()
			if volatileMemberNames[n] || volatileStateCheckRe.Test(n) {
				found = true
				return
			}
		}
		if ast.IsCallExpression(node) {
			callee := tsx.SkipParentheses(node.Expression())
			if callee != nil && ast.IsIdentifier(callee) && volatileStateCheckRe.Test(callee.Text()) {
				found = true
				return
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return found
}

func guardAfterAwait(awaited *ast.Node) (*ast.Node, *ast.Node) {
	expr := outsideWrappers(awaited)
	parent := tsx.Parent(expr)
	if parent == nil {
		return nil, nil
	}
	var stmt *ast.Node
	names := make(map[string]bool)
	if ast.IsExpressionStatement(parent) {
		stmt = parent
	} else if ast.IsVariableDeclaration(parent) && parent.Initializer() == expr {
		list := tsx.Parent(parent)
		if list != nil && ast.IsVariableDeclarationList(list) && len(list.AsVariableDeclarationList().Declarations.Nodes) == 1 && ast.IsVariableStatement(tsx.Parent(list)) {
			stmt = tsx.Parent(list)
			boundNamesInto(parent.Name(), names)
		}
	} else if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		parent.AsBinaryExpression().Right == expr && ast.IsIdentifier(parent.AsBinaryExpression().Left) &&
		tsx.Parent(parent) != nil && ast.IsExpressionStatement(tsx.Parent(parent)) {
		stmt = tsx.Parent(parent)
		names[parent.AsBinaryExpression().Left.Text()] = true
	}
	if stmt == nil || tsx.Parent(stmt) == nil || !ast.IsBlock(tsx.Parent(stmt)) {
		return nil, nil
	}
	siblings := tsx.Statements(tsx.Parent(stmt))
	idx := slices.Index(siblings, stmt)
	if idx < 0 || idx+1 >= len(siblings) {
		return nil, nil
	}
	guard := siblings[idx+1]
	if !ast.IsIfStatement(guard) {
		return nil, nil
	}
	ifStmt := guard.AsIfStatement()
	if ifStmt.ElseStatement != nil || !exitsEarly(ifStmt.ThenStatement) {
		return nil, nil
	}
	if mentionsAnyName(guard, names) || containsAwaitOrYield(guard) || readsVolatileState(ifStmt.Expression) {
		return nil, nil
	}
	return stmt, guard
}

func isWriteOpNode(node *ast.Node) bool {
	if ast.IsBinaryExpression(node) {
		op := node.AsBinaryExpression().OperatorToken.Kind
		return op >= ast.KindFirstAssignment && op <= ast.KindLastAssignment
	}
	if ast.IsPrefixUnaryExpression(node) {
		op := node.AsPrefixUnaryExpression().Operator
		return op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken
	}
	if ast.IsPostfixUnaryExpression(node) {
		op := node.AsPostfixUnaryExpression().Operator
		return op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken
	}
	return false
}

func isInertGuard(guard *ast.Node) bool {
	inert := true
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if !inert {
			return
		}
		buildsError := ast.IsNewExpression(node) && ast.IsIdentifier(node.Expression()) && errorTypeNameRe.Test(node.Expression().Text())
		if ast.IsCallExpression(node) || ast.IsTaggedTemplateExpression(node) || ast.IsAwaitExpression(node) ||
			ast.IsYieldExpression(node) || ast.IsDeleteExpression(node) || ast.IsFunctionLike(node) ||
			isWriteOpNode(node) || (ast.IsNewExpression(node) && !buildsError) {
			inert = false
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(guard)
	return inert
}

type localDecl struct {
	kind string
	decl *ast.Node
}

func declarationsByName(fn *ast.Node) map[string][]localDecl {
	decls := make(map[string][]localDecl)
	add := func(name, kind string, d *ast.Node) {
		decls[name] = append(decls[name], localDecl{kind: kind, decl: d})
	}
	var addBinding func(*ast.Node, string, *ast.Node)
	addBinding = func(name *ast.Node, kind string, d *ast.Node) {
		if ast.IsIdentifier(name) {
			add(name.Text(), kind, d)
			return
		}
		if ast.IsObjectBindingPattern(name) || ast.IsArrayBindingPattern(name) {
			for _, elem := range name.AsBindingPattern().Elements.Nodes {
				if ast.IsBindingElement(elem) && elem.Name() != nil {
					addBinding(elem.Name(), kind, d)
				}
			}
		}
	}
	for _, p := range tsx.Parameters(fn) {
		addBinding(p.Name(), "parameter", p)
	}
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if node != fn && ast.IsFunctionLike(node) {
			if ast.IsFunctionDeclaration(node) && node.Name() != nil {
				add(node.Name().Text(), "other", node)
			}
			return
		}
		if ast.IsVariableDeclaration(node) {
			kind := "other"
			if tsx.Parent(node) != nil && tsx.Parent(node).Flags&ast.NodeFlagsConst != 0 {
				kind = "const"
			}
			addBinding(node.Name(), kind, node)
		} else if ast.IsClassDeclaration(node) && node.Name() != nil {
			add(node.Name().Text(), "other", node)
		} else if ast.IsCatchClause(node) {
			if vd := node.AsCatchClause().VariableDeclaration; vd != nil {
				addBinding(vd.Name(), "other", vd)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	if fn.Body() != nil {
		visit(fn.Body())
	}
	return decls
}

func isGuardReference(id *ast.Node) bool {
	parent := tsx.Parent(id)
	if parent == nil {
		return true
	}
	if ast.IsPropertyAccessExpression(parent) {
		return parent.Expression() == id
	}
	if ast.IsPropertyAssignment(parent) {
		return parent.Initializer() == id
	}
	if ast.IsPropertySignatureDeclaration(parent) {
		return false
	}
	return !(ast.IsBindingElement(parent) || ast.IsParameterDeclaration(parent) || ast.IsVariableDeclaration(parent))
}

func referenceNameOf(node *ast.Node) string {
	if node.Kind == ast.KindThisKeyword {
		return "this"
	}
	if ast.IsIdentifier(node) && isGuardReference(node) {
		return node.Text()
	}
	return ""
}

// allBoundBefore: every declaration is a parameter or a const that ends by position.
func allBoundBefore(declarations []localDecl, position int) bool {
	for _, declaration := range declarations {
		if declaration.kind != "parameter" && (declaration.kind != "const" || declaration.decl.End() > position) {
			return false
		}
	}
	return true
}

func readsOnlyEarlierValues(source *ast.SourceFile, guard *ast.Node, awaited *ast.Node) bool {
	owner := fixkit.Ancestor(awaited, ast.IsFunctionLike)
	if owner == nil || owner.Body() == nil {
		return false
	}
	decls := declarationsByName(owner)
	objects := make(map[string]bool)
	var visitObjs func(*ast.Node)
	visitObjs = func(n *ast.Node) {
		if name := referenceNameOf(n); name != "" {
			objects[name] = true
		}
		tsx.ForEachChild(n, visitObjs)
	}
	visitObjs(awaited.Expression())
	awaitedStart := fixkit.Start(source, awaited)
	earlier := true
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if !earlier {
			return
		}
		if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
			recv := referenceNameOf(ast.SkipOuterExpressions(node.Expression(), ast.OEKAll))
			if recv != "" && objects[recv] {
				earlier = false
				return
			}
		}
		if ast.IsIdentifier(node) && isGuardReference(node) {
			local, hasLocal := decls[node.Text()]
			p := tsx.Parent(node)
			isNewErr := p != nil && ast.IsNewExpression(p) && p.Expression() == node && errorTypeNameRe.Test(node.Text()) && !hasLocal
			ok := isNewErr || node.Text() == "undefined"
			if !ok && hasLocal {
				ok = allBoundBefore(local, awaitedStart)
			}
			if !ok {
				earlier = false
				return
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(guard)
	return earlier
}

func awaitBeforeEarlyExitFix(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil || !ast.IsAwaitExpression(node) {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	awaitStmt, guard := guardAfterAwait(node)
	if awaitStmt == nil || guard == nil {
		return nil
	}
	guardStart := fixkit.Start(source, guard)
	between := text[awaitStmt.End():guardStart]
	if nonWhitespaceRe.Test(between) || !isInertGuard(guard) || !readsOnlyEarlierValues(source, guard, node) {
		return nil
	}
	awaitStart := fixkit.Start(source, awaitStmt)
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   awaitStart,
			End:     guard.End(),
			NewText: text[guardStart:guard.End()] + between + text[awaitStart:awaitStmt.End()],
		}},
		Note: "The guard now runs before the read, so a request it rejects skips the round trip.",
	}
}
