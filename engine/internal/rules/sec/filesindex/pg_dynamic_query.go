// Port of lib/security/pg-dynamic-query.ts.
package filesindex

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/rel/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/injection"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/seccore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// `pg-dynamic-query-text`: node-postgres query text assembled from a runtime value that is neither
// a constant fragment nor an identifier validated against an allowlist or a closed regex. Needs
// resolved pg types.

func hasSeparateValues(call *ast.Node, first *ast.Node) bool {
	if len(tsx.Arguments(call)) >= 2 {
		return true
	}
	if !ast.IsObjectLiteralExpression(first) {
		return false
	}
	for _, property := range first.Properties() {
		if (ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property)) &&
			ast.IsIdentifier(property.Name()) &&
			property.Name().Text() == "values" {
			return true
		}
	}
	return false
}

func isBoundPlaceholderFragment(operand *ast.Node, call *ast.Node, context *model.SecurityRuleContext) bool {
	placeholderContext := injection.PlaceholderContext{Checker: context.Checker}
	if injection.IsPlaceholderList(operand, call, placeholderContext) {
		return true
	}
	value := ast.SkipOuterExpressions(operand, ast.OEKAll)
	if !ast.IsIdentifier(value) {
		return false
	}
	var declaration *ast.Node
	if symbol := context.Checker.GetSymbolAtLocation(value); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	return declaration != nil &&
		ast.IsVariableDeclaration(declaration) &&
		coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) &&
		declaration.Initializer() != nil &&
		injection.IsPlaceholderList(declaration.Initializer(), call, placeholderContext)
}

// localQueryText returns nil where the TypeScript returns undefined.
func localQueryText(argument *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if !ast.IsIdentifier(argument) {
		return argument
	}
	symbol := sharedmisc.SymbolOf(argument, context.Checker)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if symbol == nil ||
		declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		declaration.Initializer() == nil ||
		declaration.End() > argument.Pos() ||
		!ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	initializer := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	options := ast.IsObjectLiteralExpression(initializer)
	if options || !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool {
			return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
		})
		if !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst|ast.NodeFlagsLet) ||
			scope == nil ||
			taintpath.IsReassigned(scope, symbol, context.Checker, options, nil) {
			return nil
		}
	}
	return initializer
}

func check(call *ast.Node, context *model.SecurityRuleContext) {
	if coreresource.QueryMethod(call) == nil {
		return
	}
	argument := ast.SkipOuterExpressions(tsx.Arguments(call)[0], ast.OEKAll)
	first := localQueryText(argument, context)
	if first == nil {
		return
	}
	text := coreresource.TextArgument(first)
	var query *ast.Node
	if text != nil {
		query = localQueryText(text, context)
	}
	if query == nil {
		return
	}
	concatenation := ast.IsBinaryExpression(query) && query.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken
	if !ast.IsTemplateExpression(query) && !concatenation {
		return
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return
	}
	if !coreresource.UsesDriverQuery(call, tsx.Unreparse(callee.Expression()), coreresource.QueryTypes, context.Context) {
		return
	}
	if concatenation && context.Checker.GetTypeAtLocation(query).Flags()&checker.TypeFlagsStringLike == 0 {
		return
	}
	if requestnode.AnalyzeFragment(query, context.Checker) != nil {
		return
	}
	var extraSafe func(operand *ast.Node) bool
	if hasSeparateValues(call, first) {
		extraSafe = func(operand *ast.Node) bool {
			return isBoundPlaceholderFragment(operand, call, context)
		}
	}
	if seccore.AllRuntimePartsValidated(query, call, context.Checker, extraSafe) {
		return
	}
	reported := argument
	if ast.IsObjectLiteralExpression(argument) && text != nil {
		reported = text
	}
	context.Report(
		reported,
		"pg-dynamic-query-text",
		"A runtime value is concatenated into SQL text, which defeats parameter binding and the plan cache and allows injection. Pass data as `$1` placeholders with a values array; pick dynamic identifiers from a fixed allowlist.",
		"",
		nil,
	)
}

// Namespace is the `import * as` namespace of pg-dynamic-query.ts (its `checks` export: CallExpression).
var Namespace = model.SecurityCheckModule{Checks: callExpressionChecks(check)}

// callExpressionChecks is `{ CallExpression: [check] }`.
func callExpressionChecks(callCheck model.SecurityCheck) *jskit.Map[string, []model.SecurityCheck] {
	checks := jskit.NewMap[string, []model.SecurityCheck]()
	checks.Set("CallExpression", []model.SecurityCheck{callCheck})
	return checks
}
