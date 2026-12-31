package injectionrequestforgery

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The Knex methods that compare a column with a value: `where(column, value)`, `whereIn(column, values)` and
// `where(column, operator, value)`. The `Raw` forms take SQL text and the `Column` forms only column names.
var knexComparison = jsre.MustCompile(`^(?:and|or)?(?:where|having)(?!.*(?:Raw|Column)$)`, "i")

// `??` and `:name:` fill in an identifier rather than a value.
var knexIdentifierBinding = jsre.MustCompile(`\?\?|:\w+:`, "")

var knexRowMethods = stringSet([]string{"insert", "update", "merge", "upsert"})
var knexCountMethods = stringSet([]string{"limit", "offset"})
var knexStepMethods = stringSet([]string{"increment", "decrement"})

// isKnexConnection is true for `knex({ client: 'pg' })`, `require('knex')(...)` and a member such as `this.knex`, on
// which each call starts a new query.
func isKnexConnection(expression *ast.Node, context *model.SecurityRuleContext) bool {
	value := skipOuterExpressions(expression)
	if ast.IsPropertyAccessExpression(value) {
		return isKnexInstance(value, context)
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	callee := skipOuterExpressions(value.Expression())
	if ast.IsCallExpression(callee) {
		return ast.IsIdentifier(callee.Expression()) && callee.Expression().Text() == "require"
	}
	imported := securitybindings.ImportedFrom(callee, context.Checker)
	return imported != nil && imported.Module == "knex"
}

// knexTextArguments are the arguments of one call of a Knex chain that name a column or a table, or are SQL text. The
// values the call binds are left out: Knex escapes them when `toQuery()` writes them into the text.
func knexTextArguments(call *ast.Node, context *model.SecurityRuleContext, resolving map[*ast.Node]bool) []*ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	method := injection.MethodName(call)
	reader := knexArgumentReader{context: context, resolving: resolving}
	bound := func(index int) bool { return false }
	switch {
	case knexComparison.Test(method):
		bound = func(index int) bool { return index > 0 && index == len(arguments)-1 }
		if len(arguments) == 1 {
			reader.readRow(arguments[0])
			return reader.text
		}
	case knexRowMethods[method]:
		reader.readRow(arguments[0])
		// `update(column, value)`; after an object the second argument lists the returned columns.
		isColumnUpdate := method == "update" && context.Checker.GetTypeAtLocation(arguments[0]).Flags()&checker.TypeFlagsStringLike != 0
		for index, argument := range arguments[1:] {
			reader.read(argument, isColumnUpdate && index == 0)
		}
		return reader.text
	case knexCountMethods[method]:
		bound = func(index int) bool { return index == 0 }
	case knexStepMethods[method]:
		bound = func(index int) bool { return index == 1 }
	case strings.HasSuffix(strings.ToLower(method), "raw"):
		template := skipOuterExpressions(arguments[0])
		bindsOnlyValues := !ast.IsStringLiteralLike(template) || !knexIdentifierBinding.Test(template.Text())
		bound = func(index int) bool { return index > 0 && bindsOnlyValues }
	}
	for index, argument := range arguments {
		reader.read(argument, bound(index))
	}
	return reader.text
}

// knexArgumentReader gathers the text one call takes.
type knexArgumentReader struct {
	context   *model.SecurityRuleContext
	resolving map[*ast.Node]bool
	text      []*ast.Node
}

// read adds the text in an argument. A nested builder or `knex.raw(...)` keeps its own text wherever it stands.
func (reader *knexArgumentReader) read(argument *ast.Node, bound bool) {
	value := skipOuterExpressions(argument)
	switch {
	case ast.IsArrayLiteralExpression(value):
		for _, element := range value.Elements() {
			reader.read(element, bound)
		}
		return
	case ast.IsObjectLiteralExpression(value):
		reader.readProperties(value, bound)
		return
	case ast.IsConditionalExpression(value):
		reader.read(value.AsConditionalExpression().WhenTrue, bound)
		reader.read(value.AsConditionalExpression().WhenFalse, bound)
		return
	case ast.IsArrowFunction(value) || ast.IsFunctionExpression(value):
		reader.readCallback(value)
		return
	}
	if nested := computeKnexBuilderEvidence(value, reader.context, reader.resolving); nested != nil {
		reader.text = append(reader.text, nested.arguments...)
		return
	}
	if !bound {
		reader.text = append(reader.text, argument)
	}
}

// readRow adds the text of `{ column: value }` rows: the values are bound, a computed column name is not.
func (reader *knexArgumentReader) readRow(argument *ast.Node) {
	value := skipOuterExpressions(argument)
	if ast.IsIdentifier(value) {
		if row := unchangedLiteral(value, reader.context.Checker); row != nil && !reader.resolving[row] {
			value = row
			reader.resolving[row] = true
			defer delete(reader.resolving, row)
		}
	}
	switch {
	case ast.IsArrayLiteralExpression(value):
		for _, row := range value.Elements() {
			reader.readRow(row)
		}
	case ast.IsObjectLiteralExpression(value):
		reader.readProperties(value, true)
	default:
		reader.read(argument, false)
	}
}

func (reader *knexArgumentReader) readProperties(object *ast.Node, bound bool) {
	for _, property := range object.Properties() {
		if ast.IsSpreadAssignment(property) {
			// The keys of the copied object are column names this call does not show.
			reader.readRow(property.Expression())
			continue
		}
		if name := property.Name(); name != nil && ast.IsComputedPropertyName(name) {
			reader.text = append(reader.text, tsx.Unreparse(name.Expression()))
		}
		if ast.IsPropertyAssignment(property) {
			reader.read(tsx.Unreparse(property.Initializer()), bound)
		} else if ast.IsShorthandPropertyAssignment(property) && !bound {
			reader.text = append(reader.text, property.Name())
		}
	}
}

// readCallback adds the text of the calls a grouping callback makes on its builder, as in
// `where((inner) => inner.where('id', id))` and `where(function () { this.where('id', id) })`.
func (reader *knexArgumentReader) readCallback(callback *ast.Node) {
	var builder *ast.Symbol
	if parameters := tsx.Parameters(callback); len(parameters) > 0 && ast.IsIdentifier(parameters[0].Name()) {
		builder = reader.context.Checker.GetSymbolAtLocation(parameters[0].Name())
	}
	tsx.ForEachDescendant(callback.Body(), func(node *ast.Node) { reader.readBuilderCall(node, builder) })
}

func (reader *knexArgumentReader) readBuilderCall(node *ast.Node, builder *ast.Symbol) {
	if !ast.IsCallExpression(node) {
		return
	}
	start := node
	for ast.IsCallExpression(start) || ast.IsPropertyAccessExpression(start) {
		start = skipOuterExpressions(start.Expression())
	}
	isBuilder := start.Kind == ast.KindThisKeyword ||
		(builder != nil && ast.IsIdentifier(start) && reader.context.Checker.GetSymbolAtLocation(start) == builder)
	if isBuilder {
		reader.text = append(reader.text, knexTextArguments(node, reader.context, reader.resolving)...)
	}
}

// unchangedLiteral is the object or array a const holds, when nothing writes to it afterwards.
func unchangedLiteral(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration.Initializer() == nil || !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return nil
	}
	literal := skipOuterExpressions(declaration.Initializer())
	if !ast.IsObjectLiteralExpression(literal) && !ast.IsArrayLiteralExpression(literal) {
		return nil
	}
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	if scope == nil || taintpath.IsReassigned(scope, symbol, typeChecker, true, nil) {
		return nil
	}
	return literal
}

// hasFixedType is true for literals and constants, whose type is the value itself, and for numbers.
func hasFixedType(typ *checker.Type) bool {
	if typ.IsUnion() {
		return !slices.ContainsFunc(typ.Types(), func(member *checker.Type) bool { return !hasFixedType(member) })
	}
	return typ.Flags()&(checker.TypeFlagsStringLiteral|checker.TypeFlagsNumberLike|checker.TypeFlagsBooleanLike|
		checker.TypeFlagsNull|checker.TypeFlagsUndefined) != 0
}

// isRawFragment is true for the SQL text of `whereRaw(text)` and `knex.raw(text)`, which Knex copies as it is. Knex
// quotes every other argument as a name.
func isRawFragment(argument *ast.Node) bool {
	value := argument
	parent := tsx.Parent(value)
	for parent != nil && !ast.IsCallExpression(parent) {
		if !ast.IsConditionalExpression(parent) && skipOuterExpressions(parent) == parent {
			return false
		}
		value, parent = parent, tsx.Parent(parent)
	}
	if parent == nil {
		return false
	}
	arguments := tsx.Arguments(parent)
	return len(arguments) > 0 && skipOuterExpressions(arguments[0]) == skipOuterExpressions(value) &&
		strings.HasSuffix(strings.ToLower(injection.MethodName(parent)), "raw")
}

// KnexFillsEveryValue is true for `builder.toQuery()` text that no request value names a table or column in, and whose
// raw fragments are all fixed: Knex escaped the rest. Inside a quoted string that escaping ends the string instead.
func KnexFillsEveryValue(part *ast.Node, call *ast.Node, context *model.SecurityRuleContext) bool {
	builder := inlinedBuilder(part, context)
	if builder == nil || !builder.everyValueKnex || isInsideQuotedText(part, context.Checker) {
		return false
	}
	return !slices.ContainsFunc(builder.arguments, func(argument *ast.Node) bool {
		if context.Taint.Trace(argument, model.SinkKindSQL, nil) != nil {
			return true
		}
		if !isRawFragment(argument) || hasFixedType(context.Checker.GetTypeAtLocation(argument)) {
			return false
		}
		unresolved, assembled := injection.UnresolvedParts(argument, call, placeholderContextOf(context), 0)
		return !assembled || len(unresolved) > 0
	})
}

func argumentTrace(call *ast.Node, context *model.SecurityRuleContext) *model.Trace {
	for _, argument := range tsx.Arguments(call) {
		if trace := context.Taint.Trace(argument, model.SinkKindSQL, nil); trace != nil {
			return trace
		}
	}
	return nil
}

// chainArgumentTrace follows every argument of the chain that ends in `part`, bound values included.
func chainArgumentTrace(part *ast.Node, context *model.SecurityRuleContext) *model.Trace {
	node := skipOuterExpressions(part)
	if ast.IsIdentifier(node) {
		node = skipOuterExpressions(sharedmisc.ConstInitializer(node, context.Checker))
	}
	for node != nil && (ast.IsCallExpression(node) || ast.IsPropertyAccessExpression(node)) {
		if ast.IsCallExpression(node) {
			if trace := argumentTrace(node, context); trace != nil {
				return trace
			}
		}
		node = skipOuterExpressions(node.Expression())
	}
	return nil
}

func isInsideQuotedText(part *ast.Node, typeChecker *checker.Checker) bool {
	text := part
	for {
		parent := tsx.Parent(text)
		isText := ast.IsTemplateSpan(parent) || ast.IsTemplateExpression(parent) || ast.IsParenthesizedExpression(parent) ||
			(ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken)
		if !isText {
			break
		}
		text = parent
	}
	return text != part && seccore.IsInsideSingleQuotes(text, skipOuterExpressions(part), typeChecker)
}
