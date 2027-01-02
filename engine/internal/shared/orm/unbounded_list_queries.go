// A list query with no row limit whose rows are returned from a request handler: the response grows
// with the table.

package orm

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormtypeorm"
	requestnodeperf "github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestsequelize"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schemadrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ListQuery is a list query that has no row limit; `Top` is the call whose result is returned, `IdList` the ids it is
// matched against. The string and slice fields are empty where TypeScript has undefined.
type ListQuery struct {
	Label string
	// Top is a CallExpression.
	Top        *ast.Node
	ReportNode *ast.Node
	// The site fixer has no checker to distinguish Prisma and Drizzle findMany calls: "take" or "limit".
	RowLimitKey         string
	IdList              *ast.Node
	IntersectingIdLists []*ast.Node
	AlternativeIdLists  []*ast.Node
	Reason              string
	// AccountRows is set when the call reads the whole account table: no filter at all.
	AccountRows bool
	Reaches     func(handler model.RequestHandlerFunction) bool
}

// listRecogniser is ListRecogniser: call is a CallExpression and access its PropertyAccessExpression callee.
type listRecogniser func(call *ast.Node, access *ast.Node, context *rule.Context) *ListQuery

// builderChain is BuilderChain: the method steps and string arguments of one builder chain. The TypeScript Set of
// methods is only tested for membership.
type builderChain struct {
	methods map[string]bool
	strings []string
	root    *ast.Node
}

var typeormListMethods = map[string]bool{"find": true, "findBy": true, "findAndCount": true, "findAndCountBy": true}

// The `...By` forms take the filter itself instead of options with a `where`.
var typeormFilterMethods = map[string]bool{"findBy": true, "findAndCountBy": true}
var sequelizeListMethods = map[string]bool{"findAll": true, "findAndCountAll": true}

// The SQL and MongoDB drivers re-export their own managers, such as `SqlEntityManager` as
// `EntityManager` from `@mikro-orm/postgresql`.
var mikroOrmManagers = []string{"EntityManager", "SqlEntityManager", "MongoEntityManager"}
var mikroOrmRepositories = []string{"EntityRepository"}
var builderLimits = map[string]bool{"take": true, "limit": true}
var drizzleSelects = map[string]bool{"select": true, "selectDistinct": true}
var drizzleChainSteps = map[string]bool{
	"where":     true,
	"orderBy":   true,
	"leftJoin":  true,
	"rightJoin": true,
	"innerJoin": true,
	"fullJoin":  true,
	"$dynamic":  true,
	"for":       true,
	"groupBy":   true,
	"having":    true,
	"limit":     true,
	"offset":    true,
}
var aggregates = map[string]bool{"count": true, "sum": true, "avg": true, "min": true, "max": true, "countDistinct": true}

// Service queries are only judged by their text: catalogs and per-parent child lists look the same
// as large tables.
const serviceQueryReason = "The query is in a service method a handler returns, so how large the table is and whether paging is applied upstream could not be checked."
const idListReason = "The id list comes from request input and no size cap on it was found; a cap applied by the caller or a validation layer could not be ruled out."

var builderPinnedRow = jsre.MustCompile(`(?:^|\.)id\s*=\s*:`, "i")

// A spread or dynamic key can supply a cap that is invisible at this site.
func lacksLimit(options *ast.Node, limitName string) bool {
	if options == nil {
		return true
	}
	literal := sharedmisc.UnwrapExpression(options)
	if !ast.IsObjectLiteralExpression(literal) {
		return false
	}
	for _, property := range literal.Properties() {
		name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !known || name == limitName {
			return false
		}
	}
	return true
}

// prismaModelFound is `prismaModelName(name, checker)` read as a condition.
func prismaModelFound(name *ast.Node, context *rule.Context) bool {
	modelName, ok := ormprisma.PrismaModelName(context.FS(), name, context.Checker)
	return ok && modelName != ""
}

// querySiteTable is `querySite(call, checker)?.table`.
func querySiteTable(call *ast.Node, context *rule.Context) *model.SchemaTable {
	if site := ormprisma.QuerySite(context.FS(), call, context.Checker); site != nil {
		return site.Table
	}
	return nil
}

// hasNoFilter reports list options that can carry no filter. The shorthand `{ where }` declares one too.
func hasNoFilter(options *ast.Node) bool {
	if options == nil {
		return true
	}
	literal := sharedmisc.UnwrapExpression(options)
	return ast.IsObjectLiteralExpression(literal) && !slices.ContainsFunc(literal.Properties(), func(property *ast.Node) bool {
		name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		return !known || name == "where"
	})
}

// isAccountPrismaModel reports the model people sign in with, which gains a row with each user. Settings and catalog
// tables, which an unfiltered query also reads whole, do not.
func isAccountPrismaModel(name *ast.Node, context *rule.Context) bool {
	modelName, ok := ormprisma.PrismaModelName(context.FS(), name, context.Checker)
	return ok && ormprisma.IsAccountModel(context, modelName)
}

func prismaList(call *ast.Node, access *ast.Node, context *rule.Context) *ListQuery {
	if access.Name().Text() != "findMany" || !prismaModelFound(access.Name(), context) {
		return nil
	}
	options := astkit.Argument(call, 0)
	if !lacksLimit(options, "take") {
		return nil
	}
	table := querySiteTable(call, context)
	where := perfanalysis.ObjectProperty(sharedmisc.UnwrapExpression(options), "where")
	if pinsUniqueRow(context, where, table) {
		return nil
	}
	return &ListQuery{
		Label:       "findMany()",
		Top:         call,
		ReportNode:  access.Name(),
		RowLimitKey: "take",
		IdList:      idListOf(context, where, table),
		AccountRows: hasNoFilter(options) && isAccountPrismaModel(access.Name(), context),
	}
}

func typeormFind(call *ast.Node, access *ast.Node, context *rule.Context) *ListQuery {
	method := access.Name().Text()
	if !typeormListMethods[method] || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, typeormPackages) {
		return nil
	}
	first := tsx.Unreparse(relcore.ListOptionsArgument(call, access.Name(), context.Checker))
	site := ormprisma.QuerySite(context.FS(), call, context.Checker)
	if site == nil {
		return nil
	}
	byFilter := typeormFilterMethods[method]
	var where *ast.Node
	if byFilter {
		where = first
	} else {
		where = perfanalysis.ObjectProperty(sharedmisc.UnwrapExpression(first), "where")
	}
	if !byFilter && !lacksLimit(first, "take") {
		return nil
	}
	if pinsUniqueRow(context, where, site.Table) {
		return nil
	}
	return &ListQuery{
		Label:      access.Name().Text() + "()",
		Top:        call,
		ReportNode: access.Name(),
		IdList:     idListOf(context, where, site.Table),
		// The `...By` forms take the filter itself, so only an absent one reads every row.
		AccountRows: ormprisma.IsAccountTable(site.Table) && (!byFilter && hasNoFilter(first) || byFilter && first == nil),
	}
}

// `group` makes the rows one per group, so it is not judged.
func sequelizeList(call *ast.Node, access *ast.Node, context *rule.Context) *ListQuery {
	method := access.Name().Text()
	if !sequelizeListMethods[method] || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, ormresolverslibrary.SEQUELIZE_PACKAGES) {
		return nil
	}
	options := astkit.Argument(call, 0)
	if !lacksLimit(options, "limit") || perfanalysis.ObjectProperty(sharedmisc.UnwrapExpression(options), "group") != nil {
		return nil
	}
	where := perfanalysis.ObjectProperty(sharedmisc.UnwrapExpression(options), "where")
	arrayIdList := sequelizeArrayIdList(context, where)
	if arrayIdList == nil && pinsUniqueRow(context, where, nil) {
		return nil
	}
	idList := idListOf(context, where, nil)
	if idList == nil {
		idList = arrayIdList
	}
	list := &ListQuery{Label: method + "()", Top: call, ReportNode: access.Name(), IdList: idList}
	list.AccountRows = method == "findAll" && options == nil && unscopedSequelizeAccounts(access.Expression(), context)
	return list
}

// Sequelize query sites attach tables to conditions, so an unfiltered read
// needs the model itself. A default scope or find hook can still limit it.
func unscopedSequelizeAccounts(receiver *ast.Node, context *rule.Context) bool {
	table := schemadrizzle.SequelizeTableOf(receiver, context.Checker)
	if table == nil || (table.Complete != nil && !*table.Complete) || !ormprisma.IsAccountTable(table) {
		return false
	}
	declarations := perfanalysis.SymbolDeclarations(receiver, context.Checker)
	if len(declarations) != 1 || !ast.IsClassDeclaration(declarations[0]) || declarations[0].Name() == nil {
		return false
	}
	name := declarations[0].Name()
	initialized := false
	for _, reference := range coresyntaxast.ReferencesOf(name, ast.GetSourceFileOfNode(name).AsNode(), context.Checker) {
		member := tsx.Parent(sharedmisc.OutermostExpression(reference))
		method, known := coresyntaxast.StaticMemberName(member)
		if !known {
			continue
		}
		call := tsx.Parent(sharedmisc.OutermostExpression(member))
		switch method {
		case "addScope", "beforeFind", "beforeFindAfterExpandIncludeAll", "beforeFindAfterOptions", "afterFind":
			return false
		case "addHook":
			if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) == 0 {
				return false
			}
			event := tsx.Arguments(call)[0]
			if !ast.IsStringLiteralLike(event) || strings.Contains(event.Text(), "Find") {
				return false
			}
		case "init":
			if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 2 {
				return false
			}
			options := perfanalysis.ScopeEvidence().Fields(tsx.Arguments(call)[1])
			if options == nil || options.Has("defaultScope") || options.Has("hooks") {
				return false
			}
			initialized = true
		}
	}
	return initialized
}

func isMikroOrmKeyList(where *ast.Node) bool {
	filter := sharedmisc.UnwrapExpression(where)
	// An array of filter objects is an OR, which can match more rows than it has elements.
	if filter == nil || !ast.IsArrayLiteralExpression(filter) {
		return false
	}
	for _, element := range filter.Elements() {
		value := sharedmisc.UnwrapExpression(tsx.Unreparse(element))
		if ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) || ast.IsBigIntLiteral(value) {
			continue
		}
		if ast.IsPrefixUnaryExpression(value) {
			prefix := value.AsPrefixUnaryExpression()
			if (prefix.Operator == ast.KindMinusToken || prefix.Operator == ast.KindPlusToken) && ast.IsNumericLiteral(tsx.Unreparse(prefix.Operand)) {
				continue
			}
		}
		return false
	}
	return true
}

func mikroOrmList(call *ast.Node, access *ast.Node, context *rule.Context) *ListQuery {
	method := access.Name().Text()
	if method != "find" && method != "findAll" {
		return nil
	}
	if owner := relcore.MethodOwner(access.Name(), context.Checker); owner == nil || *owner != "MikroORM" {
		return nil
	}
	receiver := tsx.Unreparse(access.Expression())
	manager := isPackageType(context, receiver, ormresolverslibrary.MIKRO_ORM_PACKAGES, mikroOrmManagers)
	if !manager && !isPackageType(context, receiver, ormresolverslibrary.MIKRO_ORM_PACKAGES, mikroOrmRepositories) {
		return nil
	}
	parameters := tsx.Arguments(call)
	if manager {
		if len(parameters) > 0 {
			parameters = parameters[1:]
		}
	}
	parameterAt := func(index int) *ast.Node {
		if index >= len(parameters) {
			return nil
		}
		return tsx.Unreparse(parameters[index])
	}
	optionsIndex := 0
	if method == "find" {
		optionsIndex = 1
	}
	options := parameterAt(optionsIndex)
	if !lacksLimit(options, "limit") {
		return nil
	}
	var where *ast.Node
	if method == "find" {
		where = parameterAt(0)
	} else {
		where = perfanalysis.ObjectProperty(sharedmisc.UnwrapExpression(options), "where")
	}
	table := querySiteTable(call, context)
	if isMikroOrmKeyList(where) || pinsUniqueRow(context, where, table) {
		return nil
	}
	return &ListQuery{Label: method + "()", Top: call, ReportNode: access.Name(), IdList: idListOf(context, where, table)}
}

func drizzleRelationalList(call *ast.Node, access *ast.Node, context *rule.Context) *ListQuery {
	if !requestsequelize.IsDrizzleRelationalList(access.Name(), context.Checker) || !lacksLimit(astkit.Argument(call, 0), "limit") {
		return nil
	}
	where := sharedmisc.UnwrapExpression(perfanalysis.ObjectProperty(sharedmisc.UnwrapExpression(astkit.Argument(call, 0)), "where"))
	if where != nil && drizzleConditionPins(context, where) {
		return nil
	}
	var idList *ast.Node
	if where != nil {
		idList = drizzleConditionIdList(context, where)
	}
	return &ListQuery{
		Label:       "findMany()",
		Top:         call,
		ReportNode:  access.Name(),
		RowLimitKey: "limit",
		IdList:      idList,
	}
}

func pinsDocumentId(context *rule.Context, filter *ast.Node) bool {
	literal := sharedmisc.UnwrapExpression(filter)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return false
	}
	for _, property := range literal.Properties() {
		if ast.IsShorthandPropertyAssignment(property) {
			if property.Name().Text() == "_id" {
				return true
			}
			continue
		}
		if ast.IsPropertyAssignment(property) && propertyNameOf(property) == "_id" &&
			isBoundedValue(tsx.Unreparse(property.Initializer()), context) {
			return true
		}
	}
	return false
}

func mongooseList(call *ast.Node, access *ast.Node, context *rule.Context) *ListQuery {
	if access.Name().Text() != "find" || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"mongoose"}) {
		return nil
	}
	filter, options := astkit.Argument(call, 0), astkit.Argument(call, 2)
	if !lacksLimit(options, "limit") || pinsDocumentId(context, filter) {
		return nil
	}
	top := call
	var chainedIdList *ast.Node
	for {
		parent := tsx.Parent(top)
		if parent == nil || !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != top {
			break
		}
		stepCall := tsx.Parent(parent)
		if stepCall == nil || !ast.IsCallExpression(stepCall) || !mongooseChainSteps[parent.Name().Text()] {
			break
		}
		step := parent.Name().Text()
		stepArgument := astkit.Argument(stepCall, 0)
		if step == "limit" {
			return nil
		}
		// Bounds supplied through chained modifiers: `.where({ _id })` and `.setOptions({ limit })`.
		if step == "where" && pinsDocumentId(context, stepArgument) {
			return nil
		}
		if step == "where" {
			stepIdList := idListOf(context, stepArgument, nil)
			// A repeated id-list predicate replaces the earlier one in Mongoose; the effective list is unclear, so stay silent.
			if stepIdList != nil && (chainedIdList != nil || idListOf(context, filter, nil) != nil) {
				return nil
			}
			if chainedIdList == nil {
				chainedIdList = stepIdList
			}
		}
		if step == "setOptions" && !lacksLimit(stepArgument, "limit") {
			return nil
		}
		top = stepCall
	}
	idList := idListOf(context, filter, nil)
	if idList == nil {
		idList = chainedIdList
	}
	return &ListQuery{Label: "find()", Top: top, ReportNode: access.Name(), IdList: idList}
}

func chainSteps(expression *ast.Node) builderChain {
	chain := builderChain{methods: map[string]bool{}, strings: []string{}}
	current := sharedmisc.UnwrapExpression(expression)
	for ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(callee(current)) {
		chain.methods[callee(current).Name().Text()] = true
		for _, argument := range tsx.Arguments(current) {
			if ast.IsStringLiteralLike(argument) {
				chain.strings = append(chain.strings, argument.Text())
			}
		}
		current = sharedmisc.UnwrapExpression(tsx.Unreparse(callee(current).Expression()))
	}
	chain.root = current
	return chain
}

func declarationsNamed(scope *ast.Node, name string) []*ast.Node {
	declared := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && node.Name().Text() == name {
			declared = append(declared, node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return declared
}

// Builder steps made on a local after its declaration, such as `qb.take(limit)` under an `if`.
func stepsOnLocal(name string, scope *ast.Node) []builderChain {
	steps := []builderChain{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			chain := chainSteps(node)
			if ast.IsIdentifier(chain.root) && chain.root.Text() == name {
				steps = append(steps, chain)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return steps
}

// builderSteps is the steps of a builder chain, following one local variable; ok is false when the builder comes from
// elsewhere (undefined in TypeScript).
func builderSteps(expression *ast.Node, call *ast.Node) (methods map[string]bool, texts []string, ok bool) {
	chain := chainSteps(expression)
	steps := []builderChain{chain}
	if !chain.methods["createQueryBuilder"] && ast.IsIdentifier(chain.root) {
		owner := tsx.FindAncestor(call, requestsources.IsFunctionLikeDeclaration)
		var scope *ast.Node
		if owner != nil {
			scope = owner.Body()
		}
		if scope == nil {
			return nil, nil, false
		}
		declared := declarationsNamed(scope, chain.root.Text())
		if len(declared) != 1 || declared[0].Initializer() == nil {
			return nil, nil, false
		}
		steps = append(steps, chainSteps(tsx.Unreparse(declared[0].Initializer())))
		steps = append(steps, stepsOnLocal(chain.root.Text(), scope)...)
	}
	methods = map[string]bool{}
	for _, step := range steps {
		for method := range step.methods {
			methods[method] = true
		}
	}
	if !methods["createQueryBuilder"] {
		return nil, nil, false
	}
	texts = []string{}
	for _, step := range steps {
		texts = append(texts, step.strings...)
	}
	return methods, texts, true
}

func typeormBuilder(call *ast.Node, access *ast.Node, context *rule.Context) *ListQuery {
	if access.Name().Text() != "getMany" || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, typeormPackages) {
		return nil
	}
	methods, texts, ok := builderSteps(tsx.Unreparse(access.Expression()), call)
	if !ok {
		return nil
	}
	for method := range methods {
		if builderLimits[method] {
			return nil
		}
	}
	for _, text := range texts {
		if builderPinnedRow.Test(text) {
			return nil
		}
	}
	return &ListQuery{Label: "getMany()", Top: call, ReportNode: access.Name()}
}

func isAggregateSelect(selectCall *ast.Node) bool {
	aggregate := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) && ast.IsIdentifier(callee(node)) && aggregates[callee(node).Text()] {
			aggregate = true
		}
		tsx.ForEachChild(node, visit)
	}
	visit(selectCall)
	return aggregate
}

func drizzleList(call *ast.Node, access *ast.Node, context *rule.Context) *ListQuery {
	if access.Name().Text() != "from" {
		return nil
	}
	selectCall := sharedmisc.UnwrapExpression(tsx.Unreparse(access.Expression()))
	if !ast.IsCallExpression(selectCall) || !ast.IsPropertyAccessExpression(callee(selectCall)) {
		return nil
	}
	selectAccess := callee(selectCall)
	if !drizzleSelects[selectAccess.Name().Text()] {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), selectAccess, context.Checker, drizzlePackages) || isAggregateSelect(selectCall) {
		return nil
	}
	top := call
	steps := map[string]*ast.Node{}
	for {
		parent := tsx.Parent(top)
		if parent == nil || !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != top {
			break
		}
		stepCall := tsx.Parent(parent)
		if stepCall == nil || !ast.IsCallExpression(stepCall) || !drizzleChainSteps[parent.Name().Text()] {
			break
		}
		steps[parent.Name().Text()] = stepCall
		top = stepCall
	}
	if steps["limit"] != nil || steps["groupBy"] != nil {
		return nil
	}
	if drizzlePinsUniqueRow(context, steps["where"]) {
		return nil
	}
	return &ListQuery{
		Label:      "select().from()",
		Top:        top,
		ReportNode: access.Name(),
		IdList:     drizzleIdList(context, steps["where"]),
	}
}

func pgList(call *ast.Node, access *ast.Node, context *rule.Context) *ListQuery {
	if access.Name().Text() != "query" || !isPackageType(context, tsx.Unreparse(access.Expression()), ormtypeorm.PG_PACKAGES, ormtypeorm.PG_RECEIVERS) {
		return nil
	}
	text := sharedmisc.UnwrapExpression(astkit.Argument(call, 0))
	if text == nil || !ast.IsStringLiteralLike(text) || !ormtypeorm.IsUnboundedSelect(text.Text(), "") {
		return nil
	}
	values := sharedmisc.UnwrapExpression(astkit.Argument(call, 1))
	var idList *ast.Node
	if values != nil && ast.IsArrayLiteralExpression(values) {
		idList = ormtypeorm.PostgresIDList(text.Text(), values.Elements())
	}
	return &ListQuery{Label: "SELECT without LIMIT", Top: call, ReportNode: access.Name(), IdList: idList}
}

// builderRecogniser adapts an ormtypeorm.BuilderListRecogniser, whose result is shaped like a ListQuery without the
// row limit key.
func builderRecogniser(recognise ormtypeorm.BuilderListRecogniser) listRecogniser {
	return func(call *ast.Node, access *ast.Node, context *rule.Context) *ListQuery {
		return listQueryOfBuilder(recognise(call, access, context))
	}
}

func listQueryOfBuilder(query *ormtypeorm.BuilderListQuery) *ListQuery {
	if query == nil {
		return nil
	}
	return &ListQuery{
		Label:               query.Label,
		Top:                 query.Top,
		ReportNode:          query.ReportNode,
		IdList:              query.IdList,
		IntersectingIdLists: query.IntersectingIdLists,
		AlternativeIdLists:  query.AlternativeIdLists,
		Reason:              query.Reason,
		Reaches:             query.Reaches,
	}
}

// recognisers is `recognisers` of the TypeScript, in its order; it holds no state, so it is built per call.
func recognisers() []listRecogniser {
	list := []listRecogniser{
		prismaList,
		typeormFind,
		typeormBuilder,
		drizzleList,
		drizzleRelationalList,
		pgList,
		sequelizeList,
		mikroOrmList,
		mongooseList,
	}
	for _, recognise := range ormtypeorm.BuilderListRecognisers {
		list = append(list, builderRecogniser(recognise))
	}
	return list
}

func recognised(call *ast.Node, context *rule.Context) *ListQuery {
	access := callee(call)
	if !ast.IsPropertyAccessExpression(access) {
		return listQueryOfBuilder(ormtypeorm.KnexTableList(call, context))
	}
	for _, recognise := range recognisers() {
		if list := recognise(call, access, context); list != nil {
			return list
		}
	}
	return nil
}

func handlerLabel(handler *ast.Node) (string, bool) {
	name := handler.Name()
	if name != nil && ast.IsIdentifier(name) && name.Text() != "" {
		return "the request handler " + name.Text() + "()", true
	}
	return "a request handler", false
}

func message(label string, exposure string) string {
	return label + " has no row limit and its rows are returned from " + exposure + ", so the response, memory use and query time grow with the table. Add paging (`take`/`limit` with a stable order, or a cursor) and cap the page size. Ignore if the table is small by construction."
}

func definedNames(names []*string) []string {
	defined := []string{}
	for _, name := range names {
		if name != nil && *name != "" {
			defined = append(defined, *name)
		}
	}
	return defined
}

// serviceQuery is ServiceQuery: a list query in a service method whose rows the method returns.
type serviceQuery struct {
	node *ast.Node
	list *ListQuery
}

// The service queries of each method of a program, which every handler calling the method would otherwise walk again.
var serviceQueriesByChecker = rule.NewKey[map[model.FunctionWithBody][]serviceQuery]("O-perf-orm.serviceQueriesByChecker")

// The handler call that first reported each service query of a program. The finding sits on the
// query, so other handlers that reach it stay quiet, while a second analysis of the same handler
// (the editor rescanning a file) reports it again.
var serviceQueryReporters = rule.NewKey[map[*ast.Node]*ast.Node]("O-perf-orm.serviceQueryReporters")

func listReachesResponse(list *ListQuery, handler model.RequestHandlerFunction) bool {
	if list.Reaches != nil {
		return list.Reaches(handler)
	}
	return requestsources.ReachesResponse(list.Top, handler)
}

func claimsServiceQuery(node *ast.Node, call *ast.Node, context *rule.Context) bool {
	reporters := serviceQueryReporters.InProgram(context.Program, func() map[*ast.Node]*ast.Node {
		return map[*ast.Node]*ast.Node{}
	})
	reporter, known := reporters[node]
	if !known {
		reporter = call
		context.Program.Claim(node)
	}
	reporters[node] = reporter
	return reporter == call
}

// Memoized per method, which every handler calling it would otherwise walk again.
func serviceQueries(method model.FunctionWithBody, context *rule.Context) []serviceQuery {
	cache := serviceQueriesByChecker.InProgram(context.Program, func() map[model.FunctionWithBody][]serviceQuery {
		return map[model.FunctionWithBody][]serviceQuery{}
	})
	if known, ok := cache[method]; ok {
		return known
	}
	queries := []serviceQuery{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		var list *ListQuery
		if ast.IsCallExpression(node) {
			list = recognised(node, context)
		}
		if ast.IsCallExpression(node) && list != nil && listReachesResponse(list, method) {
			queries = append(queries, serviceQuery{node: node, list: list})
		}
		// Callbacks inside the method do not return to the handler.
		if !ast.IsFunctionLike(node) {
			tsx.ForEachChild(node, visit)
		}
	}
	if body := method.Body(); body != nil {
		visit(body)
	}
	cache[method] = queries
	return queries
}

type serviceQueryReport struct {
	node    *ast.Node
	list    *ListQuery
	call    *ast.Node
	handler model.RequestHandlerFunction
	context *rule.Context
}

func reportServiceQuery(report serviceQueryReport) {
	file := ast.GetSourceFileOfNode(report.node)
	line, character := tsx.ECMALineAndCharacter(file, tsx.Start(file, report.list.ReportNode))
	if report.context.Scan.ProofOnly(ormtypeorm.RULE_ID) && !servicePeerLines(report.context, file)[line] {
		return
	}
	if !claimsServiceQuery(report.node, report.call, report.context) {
		return
	}
	handler, named := handlerLabel(report.handler)
	exposure := handler + ", which returns this method's result"
	// The finding is placed on the query itself, which lives in another file than the handler being
	// scanned.
	details := rule.NewObject().
		Set("file", file.FileName()).
		Set("line", line+1).
		Set("column", character+1).
		SetIf(report.list.RowLimitKey != "", "rowLimitKey", report.list.RowLimitKey)
	reported := len(report.context.Findings())
	report.context.Report(report.call, ormtypeorm.RULE_ID, message(report.list.Label, exposure), serviceQueryReason, details)
	for _, finding := range report.context.Findings()[reported:] {
		finding.Claim = report.node
		if report.list.RowLimitKey == "take" {
			site := []any{report.list.Label, report.node.Pos(), report.node.End()}
			finding.SetPlan(model.ServiceQueryPlan, rule.NewObject().Set("site", site).Set("named", named))
		}
	}
}

type serviceIdListCheck struct {
	call    *ast.Node
	method  model.FunctionWithBody
	handler model.RequestHandlerFunction
	context *rule.Context
}

// An id list a service method reads from its parameters is as long as the argument the handler
// passes, so the cap is looked for on the request input and in the method. The finding sits on the
// handler's call, where the input arrives.
func idListsOf(list *ListQuery) []*ast.Node {
	if list.IntersectingIdLists != nil {
		return list.IntersectingIdLists
	}
	if list.IdList != nil {
		return []*ast.Node{list.IdList}
	}
	return []*ast.Node{}
}

// A literal's non-spread elements add a fixed number of IDs.
func listInputs(expression *ast.Node, context *rule.Context) []*ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	array := value
	if ast.IsIdentifier(value) {
		initializer := sharedmisc.ConstInitializer(value, context.Checker)
		if initializer == nil {
			initializer = value
		}
		array = sharedmisc.UnwrapExpression(initializer)
	}
	if !ast.IsArrayLiteralExpression(array) {
		return []*ast.Node{expression}
	}
	inputs := []*ast.Node{}
	for _, element := range array.Elements() {
		if ast.IsSpreadElement(element) {
			inputs = append(inputs, tsx.Unreparse(element.Expression()))
		}
	}
	return inputs
}

func serviceListIsUncapped(check serviceIdListCheck, idList *ast.Node) bool {
	parameterInput := func(parameter, _ *ast.Node) (int, model.InputSchema, bool) {
		return slices.Index(tsx.Parameters(check.method), parameter), model.InputSchema{}, true
	}
	listName := requestsql.LeafName(idList)
	var sources []requestsql.TracedInputSource[int]
	for _, value := range listInputs(idList, check.context) {
		sources = append(sources, requestsql.TraceInputs(value, check.method, parameterInput)...)
	}
	for _, source := range sources {
		argument := astkit.Argument(check.call, source.Extra)
		if argument == nil || hasLengthCheck(definedNames([]*string{source.Name, listName}), check.method, idList, check.context.Checker) {
			continue
		}
		if requestListIsUncapped(argument, check.handler, check.context) {
			return true
		}
	}
	return false
}

type serviceListQueryCheck struct {
	node    *ast.Node
	list    *ListQuery
	call    *ast.Node
	method  model.FunctionWithBody
	handler model.RequestHandlerFunction
	context *rule.Context
}

// everyUncapped is `idLists.length > 0 && idLists.every(isUncapped)`.
func everyUncapped(idLists []*ast.Node, isUncapped func(idList *ast.Node) bool) bool {
	return len(idLists) > 0 && !slices.ContainsFunc(idLists, func(idList *ast.Node) bool { return !isUncapped(idList) })
}

func reportServiceListQuery(check serviceListQueryCheck) {
	altLists := check.list.AlternativeIdLists
	idLists := idListsOf(check.list)
	if len(altLists) == 0 && len(idLists) == 0 {
		reportServiceQuery(serviceQueryReport{node: check.node, list: check.list, call: check.call, handler: check.handler, context: check.context})
		return
	}
	isUncapped := func(idList *ast.Node) bool {
		return serviceListIsUncapped(serviceIdListCheck{call: check.call, method: check.method, handler: check.handler, context: check.context}, idList)
	}
	if slices.ContainsFunc(altLists, isUncapped) || everyUncapped(idLists, isUncapped) {
		check.context.Report(check.call, ormtypeorm.RULE_ID, idListMessage(check.list.Label), idListReason, nil)
	}
}

func checkOneHop(call *ast.Node, method model.FunctionWithBody, handler model.RequestHandlerFunction, context *rule.Context) {
	if method == nil || acceptsPaging(method) || !requestsources.ReachesResponse(call, handler) {
		return
	}
	for _, query := range serviceQueries(method, context) {
		reportServiceListQuery(serviceListQueryCheck{node: query.node, list: query.list, call: call, method: method, handler: handler, context: context})
	}
}

func idListMessage(label string) string {
	return label + " filters by an id list taken from request input with no size cap, so one request can send ids for the whole table and the response, memory use and query time grow with it. Cap the list length (for example reject more than 100 ids)."
}

func requestListIsUncapped(idList *ast.Node, handler model.RequestHandlerFunction, context *rule.Context) bool {
	listName := requestsql.LeafName(idList)
	requestInput := requestsql.RequestInputOf(handler)
	for _, value := range listInputs(idList, context) {
		for _, source := range requestsql.TraceInputs(value, handler, requestInput) {
			if requestsql.BoundOf(source.InputSource, handler, context) == requestsql.BoundStatusUnbounded &&
				!hasLengthCheck(definedNames([]*string{source.Name, listName}), handler, idList, context.Checker) {
				return true
			}
		}
	}
	return false
}

func checkSupabaseRead(call *ast.Node, handler model.RequestHandlerFunction, context *rule.Context) bool {
	read := requestnode.SupabaseRead(call, &model.PerformanceRuleContext{Context: context})
	if read == nil {
		return false
	}
	if !read.HeadOnly &&
		!read.Steps.Has("range") &&
		!read.Steps.Has("limit") &&
		!read.Steps.Has("single") &&
		!read.Steps.Has("maybeSingle") &&
		queryloopsquery.ConsumesLazyQuery(call, context.Checker) &&
		requestsources.ReachesResponse(call, handler) {
		context.Report(
			call,
			ormtypeorm.RULE_ID,
			"This Supabase list response has no requested page size. The server row cap depends on deployment settings. Set a bounded range or limit and return pagination metadata.",
			"",
			nil,
		)
	}
	return true
}

func reportHandlerListQuery(call *ast.Node, list *ListQuery, handler model.RequestHandlerFunction, context *rule.Context) {
	altLists := list.AlternativeIdLists
	idLists := idListsOf(list)
	if len(altLists) == 0 && len(idLists) == 0 {
		reason := list.Reason
		if reason == "" && requestsources.IsUserScopedQuery(call) {
			reason = requestsources.USER_SCOPED_REASON
		}
		var details *rule.Object
		if list.RowLimitKey != "" {
			details = rule.NewObject().Set("rowLimitKey", list.RowLimitKey)
		}
		if reason == "" && list.AccountRows && !requestnodeperf.IsToolingSource(context, ast.GetSourceFileOfNode(call)) {
			if details == nil {
				details = rule.NewObject()
			}
			details.Set("confidence", "confirmed").Set("confidenceReason", evidence.EveryAccountListed)
		}
		context.Report(list.ReportNode, ormtypeorm.RULE_ID, message(list.Label, "a request handler"), reason, details)
		return
	}
	isUncapped := func(idList *ast.Node) bool { return requestListIsUncapped(idList, handler, context) }
	if slices.ContainsFunc(altLists, isUncapped) || everyUncapped(idLists, isUncapped) {
		context.Report(list.ReportNode, ormtypeorm.RULE_ID, idListMessage(list.Label), idListReason, nil)
	}
}

func isUnfilteredListCall(call *ast.Node) bool {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return false
	}
	method := access.Name().Text()
	if !typeormListMethods[method] && !sequelizeListMethods[method] && method != "findMany" {
		return false
	}
	// EntityManager.find(User, options) takes its options after the entity.
	// Match TypeormTableOf's entity shapes without admitting array callbacks.
	first := astkit.Argument(call, 0)
	if hasNoFilter(first) {
		return true
	}
	if !typeormListMethods[method] {
		return false
	}
	entity := ast.SkipOuterExpressions(first, ast.OEKAll)
	return (ast.IsIdentifier(entity) || ast.IsPropertyAccessExpression(entity)) && hasNoFilter(astkit.Argument(call, 1))
}

func UnboundedListQueriesCheck(context *rule.Context, call *ast.Node) {
	// A default scan can show only a whole-table read, which these methods make.
	peerOnly := context.Scan.ProofOnly(ormtypeorm.RULE_ID) && !isUnfilteredListCall(call)
	if peerOnly && !mayReportServicePeer(context) {
		return
	}
	handler := requestsources.EnclosingRequestHandler(call)
	if handler == nil || peerOnly && !requestsources.ReachesResponse(call, handler) {
		return
	}
	if ormtypeorm.CheckSearchWindow(call, handler, context) {
		return
	}
	if checkSupabaseRead(call, handler, context) {
		return
	}
	pageSize := ormtypeorm.LimitValue(call, context)
	access := callee(call)
	if pageSize != nil && ast.IsPropertyAccessExpression(access) {
		ormtypeorm.CheckHandlerLimit(access, pageSize, handler, context)
		return
	}
	method := ormtypeorm.CalledProjectMethod(call, context.Checker)
	if ormtypeorm.CheckLimitOneHop(call, method, handler, context) {
		return
	}
	list := recognised(call, context)
	if list == nil {
		checkOneHop(call, method, handler, context)
		return
	}
	if !listReachesResponse(list, handler) {
		return
	}
	reportHandlerListQuery(call, list, handler, context)
}
