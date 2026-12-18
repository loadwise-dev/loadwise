package membership

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/callsyntax"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var arrayCallbacks = map[string]bool{
	"every": true, "filter": true, "find": true, "findIndex": true, "findLast": true, "findLastIndex": true,
	"flatMap": true, "forEach": true, "map": true, "reduce": true, "reduceRight": true, "some": true,
	"sort": true, "toSorted": true,
}
var arrayInterfaces = map[string]bool{"Array": true, "ReadonlyArray": true}
var keyedInterfaces = map[string]bool{"Map": true, "ReadonlyMap": true, "Set": true, "ReadonlySet": true}

// standardInterfaceCache is `standardInterfaceCache`; "" stands for the cached null.
var standardInterfaceCache = rule.NewKey[map[*ast.Node]string]("membership.standard-interface")

// repeatOwnerCache is `repeatOwnerCache`; nil stands for the cached null.
var repeatOwnerCache = rule.NewKey[map[*ast.Node]*ast.Node]("membership.repeat-owner")

// standardInterface is standardInterface; "" stands for undefined.
func standardInterface(context *rule.Context, call *ast.Node) string {
	byCall := standardInterfaceCache.InProgram(context.Program, func() map[*ast.Node]string { return map[*ast.Node]string{} })
	if cached, ok := byCall[call]; ok {
		return cached
	}
	result := ""
	if signature := context.Checker.GetResolvedSignature(call); signature != nil {
		declaration := signature.Declaration()
		if declaration != nil && isDefaultLibrary(context, declaration) {
			if owner := declaration.Parent; owner.Kind == ast.KindInterfaceDeclaration {
				result = owner.Name().Text()
			}
		}
	}
	byCall[call] = result
	return result
}

// isStandardArrayCall is isStandardArrayCall.
func isStandardArrayCall(context *rule.Context, call *ast.Node) bool {
	return arrayInterfaces[standardInterface(context, call)]
}

// isStandardCallback is isStandardCallback.
func isStandardCallback(context *rule.Context, call *ast.Node) bool {
	callee := call.Expression()
	method := ""
	hasMethod := false
	if callee.Kind == ast.KindPropertyAccessExpression {
		method, hasMethod = callee.Name().Text(), true
	}
	if callee.Kind == ast.KindElementAccessExpression && ast.IsStringLiteralLike(callee.AsElementAccessExpression().ArgumentExpression) {
		method, hasMethod = callee.AsElementAccessExpression().ArgumentExpression.Text(), true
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

// boundedLiteralSize is boundedLiteralSize; the second result is false where TypeScript returns undefined.
func boundedLiteralSize(expression *ast.Node) (int, bool) {
	collection := callsyntax.SkipOuterExpressions(expression)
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

// computeRepeatOwner is computeRepeatOwner: the nearest ancestor that runs its body repeatedly, or nil.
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
				if size, bounded := boundedLiteralSize(loop.Expression); bounded {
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
			if size, bounded := boundedLiteralSize(callee.Expression()); bounded {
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

// findRepeatOwner is findRepeatOwner.
func findRepeatOwner(context *rule.Context, node *ast.Node) *ast.Node {
	byNode := repeatOwnerCache.InProgram(context.Program, func() map[*ast.Node]*ast.Node { return map[*ast.Node]*ast.Node{} })
	if cached, ok := byNode[node]; ok {
		return cached
	}
	owner := computeRepeatOwner(context, node)
	byNode[node] = owner
	return owner
}

// isRepeated is isRepeated.
// TODO(H-perf-collections): shared with reportcontext
func isRepeated(context *rule.Context, node *ast.Node) bool {
	return findRepeatOwner(context, node) != nil
}
