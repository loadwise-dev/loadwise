package reportcontext

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var arrayCallbacks = map[string]bool{
	"every": true, "filter": true, "find": true, "findIndex": true, "findLast": true, "findLastIndex": true,
	"flatMap": true, "forEach": true, "map": true, "reduce": true, "reduceRight": true, "some": true,
	"sort": true, "toSorted": true,
}
var arrayInterfaces = map[string]bool{"Array": true, "ReadonlyArray": true}
var keyedInterfaces = map[string]bool{"Map": true, "ReadonlyMap": true, "Set": true, "ReadonlySet": true}

// repeatCaches are standardInterfaceCache and repeatOwnerCache of lib/performance/collections/repeated.ts, keyed by the
// checker, which is one per program here.
type repeatCaches struct {
	standardInterfaces map[*ast.Node]string
	repeatOwners       map[*ast.Node]*ast.Node
}

var repeatCachesKey = rule.NewKey[*repeatCaches]("reportcontext.repeat-caches")

func newRepeatCaches() *repeatCaches {
	return &repeatCaches{standardInterfaces: map[*ast.Node]string{}, repeatOwners: map[*ast.Node]*ast.Node{}}
}

func repeatCachesOf(context *rule.Context) *repeatCaches {
	if context.Program == nil {
		return newRepeatCaches()
	}
	return repeatCachesKey.InProgram(context.Program, newRepeatCaches)
}

// standardInterface is standardInterface of repeated.ts; "" stands for undefined.
func standardInterface(context *rule.Context, call *ast.Node) string {
	caches := repeatCachesOf(context)
	if cached, ok := caches.standardInterfaces[call]; ok {
		return cached
	}
	result := ""
	if signature := context.Checker.GetResolvedSignature(call); signature != nil {
		declaration := signature.Declaration()
		if declaration != nil && context.Program.TS.IsSourceFileDefaultLibrary(ast.GetSourceFileOfNode(declaration).Path()) {
			if owner := declaration.Parent; owner != nil && owner.Kind == ast.KindInterfaceDeclaration {
				result = owner.Name().Text()
			}
		}
	}
	caches.standardInterfaces[call] = result
	return result
}

// isStandardArrayCall is isStandardArrayCall of repeated.ts.
func isStandardArrayCall(context *rule.Context, call *ast.Node) bool {
	return arrayInterfaces[standardInterface(context, call)]
}

// isStandardCallback is isStandardCallback of repeated.ts.
func isStandardCallback(context *rule.Context, call *ast.Node) bool {
	callee := call.Expression()
	method := ""
	hasMethod := false
	if callee.Kind == ast.KindPropertyAccessExpression {
		method, hasMethod = callee.Name().Text(), true
	}
	if callee.Kind == ast.KindElementAccessExpression {
		if argument := callee.AsElementAccessExpression().ArgumentExpression; ast.IsStringLiteralLike(argument) {
			method, hasMethod = argument.Text(), true
		}
	}
	if !hasMethod || !arrayCallbacks[method] {
		return false
	}
	// Method names alone would also match custom APIs that store the callback for later.
	owner := standardInterface(context, call)
	if owner == "" {
		return false
	}
	return arrayInterfaces[owner] || (method == "forEach" && keyedInterfaces[owner])
}

// boundedLiteralSize is boundedLiteralSize of repeated.ts: the element count of an array literal of at most one
// element, and false for anything else.
func boundedLiteralSize(expression *ast.Node) (int, bool) {
	collection := skipOuterExpressions(expression)
	if collection.Kind != ast.KindArrayLiteralExpression {
		return 0, false
	}
	elements := collection.AsArrayLiteralExpression().Elements.Nodes
	if len(elements) > 1 {
		return 0, false
	}
	for _, element := range elements {
		if element.Kind == ast.KindSpreadElement {
			return 0, false
		}
	}
	return len(elements), true
}

// outermostExpression is outermostExpression of lib/shared/analysis/ast-semantics.ts.
func outermostExpression(expression *ast.Node) *ast.Node {
	for expression.Parent != nil && ast.IsOuterExpression(expression.Parent, ast.OEKAll) && expression.Parent.Expression() == expression {
		expression = expression.Parent
	}
	return expression
}

// computeRepeatOwner is computeRepeatOwner of repeated.ts.
func computeRepeatOwner(context *rule.Context, node *ast.Node) *ast.Node {
	child := node
	for parent := node.Parent; parent != nil; child, parent = parent, parent.Parent {
		switch {
		case parent.Kind == ast.KindForOfStatement || parent.Kind == ast.KindForInStatement:
			loop := parent.AsForInOrOfStatement()
			// Destructuring defaults on the left are evaluated for each binding.
			if child == loop.Expression {
				continue
			}
			if parent.Kind == ast.KindForOfStatement {
				if size, ok := boundedLiteralSize(loop.Expression); ok {
					if size == 0 {
						return nil
					}
					if size == 1 {
						continue
					}
				}
			}
			return parent
		case parent.Kind == ast.KindForStatement:
			if child != parent.AsForStatement().Initializer {
				return parent
			}
		case parent.Kind == ast.KindWhileStatement || parent.Kind == ast.KindDoStatement:
			return parent
		case ast.IsFunctionLike(parent):
			if (parent.Kind != ast.KindFunctionExpression && parent.Kind != ast.KindArrowFunction) || parent.BodyData().AsteriskToken != nil {
				return nil
			}
			expression := outermostExpression(parent)
			call := expression.Parent
			if call.Kind != ast.KindCallExpression {
				return nil
			}
			if call.Expression() == expression {
				continue
			}
			arguments := tsx.Arguments(call)
			if len(arguments) == 0 || arguments[0] != expression || !isStandardCallback(context, call) {
				return nil
			}
			callee := call.Expression()
			if callee.Kind != ast.KindPropertyAccessExpression && callee.Kind != ast.KindElementAccessExpression {
				return nil
			}
			if size, ok := boundedLiteralSize(callee.Expression()); ok {
				if size == 0 {
					return nil
				}
				if size == 1 {
					continue
				}
			}
			return parent
		case parent.Kind == ast.KindPropertyDeclaration && child == parent.AsPropertyDeclaration().Initializer:
			// Instance fields run on construction, potentially long after the surrounding loop.
			if ast.GetCombinedModifierFlags(parent)&ast.ModifierFlagsStatic == 0 {
				return nil
			}
		}
	}
	return nil
}

// findRepeatOwner is findRepeatOwner of repeated.ts: the loop or callback that runs the node repeatedly, or nil.
func findRepeatOwner(context *rule.Context, node *ast.Node) *ast.Node {
	caches := repeatCachesOf(context)
	if cached, ok := caches.repeatOwners[node]; ok {
		return cached
	}
	owner := computeRepeatOwner(context, node)
	caches.repeatOwners[node] = owner
	return owner
}
