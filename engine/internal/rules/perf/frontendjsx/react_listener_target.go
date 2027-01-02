package frontendjsx

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// WrongListenerTargetProof requires the cleanup to name the same event on the
// other global. A local function that escapes could be removed elsewhere.
func WrongListenerTargetProof(site, returned *ast.Node, context *rule.Context) *rule.Object {
	args := tsx.Arguments(site)
	member := site.Expression()
	if len(args) != 2 || !ast.IsStringLiteralLike(args[0]) || !ast.IsIdentifier(args[1]) ||
		!ast.IsPropertyAccessExpression(member) || !ast.IsIdentifier(member.Expression()) ||
		!isPageTarget(member) || !ast.IsExpressionStatement(tsx.Parent(site)) ||
		tsx.Parent(tsx.Parent(site)) != tsx.Parent(returned) {
		return nil
	}
	cleanup := returned.Expression()
	if cleanup == nil || !ast.IsArrowFunction(cleanup) {
		return nil
	}
	other := "document"
	if member.Expression().Text() == "document" {
		other = "window"
	}
	body := cleanup.Body()
	statements := []*ast.Node{body}
	if ast.IsBlock(body) {
		statements = tsx.Statements(body)
	}
	var matched bool
	for _, statement := range statements {
		if ast.IsExpressionStatement(statement) {
			statement = statement.Expression()
		}
		if !otherGlobalRemoval(statement, other, context.Checker) {
			return nil
		}
		matched = matched || tsx.Arguments(statement)[0].Text() == args[0].Text()
	}
	if !matched || !localListenerOnly(args[1], other, context.Checker) ||
		startsOnlyOnce(site, context.Checker) || ownedByAppRoot(site, context) {
		return nil
	}
	return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.WrongListenerTarget)
}

func otherGlobalRemoval(call *ast.Node, other string, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) {
		return false
	}
	member := call.Expression()
	args := tsx.Arguments(call)
	return ast.IsPropertyAccessExpression(member) && member.Name().Text() == "removeEventListener" &&
		coresyntaxast.IsUnshadowedGlobal(member.Expression(), other, typeChecker) &&
		len(args) == 2 && ast.IsStringLiteralLike(args[0]) && ast.IsIdentifier(args[1])
}

func localListenerOnly(handler *ast.Node, other string, typeChecker *checker.Checker) bool {
	initializer := sharedmisc.ConstInitializer(handler, typeChecker)
	if initializer == nil || !ast.IsArrowFunction(initializer) {
		return false
	}
	declaration := tsx.FindAncestor(initializer, ast.IsVariableDeclaration)
	if declaration == nil || !ast.IsIdentifier(declaration.Name()) ||
		tsx.FindAncestor(declaration, ast.IsFunctionLike) == nil || declaration.End() > handler.Pos() {
		return false
	}
	for _, use := range coresyntaxast.ReferencesOf(handler, ast.GetSourceFileOfNode(handler).AsNode(), typeChecker) {
		if use == declaration.Name() {
			continue
		}
		parent := tsx.Parent(use)
		if !otherGlobalRemoval(parent, other, typeChecker) || tsx.Arguments(parent)[1] != use {
			return false
		}
	}
	return true
}
