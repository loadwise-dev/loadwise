// `prisma-operator-injection`: request data that can arrive as an object used as a field value in a
// Prisma `where`. Prisma reads `{ "not": "" }` or `{ "startsWith": "" }` there as a filter, so a
// lookup by a secret value can match any row.
package injectionmysql

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const prismaOperatorsRuleId = "prisma-operator-injection"

// `findUnique` and `upsert` reject operator objects on their unique fields, so only the methods that
// take a full filter are checked.
var filterMethods = jskit.SetOf(
	"findFirst",
	"findFirstOrThrow",
	"findMany",
	"count",
	"aggregate",
	"groupBy",
	"updateMany",
	"updateManyAndReturn",
	"deleteMany",
)
var logicalKeys = jskit.SetOf("AND", "OR", "NOT")

// Relation filters hold a nested `where` of the related model.
var relationFilterKeys = jskit.SetOf("some", "every", "none", "is", "isNot")

// Scalar, list, JSON and composite filter operators: Prisma validates each one's value, so only a
// spread into the filter object adds operators. Any other key in a nested filter is a field of a
// related model or composite type.
var scalarFilterKeys = jskit.SetOf(
	"equals",
	"in",
	"notIn",
	"lt",
	"lte",
	"gt",
	"gte",
	"not",
	"contains",
	"startsWith",
	"endsWith",
	"mode",
	"search",
	"has",
	"hasEvery",
	"hasSome",
	"isEmpty",
	"isSet",
	"path",
	"string_contains",
	"string_starts_with",
	"string_ends_with",
	"array_contains",
	"array_starts_with",
	"array_ends_with",
)

// Bounds the nested relation filters followed.
const maxNestingDepth = 4

// whereTraversal is `WhereTraversal`.
type whereTraversal struct {
	query  *ast.Node
	active map[*ast.Node]bool
}

func prismaOperatorsMessage(label string) string {
	return "`" + label + "` is used as a Prisma `where` value and can be an object such as `{ \"not\": \"\" }`, which Prisma reads as a filter and which changes what the query matches. Pass `String(value)` or wrap it as `{ equals: value }`, or validate the body with a schema."
}

// The generated client lives in `@prisma/client`, or in `.prisma/client` behind it. ok is false for an undefined module.
func isPrismaModule(module string, defined bool) bool {
	// /^(?:@prisma\/|\.prisma(?:\/|$))/
	return defined && (strings.HasPrefix(module, "@prisma/") || module == ".prisma" || strings.HasPrefix(module, ".prisma/"))
}

func isPrismaClientFactory(created *ast.Node, context *model.SecurityRuleContext) bool {
	library := context.LibraryCall(created)
	module, hasModule := libraryModule(library)
	return ast.IsNewExpression(created) && isPrismaModule(module, hasModule) && injection.CalledExport(library) == "PrismaClient"
}

// packageTypeTests holds the per-file isPackageType of the security rule context (createPackageTypeChecker).
var packageTypeTests = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool]("injectionmysql.isPackageType")

// isPackageType is context.isPackageType of the security rule context.
// TODO(H-model): SecurityRuleContext has no IsPackageType member, so the test is created here, once per file.
func isPackageType(context *model.SecurityRuleContext, node *ast.Node, packages []string, typeNames []string) bool {
	test := packageTypeTests.InFile(context.Context, func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return test(node, packages, typeNames)
}

// `prisma.user.findMany(...)`: a model delegate whose types come from the Prisma client, or a
// delegate of a client created here with `new PrismaClient()`, also when the delegate was saved
// first (`const users = prisma.user`).
func isPrismaDelegateCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	callee := skipOuterExpressions(tsx.Unreparse(call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	delegate := skipOuterExpressions(tsx.Unreparse(callee.Expression()))
	if ast.IsIdentifier(delegate) {
		saved := injection.InitializerOf(delegate, context.Checker)
		if saved != nil {
			delegate = skipOuterExpressions(saved)
		} else {
			symbol := context.Checker.GetTypeAtLocation(delegate).Symbol()
			if symbol == nil {
				return false
			}
			typeName := symbol.Name
			return strings.HasSuffix(typeName, "Delegate") &&
				isPackageType(context, delegate, []string{"@prisma/client", ".prisma/client"}, []string{typeName})
		}
	}
	if !ast.IsPropertyAccessExpression(delegate) {
		return false
	}
	module, hasModule := libraryModule(context.LibraryCall(call))
	if isPrismaModule(module, hasModule) {
		return true
	}
	return injection.CreatedBy(tsx.Unreparse(delegate.Expression()), func(created *ast.Node) bool {
		return isPrismaClientFactory(created, context)
	}, context.Checker, 0)
}

// `where: req.body` or `where: req.body.filter`: a request object or any request value that can be one.
func prismaOperatorsReportWhole(node *ast.Node, context *model.SecurityRuleContext) {
	trace := WholeObjectTrace(node, context)
	if trace == nil {
		trace = ObjectValueTrace(node, context)
	}
	if trace != nil {
		injection.ReportTraced(context, model.TracedReport{Node: node, RuleID: prismaOperatorsRuleId, Message: prismaOperatorsMessage(trace.Label), Trace: trace})
	}
}

func prismaOperatorsReportValue(node *ast.Node, context *model.SecurityRuleContext) {
	for _, leaf := range ValueLeaves(node, context.Checker, 0) {
		// An object or array built here is a filter the code chose, such as `{ contains: term }`.
		if ast.IsObjectLiteralExpression(leaf) || ast.IsArrayLiteralExpression(leaf) {
			continue
		}
		trace := ObjectValueTrace(leaf, context)
		if trace != nil {
			injection.ReportTraced(context, model.TracedReport{Node: node, RuleID: prismaOperatorsRuleId, Message: prismaOperatorsMessage(trace.Label), Trace: trace})
			return
		}
	}
}

// A spread can be inspected as an authored array when its local binding has no other use that could
// mutate or share it before the spread. Nil for undefined.
func authoredSpread(value *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	node := skipOuterExpressions(value)
	if ast.IsArrayLiteralExpression(node) {
		return node
	}
	if !ast.IsIdentifier(node) {
		return nil
	}
	declaration := astkit.ValueDeclaration(node, context.Checker)
	stored := injection.InitializerOf(node, context.Checker)
	if stored == nil ||
		!ast.IsArrayLiteralExpression(stored) ||
		declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		!ast.IsIdentifier(declaration.Name()) ||
		ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(node) {
		return nil
	}
	for _, use := range coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(node).AsNode(), context.Checker) {
		if use != node {
			return nil
		}
	}
	return stored
}

// Authored arrays hold individual filter objects. A spread we cannot resolve can supply whole filters.
func checkLogical(value *ast.Node, context *model.SecurityRuleContext, traversal *whereTraversal, depth int) {
	node := skipOuterExpressions(value)
	var saved *ast.Node
	if ast.IsIdentifier(node) {
		saved = injection.InitializerOf(node, context.Checker)
	}
	if saved != nil && ast.IsArrayLiteralExpression(skipOuterExpressions(saved)) {
		node = skipOuterExpressions(saved)
	}
	if !ast.IsArrayLiteralExpression(node) {
		checkWhere(node, context, traversal, depth)
		return
	}
	if traversal.active[node] {
		return
	}
	traversal.active[node] = true
	for _, element := range node.Elements() {
		branch := tsx.Unreparse(element)
		if !ast.IsSpreadElement(branch) {
			checkWhere(branch, context, traversal, depth)
			continue
		}
		spreadExpression := tsx.Unreparse(branch.Expression())
		authored := authoredSpread(spreadExpression, context)
		if authored != nil {
			checkLogical(authored, context, traversal, depth)
		} else {
			prismaOperatorsReportWhole(spreadExpression, context)
		}
	}
	delete(traversal.active, node)
}

// A filter object the code wrote under a field: its operators (`{ equals: email }`) are validated
// by Prisma, a relation filter (`{ some: {...} }`) or a related field (`author: { email }`) is
// checked as a nested `where`, and a request object spread into it adds operators.
func checkNestedFilter(node *ast.Node, context *model.SecurityRuleContext, traversal *whereTraversal, depth int) {
	if !ast.IsObjectLiteralExpression(node) {
		return
	}
	for _, property := range node.Properties() {
		if ast.IsSpreadAssignment(property) {
			prismaOperatorsReportWhole(tsx.Unreparse(property.Expression()), context)
			continue
		}
		key, hasKey := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if depth >= maxNestingDepth || !hasKey || scalarFilterKeys[key] {
			continue
		}
		var value *ast.Node
		if ast.IsShorthandPropertyAssignment(property) {
			value = property.Name()
		} else if ast.IsPropertyAssignment(property) {
			value = tsx.Unreparse(property.Initializer())
		}
		if value == nil {
			continue
		}
		if relationFilterKeys[key] {
			checkWhere(value, context, traversal, depth+1)
		} else {
			checkField(fieldKey{key, true}, value, context, traversal, depth+1)
		}
	}
}

// fieldKey is the name a filter value is written under; known is false where the name cannot be read.
type fieldKey struct {
	name  string
	known bool
}

func checkField(
	key fieldKey,
	value *ast.Node,
	context *model.SecurityRuleContext,
	traversal *whereTraversal,
	depth int,
) {
	if key.known && logicalKeys[key.name] {
		checkLogical(value, context, traversal, depth)
		return
	}
	node := skipOuterExpressions(value)
	if ast.IsObjectLiteralExpression(node) {
		checkNestedFilter(node, context, traversal, depth)
		return
	}
	prismaOperatorsReportValue(node, context)
}

// A plain assignment statement runs before a later statement in the same block. A query in another
// invocation or loop iteration can observe an earlier value, so keep that alternative.
func overwritesBeforeQuery(assignment *ast.Node, query *ast.Node) bool {
	parent := tsx.Parent(assignment)
	if assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken || parent == nil || !ast.IsExpressionStatement(parent) {
		return false
	}
	block := tsx.Parent(parent)
	if block == nil || (!ast.IsBlock(block) && !ast.IsSourceFile(block)) {
		return false
	}
	for current := query; tsx.Parent(current) != nil; current = tsx.Parent(current) {
		if ast.IsFunctionLike(current) || ast.IsIterationStatement(current, false) {
			return false
		}
		if tsx.Parent(current) == block {
			return true
		}
	}
	return false
}

func checkWhere(where *ast.Node, context *model.SecurityRuleContext, traversal *whereTraversal, depth int) {
	literal := injection.LocalLiteral(where, context)
	if literal == nil {
		prismaOperatorsReportWhole(where, context)
		return
	}
	if traversal.active[literal] {
		return
	}
	traversal.active[literal] = true

	named := skipOuterExpressions(where)
	query := traversal.query
	writes := []injection.FieldWrite{}
	if ast.IsIdentifier(named) {
		for _, write := range injection.FieldWritesOf(named, context.Checker) {
			if ast.GetSourceFileOfNode(write.Assignment) == ast.GetSourceFileOfNode(query) && write.Assignment.End() <= query.Pos() {
				writes = append(writes, write)
			}
		}
	}
	overwrites := map[string]int{}
	for _, write := range writes {
		if write.Name != "" && overwritesBeforeQuery(write.Assignment, query) {
			overwrites[write.Name] = write.Assignment.Pos()
		}
	}

	for _, property := range literal.Properties() {
		if ast.IsSpreadAssignment(property) {
			prismaOperatorsReportWhole(tsx.Unreparse(property.Expression()), context)
			continue
		}
		name, hasName := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if hasName {
			if _, overwritten := overwrites[name]; overwritten {
				continue
			}
		}
		if ast.IsShorthandPropertyAssignment(property) {
			checkField(fieldKey{name, hasName}, property.Name(), context, traversal, depth)
		} else if ast.IsPropertyAssignment(property) {
			checkField(fieldKey{name, hasName}, tsx.Unreparse(property.Initializer()), context, traversal, depth)
		}
	}
	for _, write := range writes {
		overwritePosition, overwritten := overwrites[write.Name]
		if !overwritten {
			overwritePosition = write.Assignment.Pos()
		}
		if write.Name == "" || overwritePosition <= write.Assignment.Pos() {
			checkField(fieldKey{write.Name, write.Name != ""}, tsx.Unreparse(write.Assignment.AsBinaryExpression().Right), context, traversal, depth)
		}
	}
	delete(traversal.active, literal)
}

func checkWhereProperty(property *ast.Node, call *ast.Node, context *model.SecurityRuleContext) {
	traversal := &whereTraversal{query: call, active: map[*ast.Node]bool{}}
	if ast.IsPropertyAssignment(property) {
		checkWhere(tsx.Unreparse(property.Initializer()), context, traversal, 0)
	} else if ast.IsShorthandPropertyAssignment(property) {
		checkWhere(property.Name(), context, traversal, 0)
	}
}

// PrismaOperatorsCheck expects node to be a CallExpression.
func PrismaOperatorsCheck(call *ast.Node, context *model.SecurityRuleContext) {
	method := injection.MethodName(call)
	if method == "" || !filterMethods[method] || len(tsx.Arguments(call)) == 0 {
		return
	}
	if !isPrismaDelegateCall(call, context) {
		return
	}
	first := astkit.Argument(call, 0)
	options := injection.LocalLiteral(first, context)
	if options == nil {
		prismaOperatorsReportWhole(first, context)
		return
	}
	where, whereUnknown := coresyntaxast.EffectiveProperty(options, "where", &coresyntaxast.EffectivePropertyOptions{
		ResolveSpread: func(expression *ast.Node) *ast.Node {
			return injection.LocalLiteral(expression, context)
		},
	}, 0)
	if where == nil && !whereUnknown {
		return
	}
	if whereUnknown {
		properties := options.Properties()
		for index := len(properties) - 1; index >= 0; index-- {
			property := properties[index]
			if name, hasName := coresyntaxast.StaticPropertyName(property.Name(), nil); hasName && name == "where" {
				checkWhereProperty(property, call, context)
				return
			}
			if ast.IsSpreadAssignment(property) && injection.LocalLiteral(tsx.Unreparse(property.Expression()), context) == nil {
				prismaOperatorsReportWhole(tsx.Unreparse(property.Expression()), context)
			}
		}
		return
	}
	checkWhereProperty(where, call, context)
}
