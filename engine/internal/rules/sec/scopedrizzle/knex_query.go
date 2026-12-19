// Port of lib/security/scope/knex-query.ts.
package scopedrizzle

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var knexPackages = []string{"knex"}
var knexJoins = jsre.MustCompile(`Join$|^join(?:Raw)?$`, "")

// `'invoice'` or `'invoice as i'`: the table and its optional alias.
var tableReference = jsre.MustCompile(`^([a-z_]\w*(?:\.[a-z_]\w*)?)(?:\s+as\s+([a-z_$][\w$]*))?$`, "i")
var tableSteps = setOf("from", "table", "into", "fromRaw")

// step is Step of knex-query.ts.
type step struct {
	conditional bool
	name        string
	// call is a CallExpression.
	call *ast.Node
}

// tableTarget is TableTarget of knex-query.ts. hasAlias is false where the TypeScript alias is undefined.
type tableTarget struct {
	table            string
	alias            string
	hasAlias         bool
	requireQualifier bool
	unknownAlias     bool
	maybeOverridden  bool
}

// knexQuery is KnexQuery of knex-query.ts.
type knexQuery struct {
	tables []tableTarget
	steps  []step
	site   *ast.Node
}

func isKnexMethod(name *ast.Node, context *model.SecurityRuleContext) bool {
	return perfanalysis.DeclaredInPackage(context.FS(), name, context.Checker, knexPackages)
}

func isKnexInstance(node *ast.Node, context *model.SecurityRuleContext) bool {
	return perfanalysis.TypeFromPackage(context.Checker.GetTypeAtLocation(node), knexPackages, []string{"Knex", "Transaction"})
}

func collectAliases(object *ast.Node, aliases *jskit.Set[string]) int {
	unresolvedAliases := 0
	for _, property := range object.Properties() {
		if ast.IsSpreadAssignment(property) {
			spread := ast.SkipOuterExpressions(property.Expression(), ast.OEKAll)
			if ast.IsObjectLiteralExpression(spread) {
				unresolvedAliases += collectAliases(spread, aliases)
			} else {
				// An opaque spread can contribute multiple aliases.
				unresolvedAliases += 2
			}
			continue
		}
		name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !known {
			unresolvedAliases++
			continue
		}
		if name == "__proto__" && ast.IsPropertyAssignment(property) && !ast.IsComputedPropertyName(property.Name()) {
			continue
		}
		aliases.Add(name)
	}
	return unresolvedAliases
}

// tableReferenceText: ok is false for undefined.
func tableReferenceText(argument *ast.Node, context *model.SecurityRuleContext) (string, bool) {
	var value *ast.Node
	if argument != nil {
		value = ast.SkipOuterExpressions(argument, ast.OEKAll)
	}
	visited := map[*ast.Node]bool{}
	for value != nil && ast.IsIdentifier(value) && !visited[value] {
		visited[value] = true
		value = sharedmisc.ConstInitializer(value, context.Checker)
	}
	return stringValue(value)
}

// Knex accepts literal table references and object maps of aliases to tables. "" is undefined.
func tableOfAlias(property *ast.Node, context *model.SecurityRuleContext) string {
	var value *ast.Node
	if ast.IsPropertyAssignment(property) {
		value = property.Initializer()
	} else if ast.IsShorthandPropertyAssignment(property) {
		value = property.Name()
	}
	table, _ := tableReferenceText(value, context)
	if table == "" {
		return ""
	}
	match := tableReference.Exec(table)
	if match == nil {
		return ""
	}
	if _, hasAlias := match.Group(2); !hasAlias || match.Groups[2] == "" {
		return match.Groups[1]
	}
	return ""
}

func readTableReferences(argument *ast.Node, context *model.SecurityRuleContext) []tableTarget {
	if argument == nil {
		return []tableTarget{}
	}
	value := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if reference, found := tableReferenceText(value, context); found {
		match := tableReference.Exec(reference)
		if match == nil {
			return []tableTarget{}
		}
		alias, hasAlias := match.Group(2)
		return []tableTarget{{table: match.Groups[1], alias: alias, hasAlias: hasAlias}}
	}
	if !ast.IsObjectLiteralExpression(value) {
		return []tableTarget{}
	}
	aliases := jskit.NewSet[string]()
	unresolvedAliases := collectAliases(value, aliases)
	targets := []tableTarget{}
	requireQualifier := aliases.Len()+unresolvedAliases > 1
	uncertainAliases := jskit.NewSet[string]()
	for _, alias := range aliases.Values() {
		property, unknown := coresyntaxast.EffectiveProperty(value, alias, nil, 0)
		if unknown {
			uncertainAliases.Add(alias)
			continue
		}
		if property == nil {
			continue
		}
		if table := tableOfAlias(property, context); table != "" {
			targets = append(targets, tableTarget{table: table, alias: alias, hasAlias: true, requireQualifier: requireQualifier})
		}
	}
	var collectPossibleAliases func(object *ast.Node, laterMayOverride bool)
	collectPossibleAliases = func(object *ast.Node, laterMayOverride bool) {
		properties := object.Properties()
		for _, property := range properties {
			maybeOverridden := laterMayOverride || property != properties[len(properties)-1]
			if ast.IsSpreadAssignment(property) {
				spread := ast.SkipOuterExpressions(property.Expression(), ast.OEKAll)
				if ast.IsObjectLiteralExpression(spread) {
					collectPossibleAliases(spread, maybeOverridden)
				}
				continue
			}
			if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
				continue
			}
			alias, hasAlias := coresyntaxast.StaticPropertyName(property.Name(), nil)
			if hasAlias && !uncertainAliases.Has(alias) {
				continue
			}
			table := tableOfAlias(property, context)
			if table != "" && !someOf(targets, func(target tableTarget) bool {
				return target.table == table && target.hasAlias == hasAlias && target.alias == alias
			}) {
				targets = append(targets, tableTarget{
					table:            table,
					alias:            alias,
					hasAlias:         hasAlias,
					unknownAlias:     !hasAlias,
					requireQualifier: requireQualifier,
					maybeOverridden:  maybeOverridden || hasAlias,
				})
			}
		}
	}
	collectPossibleAliases(value, false)
	return targets
}

func selectedTables(reference *ast.Node, steps []step, context *model.SecurityRuleContext) []tableTarget {
	// A conditional setter may leave the previous selection intact. Only an unconditional one
	// replaces every earlier possibility, including a callable Knex root.
	tables := []tableTarget{}
	for index := len(steps) - 1; index >= 0; index-- {
		current := steps[index]
		if !tableSteps[current.name] {
			continue
		}
		if current.name != "fromRaw" {
			tables = append(tables, readTableReferences(argumentAt(tsx.Arguments(current.call), 0), context)...)
		}
		if !current.conditional {
			return tables
		}
	}
	if reference != nil {
		tables = append(tables, readTableReferences(reference, context)...)
	}
	return tables
}

// Walks from the outermost call down to `db('invoice')` or `db.from('invoice')`. Later steps come from
// statements that change a stored builder before it runs. nil is undefined.
func readQuery(top *ast.Node, context *model.SecurityRuleContext, laterSteps []step) *knexQuery {
	steps := []step{}
	var reference *ast.Node
	current := top
	for ast.IsCallExpression(current) {
		callee := plain(expressionOf(current))
		// `db('invoice')` or `this.knex('invoice')`.
		if isKnexInstance(callee, context) {
			reference = argumentAt(tsx.Arguments(current), 0)
			break
		}
		if !ast.IsPropertyAccessExpression(callee) || !isKnexMethod(callee.Name(), context) {
			return nil
		}
		steps = append([]step{{name: callee.Name().Text(), call: current}}, steps...)
		current = plain(expressionOf(callee))
	}
	steps = append(steps, laterSteps...)
	tables := selectedTables(reference, steps, context)
	site := expressionOf(top)
	if ast.IsPropertyAccessExpression(site) {
		site = site.Name()
	}
	return &knexQuery{tables: tables, steps: steps, site: site}
}

// The chain ends here and its result is awaited, returned or chained with `then`.
func isComposedArgument(expression *ast.Node, context *model.SecurityRuleContext) bool {
	argument := sharedmisc.OutermostExpression(expression)
	for {
		parent := tsx.Parent(argument)
		if (ast.IsSpreadAssignment(parent) || ast.IsPropertyAssignment(parent)) && ast.IsObjectLiteralExpression(tsx.Parent(parent)) {
			argument = sharedmisc.OutermostExpression(tsx.Parent(parent))
		} else if ast.IsSpreadElement(parent) && ast.IsArrayLiteralExpression(tsx.Parent(parent)) {
			argument = sharedmisc.OutermostExpression(tsx.Parent(parent))
		} else if ast.IsArrayLiteralExpression(parent) {
			argument = sharedmisc.OutermostExpression(parent)
		} else if ast.IsConditionalExpression(parent) && (argument == tsx.Unreparse(parent.AsConditionalExpression().WhenTrue) || argument == tsx.Unreparse(parent.AsConditionalExpression().WhenFalse)) {
			argument = sharedmisc.OutermostExpression(parent)
		} else if ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) && tsx.Unreparse(parent.Initializer()) == argument {
			use := singleLocalReference(parent, context)
			if use == nil {
				return false
			}
			argument = sharedmisc.OutermostExpression(use)
		} else {
			break
		}
	}
	composition := tsx.Parent(argument)
	if !ast.IsCallExpression(composition) ||
		!ast.IsPropertyAccessExpression(expressionOf(composition)) ||
		!isKnexMethod(expressionOf(composition).Name(), context) {
		return false
	}
	method := expressionOf(composition).Name().Text()
	arguments := tsx.Arguments(composition)
	if method == "union" || method == "unionAll" {
		return someOf(arguments, func(item *ast.Node) bool { return tsx.Unreparse(item) == argument })
	}
	return method != "joinRaw" && knexJoins.Test(method) && len(arguments) > 0 && tsx.Unreparse(arguments[0]) == argument
}

func executedTop(call *ast.Node, context *model.SecurityRuleContext) bool {
	node := sharedmisc.OutermostExpression(call)
	parent := tsx.Parent(node)
	// The composition checks callback-owned builders and getter results where they are consumed.
	if ast.IsReturnStatement(parent) {
		owner := tsx.FindAncestor(parent, ast.IsFunctionLike)
		if owner != nil &&
			ast.IsGetAccessorDeclaration(owner) &&
			ast.IsObjectLiteralExpression(tsx.Parent(owner)) &&
			isComposedArgument(tsx.Parent(owner), context) {
			return false
		}
		if owner != nil && (ast.IsFunctionExpression(owner) || ast.IsArrowFunction(owner)) && isComposedArgument(owner, context) {
			return false
		}
	}
	if ast.IsArrowFunction(parent) && isComposedArgument(parent, context) {
		return false
	}
	if ast.IsPropertyAccessExpression(parent) && expressionOf(parent) == node {
		return parent.Name().Text() == "then"
	}
	return ast.IsAwaitExpression(parent) || ast.IsReturnStatement(parent) || (ast.IsArrowFunction(parent) && tsx.Unreparse(parent.Body()) == node)
}

func builderDeclaration(name *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	if parent := tsx.Parent(name); ast.IsShorthandPropertyAssignment(parent) {
		if symbol := context.Checker.GetShorthandAssignmentValueSymbol(parent); symbol != nil {
			return symbol.ValueDeclaration
		}
		return nil
	}
	return secmisc.ResolvedDeclaration(name, context.Checker)
}

func singleLocalReference(declaration *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	source := ast.GetSourceFileOfNode(declaration)
	statement := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsIdentifier(declaration.Name()) ||
		!ast.IsVariableStatement(statement) ||
		!coresyntaxast.HasBitFlag(statement.AsVariableStatement().DeclarationList.Flags, ast.NodeFlagsConst) ||
		ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) ||
		(ast.IsSourceFile(tsx.Parent(statement)) && !ast.IsExternalModule(source)) {
		return nil
	}
	name := declaration.Name()
	var use *ast.Node
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node != name &&
			ast.IsIdentifier(node) &&
			node.Text() == name.Text() &&
			builderDeclaration(node, context) == declaration {
			if use != nil {
				return true
			}
			use = node
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	if !visit(source.AsNode()) {
		return use
	}
	return nil
}

func singleUseInitializer(name *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	declaration := builderDeclaration(name, context)
	if declaration != nil &&
		ast.IsVariableDeclaration(declaration) &&
		ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(name) &&
		declaration.Pos() < name.Pos() &&
		singleLocalReference(declaration, context) == name {
		return declaration.Initializer()
	}
	return nil
}

func callbackBuilder(callback *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	body := callback.Body()
	var statement *ast.Node
	if ast.IsBlock(body) && len(tsx.Statements(body)) == 1 {
		statement = tsx.Statements(body)[0]
	}
	var expression *ast.Node
	if ast.IsBlock(body) {
		if statement != nil && (ast.IsExpressionStatement(statement) || ast.IsReturnStatement(statement)) {
			expression = statement.Expression()
		}
	} else {
		expression = body
	}
	var call *ast.Node
	if expression != nil {
		call = plain(expression)
	}
	if call == nil || !ast.IsCallExpression(call) {
		return nil
	}
	root := call
	for ast.IsCallExpression(root) && ast.IsPropertyAccessExpression(expressionOf(root)) {
		root = plain(expressionOf(expressionOf(root)))
	}
	if root.Kind == ast.KindThisKeyword && ast.IsFunctionExpression(callback) {
		return call
	}
	var parameter *ast.Node
	if index := findIndexOf(tsx.Parameters(callback), func(candidate *ast.Node) bool {
		return !(ast.IsIdentifier(candidate.Name()) && candidate.Name().Text() == "this")
	}); index >= 0 {
		parameter = tsx.Parameters(callback)[index]
	}
	if parameter != nil && ast.IsIdentifier(root) && secmisc.ResolvedDeclaration(root, context.Checker) == parameter {
		return call
	}
	return nil
}

func composedBuilders(argument *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	builders := []*ast.Node{}
	var addBuilder func(expression *ast.Node)
	var visitReturn func(node *ast.Node)
	var visitAliases func(object *ast.Node, root *ast.Node)
	addBuilder = func(expression *ast.Node) {
		var candidate *ast.Node
		if expression != nil {
			candidate = ast.SkipOuterExpressions(expression, ast.OEKAll)
		}
		if candidate == nil {
			return
		}
		if ast.IsCallExpression(candidate) {
			builders = append(builders, candidate)
		} else if ast.IsIdentifier(candidate) {
			addBuilder(singleUseInitializer(candidate, context))
		} else if ast.IsArrowFunction(candidate) || ast.IsFunctionExpression(candidate) {
			addBuilder(callbackBuilder(candidate, context))
		} else if ast.IsConditionalExpression(candidate) {
			conditional := candidate.AsConditionalExpression()
			condition := ast.SkipOuterExpressions(conditional.Condition, ast.OEKAll)
			if condition.Kind != ast.KindFalseKeyword {
				addBuilder(conditional.WhenTrue)
			}
			if condition.Kind != ast.KindTrueKeyword {
				addBuilder(conditional.WhenFalse)
			}
		} else if ast.IsArrayLiteralExpression(candidate) {
			for _, item := range candidate.Elements() {
				if ast.IsSpreadElement(item) {
					addBuilder(item.Expression())
				} else {
					addBuilder(item)
				}
			}
		} else if ast.IsObjectLiteralExpression(candidate) {
			visitAliases(candidate, candidate)
		}
	}
	visitReturn = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsReturnStatement(node) {
			addBuilder(node.Expression())
		} else {
			tsx.ForEachChild(node, visitReturn)
		}
	}
	visitAliases = func(object *ast.Node, root *ast.Node) {
		for _, property := range object.Properties() {
			if ast.IsSpreadAssignment(property) {
				expression := ast.SkipOuterExpressions(property.Expression(), ast.OEKAll)
				spread := expression
				if ast.IsIdentifier(expression) {
					spread = singleUseInitializer(expression, context)
				}
				if spread != nil && ast.IsObjectLiteralExpression(spread) {
					visitAliases(spread, root)
				}
				continue
			}
			name, hasName := coresyntaxast.StaticPropertyName(property.Name(), nil)
			var selected *ast.Node
			selectedUnknown := false
			if hasName {
				selected, selectedUnknown = coresyntaxast.EffectiveProperty(root, name, nil, 0)
			}
			if hasName && selected != property && !selectedUnknown {
				continue
			}
			if ast.IsPropertyAssignment(property) {
				addBuilder(property.Initializer())
			}
			if ast.IsShorthandPropertyAssignment(property) {
				addBuilder(singleUseInitializer(property.Name(), context))
			}
			if ast.IsGetAccessorDeclaration(property) && property.Body() != nil {
				visitReturn(property.Body())
			}
		}
	}
	addBuilder(argument)
	return builders
}
