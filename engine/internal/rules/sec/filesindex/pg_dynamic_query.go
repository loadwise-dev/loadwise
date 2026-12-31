package filesindex

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/injectionrequestforgery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taint"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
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

func reachesRequest(part *ast.Node, context *model.SecurityRuleContext) bool {
	return context.Taint.Trace(part, model.SinkKindSQL, nil) != nil
}

// unresolvedQueryParts are the runtime parts of the text that are neither fixed, a number, an escaped identifier, nor
// a query whose values Knex escaped; ok is false when the text is not assembled in this function.
func unresolvedQueryParts(query *ast.Node, call *ast.Node, context *model.SecurityRuleContext) (parts []*ast.Node, ok bool) {
	parts, ok = injection.UnresolvedParts(query, call, injection.PlaceholderContext{
		Checker:        context.Checker,
		LibraryCall:    context.LibraryCall,
		WholeText:      true,
		ReachesRequest: func(part *ast.Node) bool { return reachesRequest(part, context) },
	}, 0)
	return slices.DeleteFunc(parts, func(part *ast.Node) bool {
		return injectionrequestforgery.KnexFillsEveryValue(part, call, context)
	}), ok
}

// isProvenWhereBuilt is true for a fragment this function builds only from proven parts. A declared type such as
// `sort: 'asc' | 'desc'` or `id: number` proves nothing about a value that comes from elsewhere.
func isProvenWhereBuilt(operand *ast.Node, query *ast.Node, call *ast.Node, context *model.SecurityRuleContext) bool {
	if injectionrequestforgery.KnexFillsEveryValue(operand, call, context) {
		return true
	}
	fragment := operand
	if seccore.IsInsideSingleQuotes(query, ast.SkipOuterExpressions(operand, ast.OEKAll), context.Checker) {
		// The fragment alone does not show that it stands inside a string, where an escaped identifier is not safe.
		fragment = query
	}
	if _, builtHere := injection.UnresolvedParts(operand, call, injection.PlaceholderContext{Checker: context.Checker, WholeText: true}, 0); !builtHere {
		return false
	}
	unresolved, assembled := unresolvedQueryParts(fragment, call, context)
	return assembled && len(unresolved) == 0
}

// isOverwritten is true when a variable takes a new text that does not extend its old one, as in `sql = 'SELECT 1'`:
// the runtime part may no longer be in the text that runs.
func isOverwritten(text *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(text)
	if !ast.IsIdentifier(text) || symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	scope := tsx.FindAncestor(symbol.ValueDeclaration, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
	var mentions func(node *ast.Node) bool
	mentions = func(node *ast.Node) bool {
		return ast.IsIdentifier(node) && typeChecker.GetSymbolAtLocation(node) == symbol || tsx.ForEachChildUntil(node, mentions)
	}
	return slices.ContainsFunc(taint.AssignmentsTo(symbol.ValueDeclaration, scope, typeChecker), func(assignment *ast.Node) bool {
		binary := assignment.AsBinaryExpression()
		return binary.OperatorToken.Kind == ast.KindEqualsToken && !mentions(binary.Right)
	})
}

func check(call *ast.Node, context *model.SecurityRuleContext) {
	if coreresource.QueryMethod(call) == nil {
		return
	}
	argument := ast.SkipOuterExpressions(tsx.Arguments(call)[0], ast.OEKAll)
	first := localQueryText(argument, context)
	if first == nil {
		// A text variable that is written again: UnresolvedParts reads every value it can hold.
		first = argument
	}
	text := coreresource.TextArgument(first)
	if text == nil {
		return
	}
	query := localQueryText(text, context)
	if query == nil {
		query = text
	}
	concatenation := ast.IsBinaryExpression(query) && query.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken
	isSingleExpression := ast.IsTemplateExpression(query) || concatenation
	if !isSingleExpression && !ast.IsIdentifier(query) && !ast.IsCallExpression(query) && !ast.IsConditionalExpression(query) {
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
	contextualReason := ""
	if isSingleExpression {
		isProven := func(operand *ast.Node) bool {
			if isBoundPlaceholderFragment(operand, call, context) {
				return hasSeparateValues(call, first)
			}
			return isProvenWhereBuilt(operand, query, call, context)
		}
		if seccore.AllRuntimePartsValidated(query, call, context.Checker, isProven) {
			return
		}
	} else {
		unresolved, assembled := unresolvedQueryParts(query, call, context)
		if !assembled || len(unresolved) == 0 {
			return
		}
		if !slices.ContainsFunc(unresolved, func(part *ast.Node) bool { return reachesRequest(part, context) }) {
			if isOverwritten(query, context.Checker) {
				return
			}
			contextualReason = injection.UntracedTextReason
		}
	}
	reported := argument
	if ast.IsObjectLiteralExpression(argument) && text != nil {
		reported = text
	}
	context.Report(
		reported,
		"pg-dynamic-query-text",
		"A runtime value is concatenated into SQL text, which defeats parameter binding and the plan cache and allows injection. Pass data as `$1` placeholders with a values array; pick dynamic identifiers from a fixed allowlist.",
		contextualReason,
		nil,
	)
}

// Namespace holds the pg dynamic query checks, for CallExpression nodes.
var Namespace = model.SecurityCheckModule{Checks: callExpressionChecks(check)}

// callExpressionChecks is `{ CallExpression: [check] }`.
func callExpressionChecks(callCheck model.SecurityCheck) *jskit.Map[string, []model.SecurityCheck] {
	checks := jskit.NewMap[string, []model.SecurityCheck]()
	checks.Set("CallExpression", []model.SecurityCheck{callCheck})
	return checks
}
