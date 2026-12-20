// Port of lib/performance/analysis/call-syntax.ts.
package coresyntaxast

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// SkipParentheses is skipParentheses of call-syntax.ts.
func SkipParentheses(node *ast.Node) *ast.Node {
	current := node
	for current.Kind == ast.KindParenthesizedExpression {
		current = tsx.Unreparse(current.Expression())
	}
	return current
}

// CalleeName is calleeName(call, unwrap). A nil unwrap stands for the omitted argument. The second result is false
// where TypeScript returns undefined.
func CalleeName(call *ast.Node, unwrap func(node *ast.Node) *ast.Node) (string, bool) {
	expression := tsx.Unreparse(call.Expression())
	var callee *ast.Node
	if unwrap != nil {
		callee = unwrap(expression)
	} else {
		callee = ast.SkipOuterExpressions(expression, ast.OEKAll)
	}
	switch callee.Kind {
	case ast.KindIdentifier:
		return callee.Text(), true
	case ast.KindPropertyAccessExpression:
		return callee.Name().Text(), true
	}
	return "", false
}

// ModulePathOf is the path of a declaration below node_modules (`@types/node/fs.d.ts`); the second result is false
// for project code.
func ModulePathOf(declaration *ast.Node) (string, bool) {
	filename := system.NormalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName())
	const marker = "/node_modules/"
	start := strings.LastIndex(filename, marker)
	if start < 0 {
		return "", false
	}
	return filename[start+len(marker):], true
}

// IsFunctionWithBody is a function-like declaration that has a body, so overloads and ambient signatures are left
// out. A nil node is false.
func IsFunctionWithBody(node *ast.Node) bool {
	return node != nil && ast.IsFunctionLike(node) && node.Body() != nil
}

// OuterParentheses is outerParentheses of call-syntax.ts.
func OuterParentheses(node *ast.Node) *ast.Node {
	value := node
	for tsx.Parent(value).Kind == ast.KindParenthesizedExpression {
		value = tsx.Parent(value)
	}
	return value
}

// AwaitedPromiseGroupInput is a direct input to a built-in Promise.all or allSettled whose result is awaited or
// returned.
func AwaitedPromiseGroupInput(call *ast.Node, typeChecker *checker.Checker) bool {
	element := OuterParentheses(call)
	list := tsx.Parent(element)
	if list.Kind != ast.KindArrayLiteralExpression {
		return false
	}
	argument := OuterParentheses(list)
	group := tsx.Parent(argument)
	if group.Kind != ast.KindCallExpression {
		return false
	}
	groupArguments := tsx.Arguments(group)
	if len(groupArguments) == 0 || tsx.Unreparse(groupArguments[0]) != argument {
		return false
	}
	callee := ast.SkipOuterExpressions(tsx.Unreparse(group.Expression()), ast.OEKAll)
	if callee.Kind != ast.KindPropertyAccessExpression {
		return false
	}
	name := callee.Name().Text()
	if (name != "all" && name != "allSettled") || !IsUnshadowedGlobal(tsx.Unreparse(callee.Expression()), "Promise", typeChecker) {
		return false
	}
	consumer := tsx.Parent(OuterParentheses(group))
	return consumer.Kind == ast.KindAwaitExpression || consumer.Kind == ast.KindReturnStatement
}
