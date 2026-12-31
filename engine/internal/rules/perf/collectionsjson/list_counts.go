// list-count-per-request: a request handler that counts every matching row on each list request and
// puts the total in the response. A serial count then page pair is already reported by
// count-then-page-serial, which wins.
package collectionsjson

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormormloop"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const listCountsRuleID = "list-count-per-request"

var (
	pgReceivers        = []string{"Pool", "Client", "ClientBase", "PoolClient"}
	sqlCountAll        = jsre.MustCompile(`^\s*select\s+count\s*\(`, "i")
	listCountsGroupBy  = jsre.MustCompile(`\bgroup\s+by\b`, "i")
	typeormCounts      = map[string]bool{"count": true, "countBy": true, "findAndCount": true, "findAndCountBy": true, "getCount": true, "getManyAndCount": true}
	sequelizeCounts    = map[string]bool{"count": true, "findAndCountAll": true}
	tupleCounts        = map[string]bool{"findAndCount": true, "findAndCountBy": true, "getManyAndCount": true}
	objectCounts       = map[string]bool{"findAndCountAll": true}
	pageQueryMethods   = map[string]bool{"findMany": true, "find": true, "findAll": true, "findBy": true, "getMany": true, "limit": true, "take": true, "skip": true, "offset": true, "execute": true, "select": true, "where": true, "andWhere": true, "orderBy": true, "query": true}
	promiseAllMethods  = map[string]bool{"all": true, "allSettled": true}
	paginatedListNames = map[string]bool{"findMany": true, "find": true, "findAll": true, "findBy": true}
)

// Methods that return the rows together with the total: `[rows, total]`, or `{ rows, count }` for
// Sequelize.
const (
	countField           = "count"
	listCountsTotalIndex = 1
	maxAliasDepth        = 3
)

// Conditions that mean the total is optional or only worked out once.
var (
	// Case-sensitive, so a camelCase capital marks where a word starts: "needsTotal" asks about a total, "discount" does not.
	optionalTotalCondition = jsre.MustCompile(`(?:(?:^|[^A-Za-z0-9$])(?:total|Total|TOTAL|count|Count|COUNT|cached?|Cached?|CACHED?|redis|Redis|REDIS)|[a-z0-9](?:Total|Count|Cached?|Redis))s?(?![a-z0-9$])|cache(?:Hit|Miss)|(?:(?:^|[^A-Za-z0-9$])(?:is)?[fF]irst(?:Page)?|[a-z]FirstPage)(?![A-Za-z0-9$])|[Pp]age\s*(?:===?|<=?)\s*[01]\b|[Oo]ffset\s*===?\s*0|!\s*(?:cursor|skip|offset)`, "")
	cacheCallee            = jsre.MustCompile(`cache|memo|remember|getOrSet|wrap`, "i")
	parentKey              = jsre.MustCompile(`^(?:_?id|\w+Id|\w+_id)$`, "")
	numericCallee          = jsre.MustCompile(`^(?:Math\.|Number$)`, "")
	whitespaceRuns         = jsre.MustCompile(`\s+`, "g")
	selectStart            = jsre.MustCompile(`^\s*select\b`, "i")
)

const listCountsMessage = "A full count of the matching rows runs on every request of this list endpoint and its total goes into the response, so each page pays for a scan of all rows that match. Return the total only when the client asks for it (a `withTotal` flag) or on the first page, cache it, or page with a cursor and a `take + 1` look-ahead instead. Ignore if clients need an exact total on every page and the filter keeps the table small."

const parentFilterReason = "The count is filtered by an id column, so it may be bounded by the parent row; whether that column is indexed and how many rows one parent has could not be checked."
const conditionReason = "The count only runs under a condition, so it may not happen on every request; what the condition tests could not be judged."
const pagedSameWhereReason = "The list query is limited to one page and count() uses the same where filter, so the total is likely shown with pagination; confirm whether clients need an exact total on every page."

// totalGuard is `'skip' | 'conditional'`; "" is undefined.
type totalGuard string

const (
	guardSkip        totalGuard = "skip"
	guardConditional totalGuard = "conditional"
)

// pageCountPairs holds the per-file page-count matcher; the TypeScript keeps one matcher per module.
var pageCountPairs = rule.NewKey[func(statement *ast.Node) *model.PageCountPair]("collectionsjson.pageCountPair")

func pageCountPair(statement *ast.Node, context *rule.Context) *model.PageCountPair {
	matcher := pageCountPairs.InFile(context, ormormloop.CreatePairMatcher)
	return matcher(statement)
}

// packageTypeChecks holds the per-file isPackageType of the performance context (createPackageTypeChecker).
var packageTypeChecks = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool]("collectionsjson.isPackageType")

// isPackageType is context.isPackageType of the performance rule context.
// TODO(H-model): PerformanceRuleContext has no IsPackageType member and the entries take *rule.Context, so the checker is
// created here, once per file.
func isPackageType(context *rule.Context, node *ast.Node, packages []string, typeNames []string) bool {
	check := packageTypeChecks.InFile(context, func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return check(node, packages, typeNames)
}

// optionValue is nil where TypeScript returns undefined.
func optionValue(options *ast.Node, name string) *ast.Node {
	if options == nil {
		return nil
	}
	literal := skipOuterExpressions(options)
	if !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	for _, candidate := range literal.Properties() {
		if propertyName, ok := perfanalysis.PropertyName(candidate); ok && propertyName == name {
			if ast.IsPropertyAssignment(candidate) {
				return skipOuterExpressions(tsx.Unreparse(candidate.Initializer()))
			}
			return nil
		}
	}
	return nil
}

func pgCounts(call *ast.Node, access *ast.Node, context *rule.Context) *CountSite {
	if access.Name().Text() != "query" || !isPackageType(context, tsx.Unreparse(access.Expression()), requestnode.PG_PACKAGES, pgReceivers) {
		return nil
	}
	text := argument(call, 0)
	if text == nil || !ast.IsStringLiteralLike(text) {
		return nil
	}
	if sqlCountAll.Test(text.Text()) && !listCountsGroupBy.Test(text.Text()) {
		return &CountSite{PagePackages: PagePackages{Libraries: requestnode.PG_PACKAGES}}
	}
	return nil
}

// prismaModelOf is the truthiness of `prismaModelName(node, checker)`.
func prismaModelOf(node *ast.Node, context *rule.Context) bool {
	name, ok := ormprisma.PrismaModelName(context.FS(), node, context.Checker)
	return ok && name != ""
}

// countSite is which count API the call is, with the filter object the count runs over; nil for any other call.
func countSite(call *ast.Node, context *rule.Context) *CountSite {
	callee := skipOuterExpressions(tsx.Unreparse(call.Expression()))
	if ast.IsIdentifier(callee) {
		if callee.Text() == countField && perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, []string{"drizzle-orm"}) {
			return &CountSite{PagePackages: PagePackages{Libraries: []string{"drizzle-orm"}}}
		}
		return nil
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	method := callee.Name().Text()
	where := func() *ast.Node { return optionValue(argumentAt(call, 0), "where") }
	if method == "query" {
		return pgCounts(call, callee, context)
	}
	if method == countField && prismaModelOf(callee.Name(), context) {
		return &CountSite{Filter: where(), PagePackages: PagePackages{Named: "prisma"}}
	}
	if typeormCounts[method] && perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, []string{"typeorm"}) {
		filter := where()
		if filter == nil {
			filter = argument(call, 0)
		}
		return &CountSite{Filter: filter, PagePackages: PagePackages{Libraries: []string{"typeorm"}}}
	}
	if sequelizeCounts[method] && perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, ormresolverslibrary.SEQUELIZE_PACKAGES) {
		return &CountSite{Filter: where(), PagePackages: PagePackages{Libraries: ormresolverslibrary.SEQUELIZE_PACKAGES}}
	}
	if method == "countDocuments" && perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, []string{"mongoose"}) {
		return &CountSite{Filter: argument(call, 0), PagePackages: PagePackages{Libraries: []string{"mongoose"}}}
	}
	return nil
}

func filtersByParentId(filter *ast.Node, context *rule.Context) bool {
	literal := filter
	if filter != nil && ast.IsIdentifier(filter) {
		literal = perfanalysis.InitializerOf(filter, context.Checker)
	}
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return false
	}
	return slices.ContainsFunc(literal.Properties(), func(property *ast.Node) bool {
		name, _ := perfanalysis.PropertyName(property)
		return parentKey.Test(name)
	})
}

func normalizedText(node *ast.Node, context *rule.Context) string {
	if node == nil {
		return ""
	}
	return whitespaceRuns.Replace(context.NodeText(node), func(match *jsre.Match) string { return "" })
}

// An offset alone still returns every later row, so only a row limit makes the list one page.
func limitsRows(options *ast.Node) bool {
	return optionValue(options, "take") != nil || optionValue(options, "limit") != nil
}

// True when the handler runs a list query limited to one page with the same where filter as the
// count.
func hasPagedListWithSameWhere(handler *ast.Node, countFilter *ast.Node, context *rule.Context) bool {
	expectedWhere := normalizedText(countFilter, context)
	matched := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if matched {
			return
		}
		if ast.IsCallExpression(node) && isPagedListWhere(node, expectedWhere, context) {
			matched = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(handler.Body())
	return matched
}

func isPagedListWhere(call *ast.Node, expectedWhere string, context *rule.Context) bool {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !paginatedListNames[callee.Name().Text()] {
		return false
	}
	options := argumentAt(call, 0)
	return limitsRows(options) && normalizedText(optionValue(options, "where"), context) == expectedWhere
}

func pageOwnedBy(access *ast.Node, packages PagePackages, context *rule.Context) bool {
	if packages.Named == "prisma" {
		return prismaModelOf(access.Name(), context)
	}
	if packages.Named == "mikro-orm" {
		return ormresolverslibrary.IsMikroOrmQueryMethod(access, context.Checker)
	}
	return perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, packages.Libraries)
}

func isPgRowQuery(call *ast.Node) bool {
	text := argument(call, 0)
	if text == nil || !ast.IsStringLiteralLike(text) {
		return false
	}
	return selectStart.Test(text.Text()) && !sqlCountAll.Test(text.Text())
}

// The handler must run a separate library-backed row query. A method name alone could be array work.
func pagesRows(handler *ast.Node, count *ast.Node, site *CountSite, context *rule.Context) bool {
	packages := site.PagePackages
	if !packages.isSet() {
		return false
	}
	countEnd := site.ResultCall
	if countEnd == nil {
		countEnd = chainEnd(count)
	}
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node == count || ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsCallExpression(node) && chainEnd(node) == countEnd {
			return false
		}
		if ast.IsCallExpression(node) {
			access := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(access) {
				end := chainEnd(node)
				if pageQueryMethods[access.Name().Text()] &&
					pageOwnedBy(access, packages, context) &&
					(!slices.Equal(packages.Libraries, requestnode.PG_PACKAGES) || isPgRowQuery(node)) &&
					!isAggregateCountChain(end, packages, context) &&
					(site.PageTable == nil || pageTableMatches(*site.PageTable, end)) &&
					pageQueryExecutes(node, packages, context) &&
					pagesSameLibraryModel(count, node, packages, context) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(handler.Body())
}

// pageTableMatches is `site.pageTable === literalBuilderTable(end)` for a defined pageTable.
func pageTableMatches(pageTable string, end *ast.Node) bool {
	table := literalBuilderTable(end)
	return table != nil && *table == pageTable
}

// statementsOf is nil, false where TypeScript returns undefined.
func statementsOf(node *ast.Node) ([]*ast.Node, bool) {
	if node == nil {
		return nil, false
	}
	if ast.IsBlock(node) || ast.IsSourceFile(node) || ast.IsModuleBlock(node) ||
		node.Kind == ast.KindCaseClause || node.Kind == ast.KindDefaultClause {
		return tsx.Statements(node), true
	}
	return nil, false
}

func isReportedAsSerialPair(call *ast.Node, context *rule.Context) bool {
	statement := tsx.Parent(call)
	for step := 0; step < 3 && statement != nil; step++ {
		statement = tsx.Parent(statement)
	}
	if statement == nil {
		return false
	}
	statements, hasStatements := statementsOf(tsx.Parent(statement))
	if !ast.IsVariableStatement(statement) || !hasStatements {
		return false
	}
	index := slices.Index(statements, statement)
	// `statements.slice(0, index + 1)`: an index of -1 gives an empty slice.
	return slices.ContainsFunc(statements[:index+1], func(candidate *ast.Node) bool {
		pair := pageCountPair(candidate, context)
		return pair != nil && pair.Count.Call == call
	})
}

func outerValue(node *ast.Node) *ast.Node {
	current := node
	for {
		parent := tsx.Parent(current)
		if parent == nil ||
			(!ast.IsAwaitExpression(parent) && !ast.IsParenthesizedExpression(parent) && !ast.IsAsExpression(parent) && !ast.IsNonNullExpression(parent)) {
			return current
		}
		current = parent
	}
}

func isPromiseAll(call *ast.Node, context *rule.Context) bool {
	callee := skipOuterExpressions(tsx.Unreparse(call.Expression()))
	return ast.IsPropertyAccessExpression(callee) &&
		context.NodeText(tsx.Unreparse(callee.Expression())) == "Promise" &&
		promiseAllMethods[callee.Name().Text()]
}

// The slots to descend, outermost first, from the declared variable to the count: the `Promise.all`
// position, then the position inside a tuple or object result.
func resultSlots(call *ast.Node, method string, knownSlots []ResultSlot, context *rule.Context) ([]ResultSlot, *ast.Node) {
	slots := slices.Clone(knownSlots)
	if slots == nil {
		slots = []ResultSlot{}
	}
	if knownSlots == nil && tupleCounts[method] {
		slots = append(slots, indexSlot(listCountsTotalIndex))
	}
	if knownSlots == nil && objectCounts[method] {
		slots = append(slots, nameSlot(countField))
	}
	value := outerValue(call)
	list := tsx.Parent(value)
	if list != nil && ast.IsArrayLiteralExpression(list) {
		listParent := tsx.Parent(list)
		if listParent != nil && ast.IsCallExpression(listParent) && isPromiseAll(listParent, context) {
			position := slices.IndexFunc(list.Elements(), func(element *ast.Node) bool { return tsx.Unreparse(element) == value })
			slots = append([]ResultSlot{indexSlot(position)}, slots...)
			value = outerValue(listParent)
		}
	}
	return slots, value
}

// hasTextProperty is `'text' in key` for the name nodes of a binding element.
func hasTextProperty(key *ast.Node) bool {
	switch key.Kind {
	case ast.KindIdentifier, ast.KindPrivateIdentifier, ast.KindStringLiteral, ast.KindNumericLiteral,
		ast.KindBigIntLiteral, ast.KindNoSubstitutionTemplateLiteral:
		return true
	}
	return false
}

// elementNamed is nil where TypeScript returns undefined.
func elementNamed(pattern *ast.Node, slot ResultSlot) *ast.Node {
	if slot.IsIndex {
		if !ast.IsArrayBindingPattern(pattern) {
			return nil
		}
		elements := pattern.Elements()
		if slot.Index < 0 || slot.Index >= len(elements) {
			return nil
		}
		return elements[slot.Index]
	}
	if !ast.IsObjectBindingPattern(pattern) {
		return nil
	}
	for _, element := range pattern.Elements() {
		binding := element.AsBindingElement()
		key := binding.PropertyName
		if key == nil {
			key = binding.Name()
		}
		if key != nil && hasTextProperty(key) && key.Text() == slot.Name {
			return element
		}
	}
	return nil
}

type resolvedCountBinding struct {
	name           *ast.Node
	remainingSlots []ResultSlot
}

func declaredCountName(declaration *ast.Node, slots []ResultSlot) *resolvedCountBinding {
	name := declaration.Name()
	for i := range slots {
		if ast.IsIdentifier(name) {
			return &resolvedCountBinding{name: name, remainingSlots: slots[i:]}
		}
		element := elementNamed(name, slots[i])
		if element == nil || ast.IsOmittedExpression(element) || element.Name() == nil || element.AsBindingElement().DotDotDotToken != nil {
			return nil
		}
		name = element.Name()
	}
	if ast.IsIdentifier(name) {
		return &resolvedCountBinding{name: name, remainingSlots: []ResultSlot{}}
	}
	return nil
}

func usesOf(handler *ast.Node, name *ast.Node) []*ast.Node {
	return IdentifierUses(handler.Body(), name.Text(), name)
}

// Follows a count through arithmetic such as `Math.ceil(total / size)` and one level of local
// variables.
func flowsToResponse(use *ast.Node, handler *ast.Node, depth int, context *rule.Context) bool {
	current := use
	for parent := tsx.Parent(current); parent != nil; current, parent = parent, tsx.Parent(parent) {
		isArithmetic := ast.IsBinaryExpression(parent) || ast.IsParenthesizedExpression(parent) || ast.IsConditionalExpression(parent)
		if isArithmetic {
			continue
		}
		isNumericCall := ast.IsCallExpression(parent) &&
			slices.ContainsFunc(tsx.Arguments(parent), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == current }) &&
			numericCallee.Test(context.NodeText(tsx.Unreparse(parent.Expression())))
		if !isNumericCall {
			break
		}
	}
	if requestsources.ReachesResponse(current, handler) {
		return true
	}
	declaration := tsx.Parent(current)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || tsx.Unreparse(declaration.Initializer()) != current {
		return false
	}
	if !ast.IsIdentifier(declaration.Name()) || depth >= maxAliasDepth {
		return false
	}
	return slices.ContainsFunc(usesOf(handler, declaration.Name()), func(use *ast.Node) bool {
		return flowsToResponse(use, handler, depth+1, context)
	})
}

func matchesNumericSlot(node *ast.Node, slot int) bool {
	value := skipOuterExpressions(node)
	if !ast.IsNumericLiteral(value) {
		return false
	}
	number, ok := jskit.ToNumber(value.Text())
	return ok && number == float64(slot)
}

func flowsWithSlots(use *ast.Node, remainingSlots []ResultSlot, handler *ast.Node, depth int, context *rule.Context) bool {
	current := use
	slotIndex := 0
	for slotIndex < len(remainingSlots) {
		outer := coresyntaxast.OuterParentheses(current)
		parent := tsx.Parent(outer)
		slot := remainingSlots[slotIndex]
		if !slot.IsIndex && parent != nil && ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == outer {
			if parent.Name().Text() != slot.Name {
				return false
			}
			current = parent
			slotIndex++
			continue
		}
		if slot.IsIndex && parent != nil && ast.IsElementAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == outer {
			if !matchesNumericSlot(parent.AsElementAccessExpression().ArgumentExpression, slot.Index) {
				return false
			}
			current = parent
			slotIndex++
			continue
		}
		if parent != nil && ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == outer {
			if depth >= maxAliasDepth {
				return false
			}
			resolved := declaredCountName(parent, remainingSlots[slotIndex:])
			return resolved != nil &&
				slices.ContainsFunc(usesOf(handler, resolved.name), func(nextUse *ast.Node) bool {
					return flowsWithSlots(nextUse, resolved.remainingSlots, handler, depth+1, context)
				})
		}
		break
	}
	return flowsToResponse(current, handler, depth, context)
}

func totalReachesResponse(call *ast.Node, method string, handler *ast.Node, site *CountSite, context *rule.Context) bool {
	target := site.ResultCall
	if target == nil {
		target = call
	}
	slots, value := resultSlots(target, method, site.Slots, context)
	declaration := tsx.Parent(value)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || tsx.Unreparse(declaration.Initializer()) != value {
		return flowsWithSlots(value, slots, handler, 0, context)
	}
	resolved := declaredCountName(declaration, slots)
	return resolved != nil &&
		slices.ContainsFunc(usesOf(handler, resolved.name), func(use *ast.Node) bool {
			return flowsWithSlots(use, resolved.remainingSlots, handler, 0, context)
		})
}

func isThenCall(outer *ast.Node, parent *ast.Node) bool {
	if parent == nil || !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != outer || parent.Name().Text() != "then" {
		return false
	}
	accessOuter := coresyntaxast.OuterParentheses(parent)
	accessParent := tsx.Parent(accessOuter)
	return accessParent != nil && ast.IsCallExpression(accessParent) && tsx.Unreparse(accessParent.Expression()) == accessOuter
}

func lazyCountExecutes(target *ast.Node, handler *ast.Node, typeChecker *checker.Checker) bool {
	outer := coresyntaxast.OuterParentheses(target)
	parent := tsx.Parent(outer)
	if ast.IsAwaitExpression(parent) ||
		ast.IsReturnStatement(parent) ||
		coresyntaxast.AwaitedPromiseGroupInput(target, typeChecker) ||
		isThenCall(outer, parent) {
		return true
	}
	if parent == nil || !ast.IsVariableDeclaration(parent) || tsx.Unreparse(parent.Initializer()) != outer || !ast.IsIdentifier(parent.Name()) {
		return false
	}
	return slices.ContainsFunc(requestnode.BindingUses(parent, typeChecker), func(reference *ast.Node) bool {
		if tsx.FindAncestor(reference, ast.IsFunctionLike) != handler {
			return false
		}
		use := coresyntaxast.OuterParentheses(reference)
		useParent := tsx.Parent(use)
		if ast.IsAwaitExpression(useParent) || ast.IsReturnStatement(useParent) || isThenCall(use, useParent) {
			return true
		}
		return ast.IsExpression(use) && coresyntaxast.AwaitedPromiseGroupInput(use, typeChecker)
	})
}

func isCachedBy(ancestor *ast.Node, handler *ast.Node, context *rule.Context) bool {
	if !ast.IsCallExpression(ancestor) || ancestor == handler || isPromiseAll(ancestor, context) {
		return false
	}
	return cacheCallee.Test(context.NodeText(tsx.Unreparse(ancestor.Expression())))
}

func isGuardedFallback(ancestor *ast.Node, child *ast.Node) bool {
	binary := ancestor.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	isFallback := operator == ast.KindQuestionQuestionToken || operator == ast.KindBarBarToken
	return isFallback && tsx.Unreparse(binary.Right) == child
}

// 'skip' when the total is cached or optional, 'conditional' when it sits under some other
// condition.
func guardOf(call *ast.Node, handler *ast.Node, context *rule.Context) totalGuard {
	var guard totalGuard
	child := call
	for ancestor := tsx.Parent(call); ancestor != nil && ancestor != handler; child, ancestor = ancestor, tsx.Parent(ancestor) {
		if isCachedBy(ancestor, handler, context) {
			return guardSkip
		}
		var condition *ast.Node
		switch {
		case ast.IsIfStatement(ancestor) && tsx.Unreparse(ancestor.AsIfStatement().Expression) != child:
			condition = tsx.Unreparse(ancestor.AsIfStatement().Expression)
		case ast.IsConditionalExpression(ancestor) && tsx.Unreparse(ancestor.AsConditionalExpression().Condition) != child:
			condition = tsx.Unreparse(ancestor.AsConditionalExpression().Condition)
		case ast.IsBinaryExpression(ancestor) && isGuardedFallback(ancestor, child):
			condition = tsx.Unreparse(ancestor.AsBinaryExpression().Left)
		case ast.IsBinaryExpression(ancestor) &&
			ancestor.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken &&
			tsx.Unreparse(ancestor.AsBinaryExpression().Right) == child:
			condition = tsx.Unreparse(ancestor.AsBinaryExpression().Left)
		}
		if condition == nil {
			continue
		}
		if optionalTotalCondition.Test(context.NodeText(condition)) {
			return guardSkip
		}
		guard = guardConditional
	}
	return guard
}

func reportNodeOf(call *ast.Node) *ast.Node {
	callee := skipOuterExpressions(tsx.Unreparse(call.Expression()))
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name()
	}
	return callee
}

func ListCountsCheck(call *ast.Node, context *rule.Context) {
	handler := requestsources.EnclosingRequestHandler(call)
	if handler == nil || !coresyntaxast.HasFunctionBody(handler) {
		return
	}
	site := countSite(call, context)
	if site == nil {
		site = libraryCountSite(call, handler, context)
	}
	if site == nil {
		return
	}
	method := countField
	if callee := tsx.Unreparse(call.Expression()); ast.IsPropertyAccessExpression(callee) {
		method = callee.Name().Text()
	}
	resultCall := site.ResultCall
	if resultCall == nil {
		resultCall = call
	}
	var listsRows bool
	if site.ListsRows != nil {
		listsRows = *site.ListsRows
	} else {
		listsRows = tupleCounts[method] || objectCounts[method] || pagesRows(handler, resultCall, site, context)
	}
	if !listsRows {
		return
	}
	if site.IsLazyBuilder && !lazyCountExecutes(resultCall, handler, context.Checker) {
		return
	}
	if isReportedAsSerialPair(call, context) || !totalReachesResponse(call, method, handler, site, context) {
		return
	}
	guard := guardOf(call, handler, context)
	if guard == guardSkip {
		return
	}
	reason := ""
	switch {
	case guard != "":
		reason = conditionReason
	case site.HasParentFilter || filtersByParentId(site.Filter, context):
		reason = parentFilterReason
	case hasPagedListWithSameWhere(handler, site.Filter, context):
		reason = pagedSameWhereReason
	}
	context.Report(reportNodeOf(call), listCountsRuleID, listCountsMessage, reason, nil)
}
