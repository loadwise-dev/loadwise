package ormtypeorm

import (
	"slices"
	"strings"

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
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A page-size expression of a list call, with the call that carries it.
type limitCall struct {
	call, value *ast.Node
}

// How a call sets its page size: the methods it applies to and the option that holds the size.
type limitOptionSite struct {
	methods []string
	option  string
	isOrm   func(access *ast.Node, context *rule.Context) bool
}

const RULE_ID = "unbounded-list-query"

var PG_PACKAGES = []string{"pg", "@types/pg", "pg-pool", "@types/pg-pool"}

var PG_RECEIVERS = []string{"Pool", "Client", "ClientBase", "PoolClient"}

var limitCallsByChecker = rule.NewKey[map[model.FunctionWithBody][]limitCall]("ormtypeorm.limitCallsByChecker")
var pageSizeNodeModules = jsre.MustCompile(`[\\/]node_modules[\\/]`, "")

// A method, a function, or a function assigned to a variable (export const list = async () => ...).
func isProjectFunction(declaration *ast.Node) bool {
	if ast.IsMethodDeclaration(declaration) || ast.IsFunctionDeclaration(declaration) {
		return true
	}
	parent := tsx.Parent(declaration)
	return (ast.IsArrowFunction(declaration) || ast.IsFunctionExpression(declaration)) &&
		parent != nil && ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == declaration
}

// CalledProjectMethod is calledProjectMethod: a project method with a body that is not itself a route, the one hop a
// handler's returned call is followed through. call is a CallExpression; the result is nil where TypeScript returns
// undefined.
func CalledProjectMethod(call *ast.Node, checker *checker.Checker) model.FunctionWithBody {
	signature := checker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	declaration := signature.Declaration()
	if declaration == nil || !isProjectFunction(declaration) {
		return nil
	}
	file := ast.GetSourceFileOfNode(declaration)
	if !hasBody(declaration) || file.IsDeclarationFile || pageSizeNodeModules.Test(file.FileName()) {
		return nil
	}
	if requestsources.IsRequestHandler(declaration) {
		return nil
	}
	return declaration
}

func hasBody(function *ast.Node) bool {
	return function.Body() != nil
}

// A page size read from request input with no upper cap lets one request ask for the whole table.
var sqlLimitParameter = jsre.MustCompile(`\blimit\s+\$(\d+)(?:\s*::\s*(?:int(?:eger|[248])?|bigint|smallint)\b)?(?=\s*(?:$|[);]|(?:offset|limit|for)\b))`, "i")
var sqlIDAny = jsre.MustCompile(`(?:^|\band\s+)(?:\w+\.)?_?id\s*=\s*any\s*\(\s*\$(\d+)\s*\)`, "i")
var limitOptionSites = []limitOptionSite{
	{
		methods: []string{"findMany"},
		option:  "take",
		isOrm: func(access *ast.Node, context *rule.Context) bool {
			name, ok := ormprisma.PrismaModelName(context.FS(), access.Name(), context.Checker)
			return ok && name != ""
		},
	},
	{
		methods: []string{"find", "findAndCount"},
		option:  "take",
		isOrm: func(access *ast.Node, context *rule.Context) bool {
			return perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"typeorm"})
		},
	},
	{
		methods: []string{"findAll", "findAndCountAll"},
		option:  "limit",
		isOrm: func(access *ast.Node, context *rule.Context) bool {
			return perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, ormresolverslibrary.SEQUELIZE_PACKAGES)
		},
	},
}

var limitChainSites = []struct {
	method   string
	packages []string
}{
	{"take", []string{"typeorm"}},
	{"limit", []string{"typeorm", "mongoose", "knex", "drizzle-orm", "kysely", "objection", "mongodb", "@mikro-orm/knex", "@mikro-orm/sql"}},
}

func optionValue(options *ast.Node, name string) (value *ast.Node, unknown bool) {
	literal := sharedmisc.UnwrapExpression(options)
	if literal == nil {
		return nil, false
	}
	if !ast.IsObjectLiteralExpression(literal) {
		return nil, true
	}
	property, unknown := coresyntaxast.EffectiveProperty(literal, name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown {
		return nil, unknown
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name(), false
	}
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer()), false
	}
	return nil, true
}

func pgLimitValue(call, access *ast.Node, context *rule.Context) *ast.Node {
	sql := sharedmisc.UnwrapExpression(astkit.Argument(call, 0))
	if sql == nil || !ast.IsStringLiteralLike(sql) || !sqlLimit.Test(sql.Text()) {
		return nil
	}
	list := sharedmisc.UnwrapExpression(astkit.Argument(call, 1))
	if list == nil || !ast.IsArrayLiteralExpression(list) ||
		!isPackageType(context, tsx.Unreparse(access.Expression()), PG_PACKAGES, PG_RECEIVERS) {
		return nil
	}
	return PostgresLimitBinding(sql.Text(), list.Elements())
}

func postgresBinding(parameter *jsre.Match, values []*ast.Node) *ast.Node {
	if parameter == nil {
		return nil
	}
	position, ok := jskit.ToNumber(parameter.Groups[1])
	if !ok || position < 1 || position > float64(len(values)) {
		return nil
	}
	// A spread following the placeholder cannot change which value was bound there.
	index := int(position) - 1
	if ast.IsOmittedExpression(values[index]) || slices.ContainsFunc(values[:index+1], ast.IsSpreadElement) {
		return nil
	}
	return tsx.Unreparse(values[index])
}

// PostgresLimitBinding resolves a page size on the returned rows, excluding unrelated subqueries.
func PostgresLimitBinding(sql string, values []*ast.Node) *ast.Node {
	if len(values) == 0 || !sqlLimit.Test(sql) {
		return nil
	}
	code := requestsql.StripSqlCommentsAndLiterals(sql, false, false, false)
	outer := code
	if strings.Contains(code, "(") {
		outer = withoutInnerQueries(code, false)
		if !sqlLimit.Test(outer) && soleDerivedSource.Test(outer) {
			outer = withoutInnerQueries(code, true)
		}
	}
	return postgresBinding(sqlLimitParameter.Exec(outer), values)
}

// PostgresIDList resolves the ID list only if the entire result is constrained by that filter.
func PostgresIDList(sql string, values []*ast.Node) *ast.Node {
	if len(values) == 0 || !strings.Contains(sql, "(") {
		return nil
	}
	code := requestsql.StripSqlCommentsAndLiterals(sql, false, true, false)
	outer := withoutInnerQueries(code, false)
	// A single UNION arm cannot constrain rows from the other arms.
	if sqlUnion.Test(outer) {
		return nil
	}
	match := sqlWhereClause.Exec(outer)
	if match == nil || sqlWidening.Test(match.Groups[1]) {
		return nil
	}
	return postgresBinding(sqlIDAny.Exec(unwrapSqlPredicate(match.Groups[1])), values)
}

func hasChainedCursorLimit(call *ast.Node) bool {
	current := call
	for {
		parent := tsx.Parent(current)
		if parent == nil {
			return false
		}
		if ast.IsParenthesizedExpression(parent) {
			current = parent
			continue
		}
		outer := tsx.Parent(parent)
		if ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == current &&
			outer != nil && ast.IsCallExpression(outer) && tsx.Unreparse(outer.Expression()) == parent {
			if parent.Name().Text() == "limit" {
				return true
			}
			current = outer
			continue
		}
		return false
	}
}

// LimitValue is limitValue: the expression holding the page size of a list call, or nil when the call does not set one.
// call is a CallExpression.
func LimitValue(call *ast.Node, context *rule.Context) *ast.Node {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return nil
	}
	method := access.Name().Text()
	if method == "query" {
		return pgLimitValue(call, access, context)
	}
	// The MongoDB driver's find(filter, { limit }).
	if method == "find" && perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"mongodb"}) {
		if hasChainedCursorLimit(call) {
			return nil
		}
		filter := astkit.Argument(call, 0)
		if filter != nil && mongoIdList(filter) == nil && filtersById(filter) {
			return nil
		}
		value, _ := optionValue(astkit.Argument(call, 1), "limit")
		return value
	}
	for _, site := range limitChainSites {
		if site.method == method && perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, site.packages) {
			return astkit.Argument(call, 0)
		}
	}
	for _, site := range limitOptionSites {
		if slices.Contains(site.methods, method) {
			if !site.isOrm(access, context) {
				return nil
			}
			value, _ := optionValue(relcore.ListOptionsArgument(call, access.Name(), context.Checker), site.option)
			return value
		}
	}
	return nil
}

func limitMessage(label string) string {
	return label + " comes from request input with no upper cap, so one request can ask for the whole table and the response, memory use and query time grow with it. Cap the page size (e.g. `Math.min(limit, 100)`, or a `max` on the schema field)."
}

func limitLabel(access *ast.Node) string {
	return "The page size of " + access.Name().Text() + "()"
}

// CheckHandlerPageSize is checkHandlerPageSize: the page size `value` of a query, reported on `reportNode` when it
// comes from request input.
func CheckHandlerPageSize(reportNode *ast.Node, label string, value *ast.Node, handler model.RequestHandlerFunction, context *rule.Context) {
	sources := requestsql.TraceInputs(value, handler, requestsql.RequestInputOf(handler))
	statuses := make([]requestsql.BoundStatus, 0, len(sources))
	for _, source := range sources {
		statuses = append(statuses, requestsql.BoundOf(source.InputSource, handler, context))
	}
	if slices.Contains(statuses, requestsql.BoundStatusUnbounded) {
		context.Report(reportNode, RULE_ID, limitMessage(label), "", nil)
		return
	}
	if !slices.Contains(statuses, requestsql.BoundStatusUnknown) {
		return
	}
	const reason = "The request value is validated by a schema whose limit on this field could not be read."
	context.Report(reportNode, RULE_ID, limitMessage(label), reason, nil)
}

// CheckHandlerLimit is checkHandlerLimit. access is a PropertyAccessExpression.
func CheckHandlerLimit(access *ast.Node, value *ast.Node, handler model.RequestHandlerFunction, context *rule.Context) {
	CheckHandlerPageSize(access.Name(), limitLabel(access), value, handler, context)
}

// CheckSearchWindow is checkSearchWindow. call is a CallExpression.
func CheckSearchWindow(call *ast.Node, handler model.RequestHandlerFunction, context *rule.Context) bool {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "search" {
		return false
	}
	owner, _ := requestnode.SearchClientOwner(access, &model.PerformanceRuleContext{Context: context})
	if owner != "Elasticsearch" {
		return false
	}
	options := astkit.Argument(call, 0)
	body, bodyUnknown := optionValue(options, "body")
	requestInput := requestsql.RequestInputOf(handler)
	for _, parameter := range []string{"size", "from"} {
		value, unknown := optionValue(options, parameter)
		if value == nil && !unknown && !bodyUnknown {
			value, unknown = optionValue(body, parameter)
		}
		if value == nil || unknown {
			continue
		}
		sources := requestsql.TraceInputs(value, handler, requestInput)
		if !slices.ContainsFunc(sources, func(source requestsql.TracedInputSource[struct{}]) bool {
			return requestsql.BoundOf(source.InputSource, handler, context) == requestsql.BoundStatusUnbounded
		}) {
			continue
		}
		suggestion := "Cap the size to a supported page size."
		if parameter == "from" {
			suggestion = "Cap the offset or use cursor pagination."
		}
		context.Report(value, RULE_ID, "Elasticsearch `"+parameter+"` comes from request input without a local upper bound. A large search window increases work on each shard. "+suggestion, "", nil)
	}
	return true
}

// Memoized per method, which every handler calling it would otherwise walk again.
func limitCallsIn(method model.FunctionWithBody, context *rule.Context) []limitCall {
	cache := limitCallsByChecker.InProgram(context.Program, func() map[model.FunctionWithBody][]limitCall {
		return make(map[model.FunctionWithBody][]limitCall)
	})
	if known, ok := cache[method]; ok {
		return known
	}
	var found []limitCall
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			if value := LimitValue(node, context); value != nil {
				found = append(found, limitCall{call: node, value: value})
			}
		}
		if !ast.IsFunctionLike(node) || node == method {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(method)
	cache[method] = found
	return found
}

// CheckLimitOneHop is checkLimitOneHop: one hop, a service method that sets its page size from a parameter, called with
// request input. call is a CallExpression.
func CheckLimitOneHop(call *ast.Node, method model.FunctionWithBody, handler model.RequestHandlerFunction, context *rule.Context) bool {
	if method == nil || len(call.Arguments()) == 0 || len(tsx.Parameters(method)) == 0 {
		return false
	}
	parameterInput := func(parameter, _ *ast.Node) (int, model.InputSchema, bool) {
		return slices.Index(tsx.Parameters(method), parameter), model.InputSchema{}, true
	}
	for _, site := range limitCallsIn(method, context) {
		var open []requestsql.TracedInputSource[int]
		for _, source := range requestsql.TraceInputs(site.value, method, parameterInput) {
			if requestsql.BoundOf(source.InputSource, method, context) != requestsql.BoundStatusBounded {
				open = append(open, source)
			}
		}
		for _, source := range open {
			argument := astkit.Argument(call, source.Extra)
			if argument == nil {
				continue
			}
			requestSources := requestsql.TraceInputs(argument, handler, requestsql.RequestInputOf(handler))
			if !slices.ContainsFunc(requestSources, func(input requestsql.TracedInputSource[struct{}]) bool {
				input.Name = source.Name
				return requestsql.BoundOf(input.InputSource, handler, context) == requestsql.BoundStatusUnbounded
			}) {
				continue
			}
			const reason = "The page size is applied in a service method this request handler calls, so a cap applied inside it or by the caller could not be ruled out."
			callee := sharedmisc.UnwrapExpression(call.Expression())
			label := "The page size applied by " + tsx.Text(ast.GetSourceFileOfNode(callee), callee) + "()"
			context.Report(call, RULE_ID, limitMessage(label), reason, nil)
			return true
		}
	}
	return false
}
