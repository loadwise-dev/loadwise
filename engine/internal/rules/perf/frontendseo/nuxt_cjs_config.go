// Port of lib/performance/frontend/seo/nuxt-cjs-config.ts.
package frontendseo

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// c12 evaluates the assignments in order, so a later write decides the effective
// value of the properties the CommonJS object literal declared.
func unwrapConfigExpression(expression *ast.Node) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	if value != nil && ast.IsCallExpression(value) {
		callee := sharedmisc.UnwrapExpression(value.Expression())
		arguments := tsx.Arguments(value)
		if callee == nil || !ast.IsIdentifier(callee) || callee.Text() != "defineNuxtConfig" || len(arguments) == 0 {
			return nil
		}
		value = sharedmisc.UnwrapExpression(arguments[0])
	}
	if value != nil && ast.IsObjectLiteralExpression(value) {
		return value
	}
	return nil
}

type cjsMutation struct {
	target, key string
	depth       int
}

func cjsRootMutationKey(left *ast.Node, exportsLinked bool) *cjsMutation {
	var chain []string
	cursor := left
	for cursor != nil {
		if ast.IsPropertyAccessExpression(cursor) {
			chain = append(chain, cursor.Name().Text())
		} else if ast.IsElementAccessExpression(cursor) {
			argument := sharedmisc.UnwrapExpression(cursor.AsElementAccessExpression().ArgumentExpression)
			key := "*"
			if argument != nil && ast.IsStringLiteralLike(argument) {
				key = argument.Text()
			}
			chain = append(chain, key)
		} else {
			break
		}
		cursor = sharedmisc.UnwrapExpression(cursor.Expression())
	}
	if cursor == nil || !ast.IsIdentifier(cursor) || len(chain) == 0 {
		return nil
	}
	slices.Reverse(chain)
	if cursor.Text() == "module" && chain[0] == "exports" {
		if len(chain) < 2 {
			return nil
		}
		return &cjsMutation{"module.exports", chain[1], len(chain) - 2}
	}
	if exportsLinked && cursor.Text() == "exports" {
		if chain[0] == "default" {
			if len(chain) < 2 {
				return nil
			}
			return &cjsMutation{"exports.default", chain[1], len(chain) - 2}
		}
		return &cjsMutation{"exports", chain[0], len(chain) - 1}
	}
	return nil
}

func recordsExportMutation(mutation *cjsMutation, fromExportsDefault bool) bool {
	if fromExportsDefault {
		return mutation.target == "exports.default"
	}
	return mutation.target == "module.exports" || mutation.target == "exports"
}

// A literal that c12 assigns as-is, so a later write replaces the property with a known value.
func assignedLiteral(expression *ast.Node) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil {
		return nil
	}
	if ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) {
		return value
	}
	switch value.Kind {
	case ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword:
		return value
	}
	return nil
}

// A later write replaces the property value, so only the newest depth-0 literal can still be resolved.
func recordRootMutation(mutation *cjsMutation, right *ast.Node, mutated map[string]bool, finalLiterals map[string]*ast.Node) {
	mutated[mutation.key] = true
	if mutation.key == "*" {
		clear(finalLiterals)
		return
	}
	if mutation.depth == 0 {
		if literal := assignedLiteral(right); literal != nil {
			finalLiterals[mutation.key] = literal
			return
		}
	}
	delete(finalLiterals, mutation.key)
}

func staticMemberName(expression *ast.Node) (*ast.Node, string) {
	if ast.IsPropertyAccessExpression(expression) {
		return tsx.Unreparse(expression.Expression()), expression.Name().Text()
	}
	if ast.IsElementAccessExpression(expression) {
		argument := sharedmisc.UnwrapExpression(expression.AsElementAccessExpression().ArgumentExpression)
		if argument != nil && ast.IsStringLiteralLike(argument) {
			return tsx.Unreparse(expression.Expression()), argument.Text()
		}
	}
	return nil, ""
}

func isObjectAssignCall(expression *ast.Node) *ast.Node {
	if !ast.IsCallExpression(expression) {
		return nil
	}
	callee := sharedmisc.UnwrapExpression(expression.Expression())
	if callee == nil || !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "assign" {
		return nil
	}
	owner := sharedmisc.UnwrapExpression(callee.Expression())
	if owner == nil || !ast.IsIdentifier(owner) || owner.Text() != "Object" {
		return nil
	}
	arguments := tsx.Arguments(expression)
	if len(arguments) == 0 {
		return nil
	}
	return sharedmisc.UnwrapExpression(arguments[0])
}

func isExportTarget(target *ast.Node, effectiveFromExportsDefault, exportsLinkedToModuleExports bool) bool {
	receiver, name := staticMemberName(target)
	if receiver != nil {
		owner := sharedmisc.UnwrapExpression(receiver)
		if owner == nil || !ast.IsIdentifier(owner) {
			return false
		}
		if owner.Text() == "module" && name == "exports" {
			return !effectiveFromExportsDefault
		}
		if exportsLinkedToModuleExports && owner.Text() == "exports" && name == "default" {
			return effectiveFromExportsDefault
		}
		return false
	}
	return !effectiveFromExportsDefault && exportsLinkedToModuleExports && ast.IsIdentifier(target) && target.Text() == "exports"
}

type cjsScanState struct {
	effective                                                 *ast.Node
	effectiveFromExportsDefault, exportsLinkedToModuleExports bool
	mutated                                                   map[string]bool
	finalLiterals                                             map[string]*ast.Node
}

func resetEffectiveExport(state *cjsScanState, expression *ast.Node, fromExportsDefault, keepLinked bool) {
	state.effective = unwrapConfigExpression(expression)
	state.effectiveFromExportsDefault = fromExportsDefault
	state.exportsLinkedToModuleExports = keepLinked
	state.mutated = make(map[string]bool)
	state.finalLiterals = make(map[string]*ast.Node)
}

func exportReplacementKind(left *ast.Node) string {
	receiver, name := staticMemberName(left)
	owner := sharedmisc.UnwrapExpression(receiver)
	if owner == nil || !ast.IsIdentifier(owner) {
		return ""
	}
	if owner.Text() == "module" && name == "exports" {
		return "module.exports"
	}
	if owner.Text() == "exports" && name == "default" {
		return "exports.default"
	}
	return ""
}

func processCjsExpressionStatement(expr *ast.Node, state *cjsScanState) {
	assign := isObjectAssignCall(expr)
	if assign != nil && state.effective != nil && isExportTarget(assign, state.effectiveFromExportsDefault, state.exportsLinkedToModuleExports) {
		state.mutated["*"] = true
		clear(state.finalLiterals)
		return
	}
	if !ast.IsBinaryExpression(expr) {
		return
	}
	binary := expr.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	if !ast.IsAssignmentOperator(operator) {
		return
	}
	left := sharedmisc.UnwrapExpression(binary.Left)
	if left == nil {
		return
	}
	var right *ast.Node
	if operator == ast.KindEqualsToken {
		right = tsx.Unreparse(binary.Right)
		replacement := exportReplacementKind(left)
		if replacement == "module.exports" {
			resetEffectiveExport(state, right, false, false)
			return
		}
		if replacement == "exports.default" && state.exportsLinkedToModuleExports {
			resetEffectiveExport(state, right, true, state.exportsLinkedToModuleExports)
			return
		}
	}
	if state.effective == nil {
		return
	}
	mutation := cjsRootMutationKey(left, state.exportsLinkedToModuleExports)
	if mutation != nil && recordsExportMutation(mutation, state.effectiveFromExportsDefault) {
		recordRootMutation(mutation, right, state.mutated, state.finalLiterals)
	}
}

func commonJsConfigObject(sourceFile *ast.SourceFile) cjsScanState {
	state := cjsScanState{exportsLinkedToModuleExports: true}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsExportAssignment(statement) && statement.AsExportAssignment().IsExportEquals {
			resetEffectiveExport(&state, tsx.Unreparse(statement.Expression()), false, false)
			continue
		}
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		expr := sharedmisc.UnwrapExpression(statement.Expression())
		if expr != nil {
			processCjsExpressionStatement(expr, &state)
		}
	}
	return state
}
