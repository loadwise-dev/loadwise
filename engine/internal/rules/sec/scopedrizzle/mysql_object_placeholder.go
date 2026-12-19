// Port of lib/security/injection/mysql-object-placeholder.ts.
//
// `mysql-object-placeholder-injection`: request data that can arrive as an object bound to a `?`
// placeholder in `mysql` or `mysql2` `query()`. Their escaping expands an object into
// “ `key` = 'value' “ pairs, so `WHERE password = ?` given `{ "password": 1 }` compares a column
// with itself and matches every row.
package scopedrizzle

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/injection"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"

	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/injectionmysql"
)

const mysqlObjectPlaceholderRuleId = "mysql-object-placeholder-injection"
const valuePlaceholder = "?"
const maxInlineBindingDepth = 8

// Compiled once: `g` patterns carry no state here, the port reads every match with All and Replace.
var placeholderPattern = jsre.MustCompile(`\?\??`, "g")
var listMutators = setOf("copyWithin", "fill", "pop", "push", "reverse", "shift", "sort", "splice", "unshift")

// `SET ?` takes an object of columns on purpose; whether its keys are allowed is `mass-assignment`.
var objectPlaceholderContext = jsre.MustCompile(`\bSET\s*$`, "i")

// The driver fills placeholders inside quotes and comments too, so comments are only skipped when
// reading whether a placeholder follows `SET`.
var sqlComment = jsre.MustCompile(`\/\*[\s\S]*?\*\/|(?:--|#)[^\n]*`, "g")

func mysqlObjectPlaceholderMessage(label string) string {
	return "`" + label + "` is bound to a `?` placeholder and can be an object such as `{ \"password\": 1 }`, which the MySQL client expands into a `password = 1` comparison that changes what the query matches. Pass `String(value)`, or validate the body with a schema."
}

// propertyValue of mysql-object-placeholder.ts (pino-redaction.ts has its own). nil for undefined.
func mysqlObjectPlaceholderPropertyValue(literal *ast.Node, name string, options *coresyntaxast.EffectivePropertyOptions) *ast.Node {
	property, unknown := coresyntaxast.EffectiveProperty(literal, name, options, 0)
	if property == nil || unknown {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer())
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	return nil
}

// `createConnection({ stringifyObjects: true })` turns an object into a string instead of pairs. A
// spread after the flag or a later write to it can turn it off again, so neither is trusted.
func stringifiesObjects(created *ast.Node, context *model.SecurityRuleContext) bool {
	if !injection.IsMysqlFactory(created, context.LibraryCall) {
		return false
	}
	argument := argumentAt(tsx.Arguments(created), 0)
	var options *ast.Node
	if argument != nil {
		options = injection.LocalLiteral(argument, context)
	}
	key := "stringifyObjects"
	var flag *ast.Node
	if options != nil {
		flag = mysqlObjectPlaceholderPropertyValue(options, key, nil)
	}
	if options == nil || flag == nil || flag.Kind != ast.KindTrueKeyword {
		return false
	}
	named := ast.SkipOuterExpressions(argument, ast.OEKAll)
	return !ast.IsIdentifier(named) || !requestnode.MayWriteLimit(options, named, []string{key}, []string{key}, context.Checker)
}

// `execute()` sends a prepared statement, which binds an object as one value, so only `query()`
// expands objects.
func isMysqlQuery(call *ast.Node, context *model.SecurityRuleContext) bool {
	if injection.MethodName(call) != "query" {
		return false
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	var receiver *ast.Node
	if ast.IsPropertyAccessExpression(callee) {
		receiver = expressionOf(callee)
	}
	module := ""
	if library := context.LibraryCall(call); library != nil && library.Module != nil {
		module = *library.Module
	}
	recognised := injection.IsMysqlModule(module) ||
		injection.CreatedBy(receiver, func(created *ast.Node) bool { return injection.IsMysqlFactory(created, context.LibraryCall) }, context.Checker, 0)
	return recognised && !injection.CreatedBy(receiver, func(created *ast.Node) bool { return stringifiesObjects(created, context) }, context.Checker, 0)
}

// The text of a literal, or of a `const` that holds one. ok is false for undefined.
func mysqlObjectPlaceholderLiteralText(node *ast.Node, context *model.SecurityRuleContext) (string, bool) {
	if node == nil {
		return "", false
	}
	value := ast.SkipOuterExpressions(node, ast.OEKAll)
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	var initializer *ast.Node
	if ast.IsIdentifier(value) {
		initializer = injection.InitializerOf(value, context.Checker)
	}
	if initializer == nil {
		return "", false
	}
	local := ast.SkipOuterExpressions(initializer, ast.OEKAll)
	if ast.IsStringLiteralLike(local) {
		return local.Text(), true
	}
	return "", false
}

func isCallback(node *ast.Node, context *model.SecurityRuleContext) bool {
	value := ast.SkipOuterExpressions(node, ast.OEKAll)
	if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		return true
	}
	return len(context.Checker.GetCallSignatures(context.Checker.GetTypeAtLocation(value))) > 0
}

func localDeclaration(value *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if !ast.IsIdentifier(value) {
		return nil
	}
	var symbol *ast.Symbol
	if parent := tsx.Parent(value); ast.IsShorthandPropertyAssignment(parent) {
		symbol = context.Checker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = context.Checker.GetSymbolAtLocation(value)
	}
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration != nil && ast.IsVariableDeclaration(declaration) {
		return declaration
	}
	return nil
}

func stableSpread(value *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	literal := injection.LocalLiteral(value, context)
	var declaration *ast.Node
	if literal != nil {
		declaration = localDeclaration(value, context)
	}
	if literal == nil || declaration == nil || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	precedesSpread := requestnode.OrderBeforeRequest(literal, value)
	reads := coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(declaration).AsNode(), context.Checker)
	if someOf(reads, func(use *ast.Node) bool { return use != value && precedesSpread(use) }) {
		return nil
	}
	return literal
}

// selectedValues: property is "" for undefined. nil is undefined.
func selectedValues(use *ast.Node, property string) *ast.Node {
	if property == "" {
		return use
	}
	access := tsx.Parent(use)
	if (!ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access)) || expressionOf(access) != use {
		return nil
	}
	name, hasName := coresyntaxast.StaticMemberName(access)
	if !hasName || name == property {
		return sharedmisc.OutermostExpression(access)
	}
	return nil
}

func mayChangeList(use *ast.Node) bool {
	parent := tsx.Parent(use)
	if (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) && expressionOf(parent) == use {
		target := sharedmisc.OutermostExpression(parent)
		if ast.IsAssignmentTarget(target) || ast.IsDeleteExpression(tsx.Parent(target)) {
			return true
		}
		name, hasName := coresyntaxast.StaticMemberName(parent)
		return ast.IsCallExpression(tsx.Parent(target)) &&
			expressionOf(tsx.Parent(target)) == target &&
			(!hasName || listMutators[name])
	}
	return ast.IsAssignmentTarget(use) ||
		ast.IsVariableDeclaration(parent) ||
		ast.IsPropertyAssignment(parent) ||
		(ast.IsCallExpression(parent) && expressionOf(parent) != use)
}

// listMayChange: property is "" for undefined.
func listMayChange(value *ast.Node, call *ast.Node, context *model.SecurityRuleContext, property string) bool {
	if value == nil {
		return false
	}
	reference := ast.SkipOuterExpressions(value, ast.OEKAll)
	declaration := localDeclaration(reference, context)
	var initializer *ast.Node
	if declaration != nil && declaration.Initializer() != nil {
		initializer = ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	}
	if declaration == nil || initializer == nil {
		return false
	}
	if property == "" && !ast.IsArrayLiteralExpression(initializer) {
		return false
	}
	precedesCall := requestnode.OrderBeforeRequest(initializer, call)
	return someOf(requestnode.BindingUses(declaration, context.Checker), func(use *ast.Node) bool {
		if use == reference || !precedesCall(use) {
			return false
		}
		selected := selectedValues(sharedmisc.OutermostExpression(use), property)
		return selected != nil && mayChangeList(selected)
	})
}

// `query(sql, values)`, `query({ sql, values })`, or `query({ sql }, values)`, where the positional
// values replace `options.values` unless the second argument is the callback. The SQL text and the
// options may be held in local `const`s.
func sqlAndValues(call *ast.Node, context *model.SecurityRuleContext) SqlAndValuesResult {
	arguments := tsx.Arguments(call)
	first := argumentAt(arguments, 0)
	second := argumentAt(arguments, 1)
	var options *ast.Node
	if first != nil {
		options = injection.LocalLiteral(first, context)
	}
	if options == nil {
		result := SqlAndValuesResult{}
		if sql, ok := mysqlObjectPlaceholderLiteralText(first, context); ok {
			result.Sql = &sql
		}
		if !listMayChange(second, call, context, "") {
			result.Values = second
		}
		return result
	}
	var positional *ast.Node
	if second != nil && !isCallback(second, context) {
		positional = second
	}
	reference := ast.SkipOuterExpressions(first, ast.OEKAll)
	keys := []string{"sql", "values"}
	if positional != nil {
		keys = []string{"sql"}
	}
	if ast.IsIdentifier(reference) && requestnode.MayWriteLimit(options, reference, keys, keys, context.Checker) {
		return SqlAndValuesResult{}
	}
	spreadOptions := &coresyntaxast.EffectivePropertyOptions{
		GuardSpreadGetters: true,
		ResolveSpread:      func(value *ast.Node) *ast.Node { return stableSpread(value, context) },
	}
	values := positional
	if values == nil {
		values = mysqlObjectPlaceholderPropertyValue(options, "values", spreadOptions)
	}
	changed := listMayChange(values, call, context, "") || (positional == nil && listMayChange(first, call, context, "values"))
	result := SqlAndValuesResult{}
	if sql, ok := mysqlObjectPlaceholderLiteralText(mysqlObjectPlaceholderPropertyValue(options, "sql", spreadOptions), context); ok {
		result.Sql = &sql
	}
	if !changed {
		result.Values = values
	}
	return result
}

// SqlAndValuesResult is the object literal sqlAndValues returns: `sql` is a string or undefined (nil), `values` an
// Expression or undefined (nil).
type SqlAndValuesResult struct {
	Sql    *string
	Values *ast.Node
}

// SqlAndValues is sqlAndValues of mysql-object-placeholder.ts. The call is a CallExpression.
func SqlAndValues(call *ast.Node, context *model.SecurityRuleContext) SqlAndValuesResult {
	return sqlAndValues(call, context)
}

// The array literal the values are, or that a local `const` holds.
func boundList(values *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := ast.SkipOuterExpressions(values, ast.OEKAll)
	if ast.IsArrayLiteralExpression(value) {
		return value
	}
	var initializer *ast.Node
	if ast.IsIdentifier(value) {
		initializer = injection.InitializerOf(value, context.Checker)
	}
	if initializer == nil {
		return nil
	}
	local := ast.SkipOuterExpressions(initializer, ast.OEKAll)
	if ast.IsArrayLiteralExpression(local) {
		return local
	}
	return nil
}

// BoundList is boundList of mysql-object-placeholder.ts: the array literal the values are, or that a local `const`
// holds; nil for undefined.
func BoundList(values *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	return boundList(values, context)
}

// Map positions through authored array spreads. An unknown spread makes later positions uncertain.
func listBindings(list *ast.Node, placeholderCount int) []*ast.Node {
	bound := make([]*ast.Node, placeholderCount)
	position := 0
	var appendElements func(array *ast.Node, depth int) bool
	appendElements = func(array *ast.Node, depth int) bool {
		for _, element := range array.Elements() {
			if position >= placeholderCount {
				return true
			}
			if !ast.IsSpreadElement(element) {
				if ast.IsOmittedExpression(element) {
					bound[position] = nil
				} else {
					bound[position] = element
				}
				position++
				continue
			}
			spread := ast.SkipOuterExpressions(element.Expression(), ast.OEKAll)
			if depth >= maxInlineBindingDepth || !ast.IsArrayLiteralExpression(spread) || !appendElements(spread, depth+1) {
				return false
			}
		}
		return true
	}
	appendElements(list, 0)
	return bound
}

// ListBindings is listBindings of mysql-object-placeholder.ts: the result holds placeholderCount entries, nil where
// TypeScript has undefined.
func ListBindings(list *ast.Node, placeholderCount int) []*ast.Node {
	return listBindings(list, placeholderCount)
}

// The values bound to each placeholder, in order. A single non-array value fills the only
// placeholder.
func boundValues(values *ast.Node, placeholderCount int, context *model.SecurityRuleContext) []*ast.Node {
	list := boundList(values, context)
	if list == nil {
		if placeholderCount == 1 {
			return []*ast.Node{values}
		}
		return []*ast.Node{}
	}
	return listBindings(list, placeholderCount)
}

// An object built here is a value the code chose, unless request keys are spread into it.
func builtObjectTrace(built *ast.Node, context *model.SecurityRuleContext) *model.Trace {
	for _, property := range built.Properties() {
		var trace *model.Trace
		if ast.IsSpreadAssignment(property) {
			trace = injectionmysql.WholeObjectTrace(tsx.Unreparse(property.Expression()), context)
		}
		if trace != nil {
			return trace
		}
	}
	return nil
}

func reportBound(value *ast.Node, context *model.SecurityRuleContext) {
	for _, leaf := range injectionmysql.ValueLeaves(value, context.Checker, 0) {
		// An array built here is a value the code chose.
		if ast.IsArrayLiteralExpression(leaf) {
			continue
		}
		var trace *model.Trace
		if ast.IsObjectLiteralExpression(leaf) {
			trace = builtObjectTrace(leaf, context)
		} else {
			trace = injectionmysql.ObjectValueTrace(leaf, context)
		}
		if trace != nil {
			injection.ReportTraced(context, value, mysqlObjectPlaceholderRuleId, mysqlObjectPlaceholderMessage(trace.Label), trace, nil)
			return
		}
	}
}

// `query('… = ? AND … = ?', req.body.values)`: the request supplies every bound value.
func reportRequestList(values *ast.Node, context *model.SecurityRuleContext) {
	if boundList(values, context) != nil {
		return
	}
	trace := injectionmysql.ObjectValueTrace(values, context)
	if trace != nil {
		injection.ReportTraced(context, values, mysqlObjectPlaceholderRuleId, mysqlObjectPlaceholderMessage(trace.Label), trace, nil)
	}
}

func mysqlObjectPlaceholderCheck(call *ast.Node, context *model.SecurityRuleContext) {
	if len(tsx.Arguments(call)) == 0 || !isMysqlQuery(call, context) {
		return
	}
	extracted := sqlAndValues(call, context)
	if extracted.Sql == nil || extracted.Values == nil {
		return
	}
	sql, values := *extracted.Sql, extracted.Values
	placeholders := placeholderPattern.All(sql)
	comparisons := []int{}
	for index, placeholder := range placeholders {
		if placeholder.Groups[0] == valuePlaceholder &&
			!objectPlaceholderContext.Test(sqlComment.Replace(sql[:placeholder.Index], func(match *jsre.Match) string { return "" })) {
			comparisons = append(comparisons, index)
		}
	}
	if len(placeholders) > 1 && len(comparisons) > 0 {
		reportRequestList(values, context)
	}
	bound := boundValues(values, len(placeholders), context)
	for _, index := range comparisons {
		if index < len(bound) && bound[index] != nil {
			reportBound(bound[index], context)
		}
	}
}

// MysqlObjectPlaceholderNamespace is the `import * as` namespace of mysql-object-placeholder.ts. The brief names it
// Namespace for eight files; one package cannot hold eight, so the file prefix is added.
var MysqlObjectPlaceholderNamespace = model.SecurityCheckModule{Checks: callExpressionChecks(mysqlObjectPlaceholderCheck)}
