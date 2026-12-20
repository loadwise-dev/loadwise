// Port of lib/performance/query-loops/query-loop-memo.ts.
package queryloopsquery

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var whitespaceRuns = jsre.MustCompile(`\s+`, "g")

func sameText(left *ast.Node, right *ast.Node) bool {
	withoutWhitespace := func(node *ast.Node) string {
		return whitespaceRuns.Replace(tsx.Text(sourceFileOf(node), node), func(match *jsre.Match) string { return "" })
	}
	return withoutWhitespace(left) == withoutWhitespace(right)
}

func isNullish(node *ast.Node) bool {
	return node.Kind == ast.KindNullKeyword || (ast.IsIdentifier(node) && node.Text() == "undefined")
}

// The caches a `!hit` or `!cache.has(key)` miss test reads, or with `hit` set the caches a `hit`,
// `cache.has(key)` or `hit !== undefined` hit test reads: `hit` comes from `cache.get(key)`,
// `cache[key]`, or a lookup call that receives the cache, such as `findByName(cached, name)` or
// `cached.find(...)`.
func testedCaches(condition *ast.Node, typeChecker *checker.Checker, hit bool) []*ast.Node {
	equality := []ast.Kind{ast.KindEqualsEqualsEqualsToken, ast.KindEqualsEqualsToken}
	if hit {
		equality = []ast.Kind{ast.KindExclamationEqualsEqualsToken, ast.KindExclamationEqualsToken}
	}
	value := skipOuterExpressions(condition)
	switch {
	case !hit && ast.IsPrefixUnaryExpression(value) && value.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken:
		value = skipOuterExpressions(tsx.Unreparse(value.AsPrefixUnaryExpression().Operand))
	case ast.IsBinaryExpression(value) && containsKind(equality, value.AsBinaryExpression().OperatorToken.Kind) && isNullish(value.AsBinaryExpression().Right):
		value = skipOuterExpressions(tsx.Unreparse(value.AsBinaryExpression().Left))
	case !hit:
		return nil
	}
	if ast.IsCallExpression(value) && ast.IsPropertyAccessExpression(expressionOf(value)) {
		if expressionOf(value).Name().Text() == "has" {
			return []*ast.Node{expressionOf(expressionOf(value))}
		}
		return nil
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	initializer := skipOuterExpressions(declaration.Initializer())
	if ast.IsElementAccessExpression(initializer) {
		return []*ast.Node{expressionOf(initializer)}
	}
	if !ast.IsCallExpression(initializer) {
		return nil
	}
	caches := []*ast.Node{}
	if ast.IsPropertyAccessExpression(expressionOf(initializer)) {
		caches = append(caches, expressionOf(expressionOf(initializer)))
	}
	for _, argument := range tsx.Arguments(initializer) {
		if ast.IsIdentifier(argument) {
			caches = append(caches, argument)
		}
	}
	return caches
}

func containsKind(kinds []ast.Kind, kind ast.Kind) bool {
	for _, candidate := range kinds {
		if candidate == kind {
			return true
		}
	}
	return false
}

// The miss branch writes the loaded value back with `cache.set`, `cache.push` or `cache[key] =`.
func storesInto(statement *ast.Node, cache *ast.Node) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(expressionOf(node)) {
			callee := expressionOf(node)
			if (callee.Name().Text() == "set" || callee.Name().Text() == "push") && sameText(expressionOf(callee), cache) {
				return true
			}
		}
		if ast.IsBinaryExpression(node) &&
			node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
			ast.IsElementAccessExpression(node.AsBinaryExpression().Left) &&
			sameText(expressionOf(node.AsBinaryExpression().Left), cache) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(statement)
}

// IsMemoised is isMemoised of query-loop-memo.ts. A nil owner stands for the omitted argument.
// `cache ??= await load()` and a lookup that loads only on a miss and stores the result run once
// per distinct key.
func IsMemoised(call model.QueryCall, typeChecker *checker.Checker, owner model.RepeatOwner) bool {
	expression := sharedmisc.OutermostExpression(call)
	if ast.IsAwaitExpression(parentOf(expression)) {
		expression = sharedmisc.OutermostExpression(parentOf(expression))
	}
	assignment := parentOf(expression)
	if ast.IsBinaryExpression(assignment) &&
		tsx.Unreparse(assignment.AsBinaryExpression().Right) == expression &&
		(assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionEqualsToken ||
			assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarEqualsToken) {
		return true
	}
	// A miss test outside the loop guards the whole loop, which still queries once per item.
	for current := call; current != owner && parentOf(current) != nil && !ast.IsFunctionLike(parentOf(current)); current = parentOf(current) {
		parent := parentOf(current)
		if !ast.IsIfStatement(parent) {
			continue
		}
		// `if (!cache.has(key)) { load; store }` or `if (cache.has(key)) { use } else { load; store }`.
		onHit := parent.AsIfStatement().ElseStatement == current
		if !onHit && parent.AsIfStatement().ThenStatement != current {
			continue
		}
		for _, cache := range testedCaches(tsx.Unreparse(parent.AsIfStatement().Expression), typeChecker, onHit) {
			if storesInto(current, cache) {
				return true
			}
		}
	}
	return false
}
