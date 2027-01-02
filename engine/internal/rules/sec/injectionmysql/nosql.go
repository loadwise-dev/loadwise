// `nosql-operator-injection`: request data that can arrive as an object (`{ "$ne": null }`) used as
// a MongoDB filter or filter value on a Mongoose model, a MongoDB collection, a MikroORM entity
// manager or repository or a TypeORM Mongo repository, and request text used as a `$where`
// expression.
package injectionmysql

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintcall"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const nosqlRuleId = "nosql-operator-injection"

var stageAddingMethods = jskit.SetOf("push", "unshift")
var filterFirstMethods = jskit.SetOf(
	"find",
	"findOne",
	"findOneAndUpdate",
	"findOneAndDelete",
	"findOneAndRemove",
	"findOneAndReplace",
	"countDocuments",
	"count",
	"exists",
	"updateOne",
	"updateMany",
	"update",
	"deleteOne",
	"deleteMany",
	"remove",
	"replaceOne",
	"where",
)
var mongoModules = jskit.SetOf("mongoose", "mongodb")

const sanitizerModule = "express-mongo-sanitize"

var expressFactoryExports = jskit.SetOf("default", "*", "Router")
var sanitizerFactoryExports = jskit.SetOf("default", "*")
var logicalOperators = jskit.SetOf("$or", "$and", "$nor")

const maxBranchDepth = 3

// Request parts that a body parser or query-string parser can turn into objects. Route parameters,
// headers, URLs, `request.text()` and Hono's `c.req.query('name')` are always strings.
var objectCapableSource = jsre.MustCompile(
	`\.(?:body|query\b(?!\s*\()|cookies|signedCookies|input)\b|\.(?:json|parseBody|formData|queries)\(|^\s*(?:\{\s*)?input\b|@(?:Body|Query|Args|MessageBody)\(|\b(?:readBody|getQuery)\(|^args\b`,
	"",
)

func nosqlMessage(label string) string {
	return "`" + label + "` is used as a query filter value and can be an object such as `{ \"$ne\": null }`, changing what the query matches. Pass `String(value)` or wrap it as `{ $eq: value }`, or validate the body with a schema."
}

func whereMessage(label string) string {
	return "`" + label + "` is used as a MongoDB `$where` expression, which runs as JavaScript on the database server. Express the condition with query operators and pass the value as data."
}

// sanitizerByProgram is the WeakMap<ProgramAdapter, boolean | undefined> of the TypeScript: one answer per program.
var sanitizerByProgram = rule.NewKey[bool]("injectionmysql.sanitizerByProgram")

// A dependency alone provides no evidence the middleware runs. Even when registered, confirm route
// and order. Returns nil for undefined.
func sanitizerReason(context *model.SecurityRuleContext) *string {
	if context.Program == nil {
		return nil
	}
	registered := sanitizerByProgram.InProgram(context.Program, func() bool {
		for _, source := range context.Program.TS.GetSourceFiles() {
			if hasSanitizerRegistration(source, context) {
				return true
			}
		}
		return false
	})
	if registered {
		reason := "A visible Express app registers `" + sanitizerModule + "`; confirm it runs before this handler and covers its request values."
		return &reason
	}
	return nil
}

func hasSanitizerRegistration(source *ast.SourceFile, context *model.SecurityRuleContext) bool {
	if source.IsDeclarationFile || !strings.Contains(source.Text(), sanitizerModule) {
		return false
	}
	callsFactory := func(node *ast.Node, module string, acceptedExports map[string]bool) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		binding := context.LibraryCall(node)
		exported := injection.CalledExport(binding)
		bindingModule, hasModule := libraryModule(binding)
		return hasModule && bindingModule == module && exported != "" && acceptedExports[exported]
	}
	isExpressUse := func(call *ast.Node) bool {
		if injection.MethodName(call) != "use" {
			return false
		}
		callee := skipOuterExpressions(tsx.Unreparse(call.Expression()))
		if !ast.IsPropertyAccessExpression(callee) {
			return false
		}
		receiver := tsx.Unreparse(callee.Expression())
		if module, hasModule := libraryModule(context.LibraryCall(call)); hasModule && module == "express" {
			return true
		}
		return injection.CreatedBy(receiver, func(factory *ast.Node) bool {
			return callsFactory(factory, "express", expressFactoryExports)
		}, context.Checker, 0)
	}
	var usesSanitizer func(node *ast.Node) bool
	usesSanitizer = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) && isExpressUse(node) {
			for _, argument := range astkit.Arguments(node) {
				if injection.CreatedBy(argument, func(factory *ast.Node) bool {
					return callsFactory(factory, sanitizerModule, sanitizerFactoryExports)
				}, context.Checker, 0) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, usesSanitizer)
	}
	return usesSanitizer(source.AsNode())
}

func isMongooseModelFactory(created *ast.Node, context *model.SecurityRuleContext) bool {
	if !ast.IsCallExpression(created) {
		return false
	}
	library := context.LibraryCall(created)
	module, hasModule := libraryModule(library)
	return hasModule && module == "mongoose" && injection.CalledExport(library) == "model"
}

// `db.collection('users')` (MongoDB `Db`) or `new MarsDB.Collection('orders')`: a collection named
// by a literal.
func isNamedCollection(created *ast.Node) bool {
	callee := skipOuterExpressions(tsx.Unreparse(created.Expression()))
	name := ""
	if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name().Text()
	} else if ast.IsIdentifier(callee) {
		name = callee.Text()
	}
	collectionName := astkit.Argument(created, 0)
	named := collectionName != nil && ast.IsStringLiteralLike(skipOuterExpressions(collectionName))
	if ast.IsNewExpression(created) {
		return named && name == "Collection"
	}
	return named && ast.IsPropertyAccessExpression(callee) && name == "collection"
}

// A Mongoose model or MongoDB collection: typed or annotated (`Model<User>`, `Collection<T>`), a
// value created by `mongoose.model(...)` here or in the module it was imported from, or a
// collection named by a literal. Firestore collections are also named that way, but they filter
// with `where`, which a MongoDB collection does not have.
func isMongoReceiver(call *ast.Node, context *model.SecurityRuleContext, method string) bool {
	if module, hasModule := libraryModule(context.LibraryCall(call)); hasModule && mongoModules[module] {
		return true
	}
	callee := skipOuterExpressions(tsx.Unreparse(call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	return injection.CreatedBy(
		tsx.Unreparse(callee.Expression()),
		func(created *ast.Node) bool {
			return isMongooseModelFactory(created, context) || (method != "where" && isNamedCollection(created))
		},
		context.Checker,
		0,
	)
}

// An identifier initialized from a literal (`const pipeline = [...]`) stands for that literal.
func resolveLocalLiteral(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := skipOuterExpressions(node)
	var initializer *ast.Node
	if ast.IsIdentifier(value) {
		initializer = injection.InitializerOf(value, typeChecker)
	}
	if initializer != nil {
		return skipOuterExpressions(initializer)
	}
	return value
}

// filterArguments returns the `(Expression | undefined)[]` of the TypeScript; undefined entries are nil.
func filterArguments(call *ast.Node, method string, typeChecker *checker.Checker) []*ast.Node {
	if filterFirstMethods[method] {
		return []*ast.Node{astkit.Argument(call, 0)}
	}
	if method == "distinct" {
		return []*ast.Node{astkit.Argument(call, 1)}
	}
	if method != "aggregate" {
		return []*ast.Node{}
	}
	var pipeline *ast.Node
	if first := astkit.Argument(call, 0); first != nil {
		pipeline = resolveLocalLiteral(first, typeChecker)
	}
	if pipeline == nil || !ast.IsArrayLiteralExpression(pipeline) {
		return []*ast.Node{astkit.Argument(call, 0)}
	}
	stages := append(append([]*ast.Node{}, pipeline.Elements()...), pushedStages(astkit.Argument(call, 0), call, typeChecker)...)
	filters := []*ast.Node{}
	for _, stage := range stages {
		value := skipOuterExpressions(tsx.Unreparse(stage))
		if !ast.IsObjectLiteralExpression(value) {
			continue
		}
		var match *ast.Node
		for _, property := range value.Properties() {
			if key, hasKey := propertyKey(property); hasKey && key == "$match" {
				match = property
				break
			}
		}
		if match != nil && ast.IsPropertyAssignment(match) {
			filters = append(filters, tsx.Unreparse(match.Initializer()))
		}
	}
	return filters
}

// `pipeline.push(stage)` after `const pipeline = [...]`: the stages added to a local pipeline
// before `aggregate` runs it.
func pushedStages(node *ast.Node, aggregate *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	value := skipOuterExpressions(node)
	var declaration *ast.Node
	if ast.IsIdentifier(value) {
		if symbol := typeChecker.GetSymbolAtLocation(value); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
	}
	var scope *ast.Node
	if declaration != nil {
		scope = tsx.FindAncestor(declaration, func(child *ast.Node) bool {
			return ast.IsFunctionLike(child) || ast.IsSourceFile(child)
		})
	}
	if scope == nil {
		return []*ast.Node{}
	}
	stages := []*ast.Node{}
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if ast.IsCallExpression(child) {
			callee := tsx.Unreparse(child.Expression())
			if ast.IsPropertyAccessExpression(callee) && stageAddingMethods[callee.Name().Text()] {
				receiver := skipOuterExpressions(tsx.Unreparse(callee.Expression()))
				if ast.IsIdentifier(receiver) && astkit.ValueDeclaration(receiver, typeChecker) == declaration && runsBefore(child, aggregate, declaration) {
					stages = append(stages, astkit.Arguments(child)...)
				}
			}
		}
		tsx.ForEachChild(child, visit)
	}
	visit(scope)
	return stages
}

// A push inside a nested function runs only if that function is called, so it counts only when the
// same function also runs the aggregate. A push written after the call reaches it only on a later
// pass of a loop around both that keeps the same pipeline: any such loop counts, not just the
// innermost one, and `for (const pipeline = []; ...)` creates the pipeline once for every pass.
func runsBefore(push *ast.Node, aggregate *ast.Node, declaration *ast.Node) bool {
	pushFunction := tsx.FindAncestor(tsx.Parent(push), func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
	if pushFunction == nil || !encloses(pushFunction, aggregate) {
		return false
	}
	if startOf(push) < startOf(aggregate) {
		return true
	}
	for node := tsx.Parent(aggregate); node != nil; node = tsx.Parent(node) {
		createdOnce := ast.IsForStatement(node) && node.Initializer() != nil && encloses(node.Initializer(), declaration)
		if encloses(node, declaration) && !createdOnce {
			return false
		}
		if ast.IsIterationStatement(node, false) && encloses(node, push) {
			return true
		}
		if createdOnce {
			return false
		}
	}
	return false
}

func encloses(outer *ast.Node, inner *ast.Node) bool {
	return startOf(outer) <= startOf(inner) && inner.End() <= outer.End()
}

// propertyKey: ok is false for undefined.
func propertyKey(property *ast.Node) (key string, ok bool) {
	return coresyntaxast.StaticPropertyName(property.Name(), nil)
}

// A trace from a request part a parser can turn into an object, at a sink whose static type is not
// `string`. A declared `string` comes from a DTO, a schema type or a validated service signature
// (security design 2.4), except where it only annotates a Nest body or query field that no pipe checks.
func isObjectCapable(trace *model.Trace, context *model.SecurityRuleContext) bool {
	if trace.Shape == model.TraceShapeString && !taintcall.IsUncheckedNestText(trace.SourceNode, programOf(context), context.Checker) {
		return false
	}
	if objectCapableSource.Test(trace.Label) {
		return true
	}
	for index, step := range trace.Steps {
		if index >= 2 {
			break
		}
		if objectCapableSource.Test(step.Text) {
			return true
		}
	}
	return false
}

// The values a filter value can take: both branches of `a ? b : c` (also behind a `const`), else
// the value itself. depth is 0 on the first call.
func ValueLeaves(node *ast.Node, checkerAdapter *checker.Checker, depth int) []*ast.Node {
	value := skipOuterExpressions(node)
	if depth >= maxBranchDepth {
		return []*ast.Node{value}
	}
	var initializer *ast.Node
	if ast.IsIdentifier(value) {
		initializer = injection.InitializerOf(value, checkerAdapter)
	}
	branching := value
	if initializer != nil && ast.IsConditionalExpression(initializer) {
		branching = initializer
	}
	if !ast.IsConditionalExpression(branching) {
		return []*ast.Node{value}
	}
	conditional := branching.AsConditionalExpression()
	leaves := []*ast.Node{}
	for _, branch := range []*ast.Node{tsx.Unreparse(conditional.WhenTrue), tsx.Unreparse(conditional.WhenFalse)} {
		leaves = append(leaves, ValueLeaves(branch, checkerAdapter, depth+1)...)
	}
	return leaves
}

// `req.body.token` and `req.body.token` again: the same access path from the same root binding.
func sameReference(left *ast.Node, right *ast.Node, typeChecker *checker.Checker) bool {
	first := skipOuterExpressions(left)
	second := skipOuterExpressions(right)
	if ast.IsIdentifier(first) && ast.IsIdentifier(second) {
		return first.Text() == second.Text() && typeChecker.GetSymbolAtLocation(first) == typeChecker.GetSymbolAtLocation(second)
	}
	if ast.IsPropertyAccessExpression(first) && ast.IsPropertyAccessExpression(second) {
		return first.Name().Text() == second.Name().Text() &&
			sameReference(tsx.Unreparse(first.Expression()), tsx.Unreparse(second.Expression()), typeChecker)
	}
	return false
}

// `typeof value === 'string'` holds where the value is used (inside the `if`, or after an early
// exit on `!==`), so it cannot be an object there, unless the value is assigned again in between.
func isStringChecked(leaf *ast.Node, typeChecker *checker.Checker) bool {
	return taintpath.IsGuardedByCondition(leaf, func(condition *ast.Node, truth bool) bool {
		comparison := skipOuterExpressions(condition)
		if !ast.IsBinaryExpression(comparison) {
			return false
		}
		binary := comparison.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		equal := operator == ast.KindEqualsEqualsEqualsToken || operator == ast.KindEqualsEqualsToken
		unequal := operator == ast.KindExclamationEqualsEqualsToken || operator == ast.KindExclamationEqualsToken
		if !equal && !unequal {
			return false
		}
		left := tsx.Unreparse(binary.Left)
		right := tsx.Unreparse(binary.Right)
		for _, pair := range [][2]*ast.Node{{left, right}, {right, left}} {
			typeOf := skipOuterExpressions(pair[0])
			result := skipOuterExpressions(pair[1])
			if ast.IsTypeOfExpression(typeOf) &&
				ast.IsStringLiteralLike(result) &&
				result.Text() == "string" &&
				sameReference(tsx.Unreparse(typeOf.Expression()), leaf, typeChecker) &&
				truth == equal &&
				!taintpath.IsPathRewrittenBetween(leaf, comparison, leaf, typeChecker) {
				return true
			}
		}
		return false
	})
}

// The trace of a request value that can still be an object where it is used: not coerced,
// string-typed, checked with `typeof` or validated as a string first. Nil when there is none.
func ObjectValueTrace(leaf *ast.Node, context *model.SecurityRuleContext) *model.Trace {
	trace := context.Taint.Trace(leaf, model.SinkKindNosql, nil)
	if trace == nil || !isObjectCapable(trace, context) {
		return nil
	}
	if taintcall.ValidatesOriginalString(leaf, context.Checker, programOf(context)) {
		return nil
	}
	if isStringChecked(leaf, context.Checker) {
		return nil
	}
	return trace
}

func nosqlReportValue(node *ast.Node, context *model.SecurityRuleContext, contextualReason *string) {
	for _, leaf := range ValueLeaves(node, context.Checker, 0) {
		// An object or array built here is an operator expression the code chose, such as `{ $in: ids
		// }`.
		if ast.IsObjectLiteralExpression(leaf) || ast.IsArrayLiteralExpression(leaf) {
			continue
		}
		trace := ObjectValueTrace(leaf, context)
		if trace != nil {
			reportQueryInput(context, model.TracedReport{Node: node, RuleID: nosqlRuleId, Message: nosqlMessage(trace.Label), Trace: trace, ContextualReason: contextualReason}, clientObjectSource)
			return
		}
	}
}

func reportWhere(value *ast.Node, context *model.SecurityRuleContext, contextualReason *string) {
	trace := context.Taint.Trace(value, model.SinkKindCode, nil)
	if trace != nil {
		reportQueryInput(context, model.TracedReport{Node: value, RuleID: nosqlRuleId, Message: whereMessage(trace.Label), Trace: trace, ContextualReason: contextualReason}, clientTextSource)
	}
}

func checkFilterObject(
	filter *ast.Node,
	context *model.SecurityRuleContext,
	contextualReason *string,
	elementPredicate bool,
	ignoredFields map[*ast.Node]bool,
) {
	for _, property := range filter.Properties() {
		if ignoredFields[property] {
			continue
		}
		key, hasKey := propertyKey(property)
		// A scalar element comparison such as $eq binds a value rather than interpreting it as a filter.
		if elementPredicate && hasKey && strings.HasPrefix(key, "$") && !logicalOperators[key] {
			continue
		}
		if ast.IsSpreadAssignment(property) {
			nosqlReportWhole(tsx.Unreparse(property.Expression()), context, contextualReason)
			continue
		}
		if ast.IsShorthandPropertyAssignment(property) {
			checkFilterField(key, hasKey, property.Name(), context, contextualReason)
			continue
		}
		if ast.IsPropertyAssignment(property) {
			checkFilterField(key, hasKey, tsx.Unreparse(property.Initializer()), context, contextualReason)
		}
	}
}

// One `key: value` of a filter, written in the literal or assigned later (`filter.$where = ...`).
func checkFilterField(
	key string,
	hasKey bool,
	initializer *ast.Node,
	context *model.SecurityRuleContext,
	contextualReason *string,
) {
	value := skipOuterExpressions(initializer)
	if hasKey && key == "$where" {
		reportWhere(value, context, contextualReason)
		return
	}
	if hasKey && logicalOperators[key] && ast.IsArrayLiteralExpression(value) {
		checkLogicalFilterBranches(value, context, contextualReason)
		return
	}
	// A nested object is an operator expression (`{ $eq: value }`) or an exact sub-document match, so
	// only a spread request object, whose keys become operators, is reported inside it.
	if ast.IsObjectLiteralExpression(value) {
		checkFieldCondition(value, context, contextualReason)
		return
	}
	// `{ $or: req.body.branches }`: a value the request supplies under an operator key is as
	// attacker-shaped as a top-level one.
	nosqlReportValue(value, context, contextualReason)
}

// A field condition can contain an element query. Objects under ordinary equality operators
// remain literal values, even if they happen to contain keys used by the query language.
func checkFieldCondition(nested *ast.Node, context *model.SecurityRuleContext, contextualReason *string) {
	reportNestedSpreads(nested, context, contextualReason)
	for _, property := range nested.Properties() {
		if key, hasKey := propertyKey(property); !hasKey || key != "$elemMatch" {
			continue
		}
		var expression *ast.Node
		if ast.IsPropertyAssignment(property) {
			expression = tsx.Unreparse(property.Initializer())
		} else if ast.IsShorthandPropertyAssignment(property) {
			expression = property.Name()
		}
		if expression == nil {
			continue
		}
		element := skipOuterExpressions(expression)
		if ast.IsObjectLiteralExpression(element) {
			checkFilterObject(element, context, contextualReason, true, nil)
		} else {
			nosqlReportValue(element, context, contextualReason)
		}
	}
}

func reportNestedSpreads(nested *ast.Node, context *model.SecurityRuleContext, contextualReason *string) {
	for _, property := range nested.Properties() {
		if ast.IsSpreadAssignment(property) {
			nosqlReportWhole(tsx.Unreparse(property.Expression()), context, contextualReason)
		}
	}
}

func checkLogicalFilterBranches(value *ast.Node, context *model.SecurityRuleContext, contextualReason *string) {
	for _, element := range value.Elements() {
		branch := skipOuterExpressions(tsx.Unreparse(element))
		// `const branch = { name: req.body.name }; find({ $or: [branch] })` gets the inline checks.
		literal := resolveLocalLiteral(branch, context.Checker)
		if !ast.IsObjectLiteralExpression(literal) {
			nosqlReportWhole(branch, context, contextualReason)
			continue
		}
		if !context.OpenFilterBranches[literal] {
			checkFilterBranch(branch, literal, context, contextualReason)
		}
	}
}

func checkFilterBranch(branch, literal *ast.Node, context *model.SecurityRuleContext, contextualReason *string) {
	if context.OpenFilterBranches == nil {
		context.OpenFilterBranches = map[*ast.Node]bool{}
	}
	context.OpenFilterBranches[literal] = true
	defer delete(context.OpenFilterBranches, literal)
	checkFilterObject(literal, context, contextualReason, false, nil)
	if !ast.IsIdentifier(branch) {
		return
	}
	for _, write := range injection.FieldWritesOf(branch, context.Checker) {
		checkFilterField(write.Name, write.Name != "", tsx.Unreparse(write.Assignment.AsBinaryExpression().Right), context, contextualReason)
	}
}

func checkFilter(filter *ast.Node, context *model.SecurityRuleContext, ignoredFields map[*ast.Node]bool) {
	if filter == nil || ast.IsSpreadElement(filter) {
		return
	}
	reason := sanitizerReason(context)
	value := skipOuterExpressions(filter)
	if ast.IsObjectLiteralExpression(value) {
		checkFilterObject(value, context, reason, false, ignoredFields)
		return
	}
	var local *ast.Node
	if ast.IsIdentifier(value) {
		local = injection.InitializerOf(value, context.Checker)
	}
	var localFilter *ast.Node
	if local != nil {
		localFilter = skipOuterExpressions(local)
	}
	if localFilter != nil && ast.IsObjectLiteralExpression(localFilter) && ast.IsIdentifier(value) {
		checkFilterObject(localFilter, context, reason, false, ignoredFields)
		for _, write := range injection.FieldWritesOf(value, context.Checker) {
			checkFilterField(write.Name, write.Name != "", tsx.Unreparse(write.Assignment.AsBinaryExpression().Right), context, reason)
		}
	}
	for _, built := range builtFilters(value, context) {
		checkFilterObject(built, context, reason, false, nil)
	}
	nosqlReportWhole(value, context, reason)
}

// `find(searchCriteria())`: the object literals a project function without parameters returns as
// the filter.
func builtFilters(value *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	if !ast.IsCallExpression(value) || len(tsx.Arguments(value)) > 0 {
		return []*ast.Node{}
	}
	var declaration *ast.Node
	if signature := context.Checker.GetResolvedSignature(value); signature != nil {
		declaration = signature.Declaration()
	}
	if declaration == nil ||
		!ast.IsFunctionLike(declaration) ||
		declaration.Body() == nil ||
		len(tsx.Parameters(declaration)) > 0 ||
		!queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration)) {
		return []*ast.Node{}
	}
	built := []*ast.Node{}
	for _, expression := range queryloopsguard.ReturnedExpressions(declaration) {
		stripped := skipOuterExpressions(expression)
		if ast.IsObjectLiteralExpression(stripped) {
			built = append(built, stripped)
		}
	}
	return built
}

// `$where` runs JavaScript on MongoDB-compatible stores only, so request text in it is reported on
// any receiver.
func checkWhereOnly(filter *ast.Node, context *model.SecurityRuleContext) {
	value := resolveLocalLiteral(filter, context.Checker)
	if !ast.IsObjectLiteralExpression(value) {
		return
	}
	for _, property := range value.Properties() {
		if key, hasKey := propertyKey(property); !hasKey || key != "$where" {
			continue
		}
		if ast.IsPropertyAssignment(property) {
			reportWhere(skipOuterExpressions(tsx.Unreparse(property.Initializer())), context, sanitizerReason(context))
		} else if ast.IsShorthandPropertyAssignment(property) {
			reportWhere(property.Name(), context, sanitizerReason(context))
		}
	}
}

// The whole request object (`req.body`, `@Query() query`) is the filter or is spread into it.
func nosqlReportWhole(node *ast.Node, context *model.SecurityRuleContext, contextualReason *string) {
	trace := WholeObjectTrace(node, context)
	if trace != nil {
		reportQueryInput(context, model.TracedReport{Node: node, RuleID: nosqlRuleId, Message: nosqlMessage(trace.Label), Trace: trace, ContextualReason: contextualReason}, clientObjectSource)
	}
}

// WholeObjectTrace is the trace of a whole request object, or nil.
func WholeObjectTrace(node *ast.Node, context *model.SecurityRuleContext) *model.Trace {
	trace := context.Taint.Trace(node, model.SinkKindNosql, nil)
	if trace != nil && trace.Whole && isObjectCapable(trace, context) {
		return trace
	}
	return nil
}

// NosqlCheck expects node to be a CallExpression.
func NosqlCheck(call *ast.Node, context *model.SecurityRuleContext) {
	method := injection.MethodName(call)
	if method == "" || (context.Scan.ProofOnly(nosqlRuleId) && !mayTakeClientFilter(call, context)) {
		return
	}
	if ormFilters, isOrmCall := ormFilterArguments(call, method, context); isOrmCall {
		for _, entry := range ormFilters {
			checkFilter(entry.filter, context, entry.ignoredFields)
		}
		return
	}
	filters := []*ast.Node{}
	for _, filter := range filterArguments(call, method, context.Checker) {
		if filter != nil {
			filters = append(filters, filter)
		}
	}
	if len(filters) == 0 {
		return
	}
	if !isMongoReceiver(call, context, method) {
		for _, filter := range filters {
			checkWhereOnly(filter, context)
		}
		return
	}
	if method == "aggregate" && filters[0] == astkit.Argument(call, 0) {
		nosqlReportValue(filters[0], context, sanitizerReason(context))
		return
	}
	for _, filter := range filters {
		checkFilter(filter, context, nil)
	}
	// Mongoose `where(path, value)`: the second argument is the path's condition.
	condition := astkit.Argument(call, 1)
	if method != "where" || len(tsx.Arguments(call)) != 2 || condition == nil {
		return
	}
	// `where('name', { ...req.body })` spreads request keys into the condition, as in `find`.
	conditionValue := skipOuterExpressions(condition)
	if ast.IsObjectLiteralExpression(conditionValue) {
		checkFieldCondition(conditionValue, context, sanitizerReason(context))
	} else {
		nosqlReportValue(condition, context, sanitizerReason(context))
	}
}
