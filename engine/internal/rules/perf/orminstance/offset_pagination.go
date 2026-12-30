package orminstance

// orm-deep-offset: a list query whose offset comes from request input with no upper bound, or a
// huge literal offset. The database reads and discards every skipped row, so the last pages of a
// big table cost the most.
import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const offsetRuleID = "orm-deep-offset"

// Past this many skipped rows a page is already slow on a large table.
const maxLiteralOffset = 10000

var offsetsByChecker = rule.NewKey[map[*ast.Node][]*ast.Node]("orminstance.offsetsByChecker")

const optionalIntegerCast = `(?:\s*::\s*(?:int(?:eger|[248])?|bigint|smallint)\b)?`

// Require a clause boundary so arithmetic on a binding cannot be mistaken for its raw value.
var sqlOffsetParameter = jsre.MustCompile(`\boffset(?:\s+\$(\d+)|\s*\(\s*\$(\d+)`+optionalIntegerCast+`\s*\))`+optionalIntegerCast+
	`(?=\s*(?:$|[);]|(?:rows?|limit|fetch|for)\b))`, "gi")

var offsetKeyword = jsre.MustCompile(`\boffset\b`, "i")

type offsetPackageTypeCheck = func(node *ast.Node, packages, typeNames []string) bool

var offsetPackageTypeCheckers = rule.NewKey[offsetPackageTypeCheck]("orminstance.offsetPackageType")

// An ORM list call that takes its offset as a named option.
type optionSite struct {
	methods []string
	option  string
	isOrm   func(*ast.Node, *rule.Context) bool
}

// A call chain that sets the offset through a method of the same name.
type chainSite struct {
	method   string
	packages []string
}

var optionSites = [...]optionSite{
	{[]string{"findMany", "findFirst", "findFirstOrThrow"}, "skip", func(access *ast.Node, context *rule.Context) bool {
		name, _ := ormprisma.PrismaModelName(context.FS(), access.Name(), context.Checker)
		return name != ""
	}},
	{[]string{"find", "findAndCount"}, "skip", func(access *ast.Node, context *rule.Context) bool {
		return perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"typeorm"})
	}},
	{[]string{"findAll", "findAndCountAll"}, "offset", func(access *ast.Node, context *rule.Context) bool {
		return perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, ormresolverslibrary.SEQUELIZE_PACKAGES)
	}},
}
var chainSites = [...]chainSite{
	{"skip", []string{"mongoose", "typeorm", "mongodb"}},
	{"offset", []string{"typeorm", "drizzle-orm", "knex", "kysely", "objection", "@mikro-orm/knex", "@mikro-orm/sql"}},
}

func offsetArgumentAt(nodes []*ast.Node, index int) *ast.Node {
	if index < 0 || index >= len(nodes) {
		return nil
	}
	return tsx.Unreparse(nodes[index])
}

func optionValue(options *ast.Node, name string) *ast.Node {
	literal := sharedmisc.UnwrapExpression(options)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	property, unknown := coresyntaxast.EffectiveProperty(literal, name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown {
		return nil
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer())
	}
	return nil
}

func pgOffsetValues(call, access *ast.Node, context *rule.Context) []*ast.Node {
	arguments := tsx.Arguments(call)
	config := sharedmisc.UnwrapExpression(offsetArgumentAt(arguments, 0))
	if config == nil {
		return nil
	}
	second := offsetArgumentAt(arguments, 1)
	objectForm := ast.IsObjectLiteralExpression(config)
	text := config
	if objectForm {
		text = optionValue(config, "text")
	}
	sql := sharedmisc.UnwrapExpression(text)
	if sql == nil || !ast.IsStringLiteralLike(sql) || !offsetKeyword.Test(sql.Text()) {
		return nil
	}
	values := second
	if objectForm && (second == nil || len(context.Checker.GetCallSignatures(context.Checker.GetTypeAtLocation(second))) > 0) {
		values = optionValue(config, "values")
	}
	list := sharedmisc.UnwrapExpression(values)
	if list == nil || !ast.IsArrayLiteralExpression(list) {
		return nil
	}
	isPackageType := offsetPackageTypeCheckers.InFile(context, func() offsetPackageTypeCheck {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	if !isPackageType(tsx.Unreparse(access.Expression()), []string{"pg", "@types/pg", "pg-pool", "@types/pg-pool"}, []string{"Pool", "Client", "ClientBase", "PoolClient"}) {
		return nil
	}
	return PostgresOffsetBindings(sql.Text(), list.Elements())
}

// PostgresOffsetBindings resolves direct numeric offsets in the outer query and its subqueries.
func PostgresOffsetBindings(sql string, elements []*ast.Node) []*ast.Node {
	if len(elements) == 0 || !offsetKeyword.Test(sql) {
		return nil
	}
	// Only a spread up to the placeholder can change which argument is bound there.
	spread := slices.IndexFunc(elements, ast.IsSpreadElement)
	offsets := jskit.NewSet[*ast.Node]()
	for _, parameter := range sqlOffsetParameter.All(requestsql.StripSqlCommentsAndLiterals(sql, false, false, false)) {
		digits, ok := parameter.Group(1)
		if !ok {
			digits = parameter.Groups[2]
		}
		number, _ := jskit.ToNumber(digits)
		index := int(number - 1)
		binding := offsetArgumentAt(elements, index)
		if binding != nil && (spread < 0 || index < spread) && !ast.IsOmittedExpression(binding) {
			offsets.Add(binding)
		}
	}
	if offsets.Len() == 0 {
		return nil
	}
	return offsets.Values()
}

// A SQL statement can page both a subquery and its outer result.
func offsetValues(call *ast.Node, context *rule.Context) []*ast.Node {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return nil
	}
	if value := ormOffsetValue(call, access, context); value != nil {
		return []*ast.Node{value}
	}
	if access.Name().Text() == "query" {
		return pgOffsetValues(call, access, context)
	}
	return nil
}

func ormOffsetValue(call, access *ast.Node, context *rule.Context) *ast.Node {
	if site := libraryOffset(call, access, context); site != nil {
		if site.option == "" {
			return site.value
		}
		return optionValue(site.options, site.option)
	}
	method := access.Name().Text()
	for _, site := range chainSites {
		if site.method == method && perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, site.packages) {
			return offsetArgumentAt(tsx.Arguments(call), 0)
		}
	}
	for _, site := range optionSites {
		if slices.Contains(site.methods, method) {
			if site.isOrm(access, context) {
				return optionValue(relcore.ListOptionsArgument(call, access.Name(), context.Checker), site.option)
			}
			break
		}
	}
	return nil
}

func calleeText(call *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(call), sharedmisc.UnwrapExpression(call.Expression()))
}

func statusesOf(sources []model.InputSource, scope *ast.Node, context *rule.Context) []requestsql.BoundStatus {
	statuses := make([]requestsql.BoundStatus, len(sources))
	for index, source := range sources {
		statuses[index] = requestsql.BoundOf(source, scope, context)
	}
	return statuses
}

const skippedRows = "the database reads and discards every skipped row, so deep pages get slower the bigger the table grows. Cap the page or offset (`Math.min`, a `max` on the schema field) or page with a keyset cursor (`where id > lastId order by id limit n`, or Prisma `cursor`). Ignore if the table is small by construction."

func inputMessage(label string) string {
	return label + " comes from request input with no upper bound, so " + skippedRows
}

func literalMessage(label string, offset, maxOffset float64) string {
	return label + " is " + jskit.NumberToString(offset) + ", above " + jskit.NumberToString(maxOffset) + ", so " + skippedRows
}

func offsetLabel(access *ast.Node) string {
	return "The offset of " + access.Name().Text() + "()"
}

func literalOffset(value *ast.Node, context *rule.Context) (float64, bool) {
	raw := sharedmisc.UnwrapExpression(value)
	if ast.IsIdentifier(raw) && ast.IsShorthandPropertyAssignment(tsx.Parent(raw)) {
		symbol := context.Checker.GetShorthandAssignmentValueSymbol(tsx.Parent(raw))
		if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) || !ast.IsIdentifier(symbol.ValueDeclaration.Name()) {
			return 0, false
		}
		raw = symbol.ValueDeclaration.Name()
	}
	literal := raw
	if ast.IsIdentifier(raw) {
		literal = perfanalysis.InitializerOf(raw, context.Checker)
	}
	if literal != nil && ast.IsNumericLiteral(literal) {
		return jskit.ToNumber(literal.Text())
	}
	return 0, false
}

// CheckHandlerOffset is checkHandlerOffset. value is the TS Expression | Expression[]: a single expression is
// passed as a one-element slice (the TS flatMaps both the same way).
func CheckHandlerOffset(reportNode *ast.Node, label string, value []*ast.Node, handler *ast.Node, context *rule.Context) {
	input := requestsql.RequestInputOf(handler)
	var sources []model.InputSource
	for _, offset := range value {
		for _, source := range requestsql.TraceInputs(offset, handler, input) {
			sources = append(sources, source.InputSource)
		}
	}
	statuses := statusesOf(sources, handler, context)
	if slices.Contains(statuses, requestsql.BoundStatusUnbounded) {
		context.Report(reportNode, offsetRuleID, inputMessage(label), "", nil)
		return
	}
	if !slices.Contains(statuses, requestsql.BoundStatusUnknown) {
		return
	}
	const reason = "The request value is validated by a schema whose limit on this field could not be read."
	context.Report(reportNode, offsetRuleID, inputMessage(label), reason, nil)
}

var offsetNodeModules = jsre.MustCompile(`[\\/]node_modules[\\/]`, "")
var offsetNodeModulesInsensitive = jsre.MustCompile(`[\\/]node_modules[\\/]`, "i")

func isProjectFunction(declaration *ast.Node) bool {
	file := ast.GetSourceFileOfNode(declaration)
	return !file.IsDeclarationFile && !offsetNodeModules.Test(file.FileName()) && !requestsources.IsRequestHandler(declaration)
}

// Memoized per method, which every handler calling it would otherwise walk again.
func offsetsIn(method *ast.Node, context *rule.Context) []*ast.Node {
	cache := offsetsByChecker.InProgram(context.Program, func() map[*ast.Node][]*ast.Node { return make(map[*ast.Node][]*ast.Node) })
	if known, ok := cache[method]; ok {
		return known
	}
	var found []*ast.Node
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			found = append(found, offsetValues(node, context)...)
		}
		if !ast.IsFunctionLike(node) || node == method {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(method)
	cache[method] = found
	return found
}

// Only known numeric validation and metadata decorators. A custom validator,
// inherited field or transform may enforce a ceiling outside the visible body.
func lowerBoundOnly(field *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyDeclaration(field) {
		return false
	}
	owner := tsx.Parent(field).ClassLikeData()
	if owner != nil && owner.HeritageClauses != nil && len(owner.HeritageClauses.Nodes) > 0 {
		return false
	}
	if fieldType := tsx.DeclaredType(field); fieldType == nil || fieldType.Kind != ast.KindNumberKeyword {
		return false
	}
	minimum := false
	for _, decorator := range perfanalysis.DecoratorsOf(field) {
		call := perfanalysis.DecoratorCall(decorator)
		if call == nil {
			return false
		}
		binding := coresyntaxast.ResolveImportedBinding(call.Callee, typeChecker, nil)
		if binding == nil || binding.Exported == nil {
			return false
		}
		exported := *binding.Exported
		switch {
		case binding.Module == "class-validator":
			if exported == "Min" {
				minimum = true
			} else if exported != "IsInt" && exported != "IsOptional" {
				return false
			}
		case binding.Module == "class-transformer" && exported == "Type":
			factory := offsetArgumentAt(call.Args, 0)
			if len(call.Args) != 1 || !ast.IsArrowFunction(factory) || !coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(factory.Body()), "Number", typeChecker) {
				return false
			}
		case binding.Module == "@nestjs/swagger" && exported == "ApiPropertyOptional", binding.Module == "@nestjs/graphql" && exported == "Field":
		default:
			return false
		}
	}
	return minimum
}

func writeTarget(node *ast.Node) *ast.Node {
	if ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
		return sharedmisc.UnwrapExpression(node.AsBinaryExpression().Left)
	}
	var operator ast.Kind
	var operand *ast.Node
	switch node.Kind {
	case ast.KindPrefixUnaryExpression:
		expression := node.AsPrefixUnaryExpression()
		operator, operand = expression.Operator, expression.Operand
	case ast.KindPostfixUnaryExpression:
		expression := node.AsPostfixUnaryExpression()
		operator, operand = expression.Operator, expression.Operand
	}
	if operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken {
		return sharedmisc.UnwrapExpression(operand)
	}
	return nil
}

// Read-only tracing and authentication interceptors must not hide uncapped offsets.
func writesQuery(interceptor *ast.Node, typeChecker *checker.Checker) bool {
	implementation := perfanalysis.InitializerOf(interceptor, typeChecker)
	if implementation == nil {
		implementation = interceptor
	}
	if ast.IsNewExpression(implementation) {
		implementation = perfanalysis.InitializerOf(tsx.Unreparse(implementation.Expression()), typeChecker)
	}
	queryObject := func(target *ast.Node) bool {
		if name, _ := coresyntaxast.StaticMemberName(target); name == "query" {
			return true
		}
		if !ast.IsIdentifier(target) {
			return false
		}
		declaration := astkit.ValueDeclaration(target, typeChecker)
		if declaration != nil && ast.IsBindingElement(declaration) {
			key := declaration.PropertyNameOrName()
			return key != nil && ast.IsIdentifier(key) && key.Text() == "query"
		}
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
			return false
		}
		name, _ := coresyntaxast.StaticMemberName(tsx.Unreparse(declaration.Initializer()))
		return name == "query"
	}
	requestObject := func(target *ast.Node) bool {
		value := target
		if ast.IsIdentifier(target) {
			if declaration := astkit.ValueDeclaration(target, typeChecker); declaration != nil && ast.IsVariableDeclaration(declaration) {
				value = tsx.Unreparse(declaration.Initializer())
			}
		}
		if value == nil || !ast.IsCallExpression(value) {
			return false
		}
		name, _ := coresyntaxast.StaticMemberName(tsx.Unreparse(value.Expression()))
		return name == "getRequest"
	}
	assignsQuery := func(call *ast.Node) bool {
		callee := tsx.Unreparse(call.Expression())
		arguments := tsx.Arguments(call)
		name, _ := coresyntaxast.StaticMemberName(callee)
		if (!ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee)) || name != "assign" || !coresyntaxast.IsUnshadowedGlobal(tsx.Unreparse(callee.Expression()), "Object", typeChecker) || len(arguments) < 2 {
			return false
		}
		target := sharedmisc.UnwrapExpression(arguments[0])
		return queryObject(target) || (requestObject(target) && slices.ContainsFunc(arguments[1:], func(source *ast.Node) bool { return optionValue(source, "query") != nil }))
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) && assignsQuery(node) {
			return true
		}
		if target := writeTarget(node); target != nil {
			name, _ := coresyntaxast.StaticMemberName(target)
			if name == "query" || ((ast.IsPropertyAccessExpression(target) || ast.IsElementAccessExpression(target)) && queryObject(tsx.Unreparse(target.Expression()))) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return implementation != nil && visit(implementation)
}

var globalQueryTransforms = rule.NewKey[bool]("orminstance.globalQueryTransforms")

// A global pipe may clamp or replace the query before it reaches the handler.
func hasGlobalQueryTransform(context *rule.Context) bool {
	return globalQueryTransforms.InProgram(context.Program, func() bool {
		typeChecker := context.Checker
		validationPipe := func(pipe *ast.Node, useClass bool) bool {
			target := sharedmisc.UnwrapExpression(pipe)
			if !useClass {
				if !ast.IsNewExpression(target) {
					return false
				}
				target = tsx.Unreparse(target.Expression())
			}
			binding := coresyntaxast.ImportedMember(target, typeChecker)
			return binding != nil && binding.Module == "@nestjs/common" && binding.Exported != nil && *binding.Exported == "ValidationPipe"
		}
		transformsQuery := func(provider *ast.Node) bool {
			provider = tsx.Unreparse(provider)
			entry := perfanalysis.InitializerOf(provider, typeChecker)
			if entry == nil {
				entry = provider
			}
			if !ast.IsObjectLiteralExpression(entry) {
				return false
			}
			token := optionValue(entry, "provide")
			if token == nil {
				return false
			}
			binding := coresyntaxast.ImportedMember(token, typeChecker)
			name := ""
			if binding != nil && binding.Module == "@nestjs/core" {
				if binding.Exported != nil {
					name = *binding.Exported
				}
			} else if ast.IsStringLiteralLike(token) {
				name = token.Text()
			}
			implementation := optionValue(entry, "useClass")
			instance := optionValue(entry, "useValue")
			if name == "APP_PIPE" {
				if implementation != nil {
					return !validationPipe(implementation, true)
				}
				return instance == nil || !validationPipe(instance, false)
			}
			interceptor := implementation
			if interceptor == nil {
				interceptor = instance
			}
			return name == "APP_INTERCEPTOR" && interceptor != nil && writesQuery(interceptor, typeChecker)
		}
		moduleTransformsQuery := func(call *ast.Node) bool {
			binding := coresyntaxast.ImportedMember(tsx.Unreparse(call.Expression()), typeChecker)
			if binding == nil || binding.Module != "@nestjs/common" || binding.Exported == nil || *binding.Exported != "Module" {
				return false
			}
			providers := optionValue(offsetArgumentAt(tsx.Arguments(call), 0), "providers")
			if providers == nil {
				return false
			}
			list := perfanalysis.InitializerOf(providers, typeChecker)
			if list == nil {
				list = providers
			}
			return ast.IsArrayLiteralExpression(list) && slices.ContainsFunc(list.Elements(), transformsQuery)
		}
		var visit func(*ast.Node) bool
		visit = func(node *ast.Node) bool {
			if ast.IsCallExpression(node) {
				method, _ := coresyntaxast.StaticMemberName(tsx.Unreparse(node.Expression()))
				if method == "useGlobalPipes" && slices.ContainsFunc(tsx.Arguments(node), func(pipe *ast.Node) bool { return !validationPipe(pipe, false) }) {
					return true
				}
				if method == "useGlobalInterceptors" && slices.ContainsFunc(tsx.Arguments(node), func(value *ast.Node) bool { return writesQuery(tsx.Unreparse(value), typeChecker) }) {
					return true
				}
				if ast.IsDecorator(tsx.Parent(node)) && moduleTransformsQuery(node) {
					return true
				}
			}
			return tsx.ForEachChildUntil(node, visit)
		}
		for _, file := range context.Program.TS.SourceFiles() {
			if !file.IsDeclarationFile && !offsetNodeModulesInsensitive.Test(file.FileName()) && !sharedmisc.HasTestCaseFileName(file.FileName()) &&
				(strings.Contains(file.Text(), "useGlobalPipes") || strings.Contains(file.Text(), "useGlobalInterceptors") || strings.Contains(file.Text(), "providers")) && visit(file.AsNode()) {
				return true
			}
		}
		return false
	})
}

// decoratorMayRewriteQuery reports whether a method or class decorator may change the query before the handler reads it.
func decoratorMayRewriteQuery(decorator *ast.Node, typeChecker *checker.Checker) bool {
	call := tsx.Unreparse(decorator.Expression())
	if !ast.IsCallExpression(call) {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	member := coresyntaxast.ImportedMember(callee, typeChecker)
	if member == nil || member.Module != "@nestjs/common" {
		return ast.IsIdentifier(callee) && callee.Text() == "UsePipes"
	}
	return member.Exported != nil && (*member.Exported == "UsePipes" || (*member.Exported == "UseInterceptors" && slices.ContainsFunc(tsx.Arguments(call), func(value *ast.Node) bool { return writesQuery(tsx.Unreparse(value), typeChecker) })))
}

func directQueryOffset(argument, value, parameter, handler *ast.Node, typeChecker *checker.Checker) bool {
	method := tsx.Parent(parameter)
	if !coresyntaxast.HasFunctionBody(method) || !ast.IsIdentifier(argument) || !ast.IsIdentifier(parameter.Name()) || parameter.Initializer() != nil || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	input := astkit.ValueDeclaration(argument, typeChecker)
	if input == nil || !ast.IsParameterDeclaration(input) || tsx.Parent(input) != handler || !ast.IsIdentifier(input.Name()) || len(coresyntaxast.ReferencesOf(input.Name(), handler.Body(), typeChecker)) != 1 {
		return false
	}
	decorators := perfanalysis.DecoratorsOf(input)
	if len(decorators) != 1 {
		return false
	}
	query := perfanalysis.DecoratorCall(decorators[0])
	if query == nil {
		return false
	}
	binding := coresyntaxast.ResolveImportedBinding(query.Callee, typeChecker, nil)
	if binding == nil || binding.Module != "@nestjs/common" || binding.Exported == nil || *binding.Exported != "Query" {
		return false
	}
	for _, owner := range []*ast.Node{handler, tsx.Parent(handler)} {
		for _, decorator := range perfanalysis.DecoratorsOf(owner) {
			if decoratorMayRewriteQuery(decorator, typeChecker) {
				return false
			}
		}
	}
	uses := coresyntaxast.ReferencesOf(parameter.Name(), method.Body(), typeChecker)
	if len(query.Args) == 2 && ast.IsStringLiteralLike(tsx.Unreparse(query.Args[0])) {
		argumentPipe := sharedmisc.UnwrapExpression(query.Args[1])
		if ast.IsNewExpression(argumentPipe) {
			argumentPipe = tsx.Unreparse(argumentPipe.Expression())
		}
		pipe := coresyntaxast.ImportedMember(argumentPipe, typeChecker)
		return pipe != nil && pipe.Module == "@nestjs/common" && pipe.Exported != nil && *pipe.Exported == "ParseIntPipe" && len(uses) == 1 && uses[0] == value
	}
	if len(query.Args) > 0 || !ast.IsPropertyAccessExpression(value) {
		return false
	}
	receiver := tsx.Unreparse(value.Expression())
	if !ast.IsIdentifier(receiver) || !slices.Contains(uses, receiver) {
		return false
	}
	property := typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(argument), value.Name().Text())
	if property == nil || property.ValueDeclaration == nil || property.ValueDeclaration != astkit.ValueDeclaration(value.Name(), typeChecker) || !lowerBoundOnly(property.ValueDeclaration, typeChecker) {
		return false
	}
	// Allow the other pagination field in the same options object, never a call
	// that could mutate, validate or replace the incoming DTO.
	for _, reference := range uses {
		if reference == receiver {
			continue
		}
		access := tsx.Parent(reference)
		if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != reference || access.Name().Text() == value.Name().Text() {
			return false
		}
		assignment := tsx.Parent(access)
		if !ast.IsPropertyAssignment(assignment) || tsx.Unreparse(assignment.Initializer()) != access || tsx.Parent(assignment) != tsx.Parent(tsx.Parent(value)) {
			return false
		}
	}
	return true
}

// One hop: a service method that pages by an offset taken from its parameters, called with request
// input.
func checkOneHop(call, handler *ast.Node, context *rule.Context) {
	signature := context.Checker.GetResolvedSignature(call)
	if signature == nil {
		return
	}
	method := signature.Declaration()
	if method == nil || !coresyntaxast.HasFunctionBody(method) || !isProjectFunction(method) {
		return
	}
	parameters := tsx.Parameters(method)
	parameterInput := func(parameter, _ *ast.Node) (int, model.InputSchema, bool) {
		return slices.Index(parameters, parameter), model.InputSchema{}, true
	}
	for _, value := range offsetsIn(method, context) {
		methodSources := requestsql.TraceInputs(value, method, parameterInput)
		var open []requestsql.TracedInputSource[int]
		for _, source := range methodSources {
			if requestsql.BoundOf(source.InputSource, method, context) != requestsql.BoundStatusBounded {
				open = append(open, source)
			}
		}
		for _, source := range open {
			// TraceInputs keeps what parameterInput returned beside each source.
			parameterIndex := source.Extra
			arguments := tsx.Arguments(call)
			argument := offsetArgumentAt(arguments, parameterIndex)
			if argument == nil {
				continue
			}
			var requestSources []model.InputSource
			for _, input := range requestsql.TraceInputs(argument, handler, requestsql.RequestInputOf(handler)) {
				input.Name = source.Name
				requestSources = append(requestSources, input.InputSource)
			}
			if !slices.Contains(statusesOf(requestSources, handler, context), requestsql.BoundStatusUnbounded) {
				continue
			}
			message := "The offset applied by " + calleeText(call) + "() comes from request input without a visible upper bound along this call path. Check whether upstream middleware, guards or transforms enforce a maximum. Without a cap, " + skippedRows
			if !slices.ContainsFunc(arguments[:parameterIndex], ast.IsSpreadElement) && directQueryOffset(argument, value, parameters[parameterIndex], handler, context.Checker) && !hasGlobalQueryTransform(context) {
				context.Report(call, offsetRuleID, message, "", nil)
				return
			}
			const reason = "The offset is applied in a service method this request handler calls, so a limit applied inside it or by the caller could not be ruled out."
			context.Report(call, offsetRuleID, message, reason, nil)
			return
		}
	}
}

// OffsetPaginationCheck reports orm-deep-offset.
func OffsetPaginationCheck(call *ast.Node, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	values := offsetValues(call, context)
	handler := requestsources.EnclosingRequestHandler(call)
	if values == nil || !ast.IsPropertyAccessExpression(access) {
		if handler != nil {
			checkOneHop(call, handler, context)
		}
		return
	}
	for _, value := range values {
		literal, ok := literalOffset(value, context)
		if !ok {
			continue
		}
		literalSize := 1.0
		if access.Name().Text() == "page" {
			size := objectionPageSize(call, access, context)
			if size == nil {
				continue
			}
			literalSize, ok = literalOffset(size, context)
			if !ok && handler != nil && literal > 0 {
				CheckHandlerOffset(access.Name(), offsetLabel(access), []*ast.Node{size}, handler, context)
				return
			}
			if !ok {
				continue
			}
		}
		offset := literal * literalSize
		configuredMax := context.Scan.Policy.RuleOptions(offsetRuleID, perf.RelativeFile(context))["maxOffset"]
		maxOffset := float64(maxLiteralOffset)
		var limit *float64
		if json.Unmarshal(configuredMax, &limit) == nil && limit != nil {
			maxOffset = *limit
		}
		if offset > maxOffset {
			context.Report(access.Name(), offsetRuleID, literalMessage(offsetLabel(access), offset, maxOffset), "", nil)
			return
		}
	}
	if handler != nil {
		CheckHandlerOffset(access.Name(), offsetLabel(access), values, handler, context)
	}
}
