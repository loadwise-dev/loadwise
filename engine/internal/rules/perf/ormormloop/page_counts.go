// Port of lib/performance/orm/page-counts.ts.
package ormormloop

// A total count and the page of rows for the same filter, awaited one after another.

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
)

// paginatedPairOptions is PaginatedPairOptions: how a pair of calls is recognised as a count and a page.
type paginatedPairOptions struct {
	kind          model.PageCountKind
	rowsMethod    string
	filterOptions []string
	pageOptions   []string
	extraRejected map[string]bool
}

// Builder methods that only shape the page, so `getCount()` before or after them counts the same
// rows.
var pageShapingMethods = map[string]bool{"skip": true, "take": true, "offset": true, "limit": true, "orderBy": true, "addOrderBy": true}
var repositoryFilterOptions = []string{"where", "withDeleted"}
var prismaFilterOptions = []string{"where"}

// Options that change which rows the page holds, so a count without them would differ.
var prismaRowSetOptions = map[string]bool{"distinct": true, "cursor": true}
var skipTake = []string{"skip", "take"}
var sequelizeFilterOptions = []string{"where", "include", "paranoid"}
var sequelizePageOptions = []string{"offset", "limit"}

// `group` turns the count into one count per group; `having` filters the page's groups, which a
// count cannot take.
var sequelizeRowSetOptions = map[string]bool{"group": true, "having": true}
var mongoPackages = []string{"mongoose", "mongodb"}

const maxStatementsBetween = 4

// CreatePairMatcher takes no syntax-module parameter: the TS one chooses between the bundled
// TypeScript and the native compiler, and Go has only one.
func CreatePairMatcher() func(statement *ast.Node) *model.PageCountPair {
	// textOf is `node.getText()`.
	textOf := func(node *ast.Node) string {
		return scanner.GetTextOfNode(node)
	}

	referenceChecks := perfmisc.CreateReferenceChecks()
	isPlainReference, mentionsIdentifier := referenceChecks.IsPlainReference, referenceChecks.MentionsIdentifier
	libraryPairs := ormresolverslibrary.CreateLibraryPairs(isPlainReference)
	mongoPair, mikroOrmPair, hasEffects := libraryPairs.MongoPair, libraryPairs.MikroOrmPair, libraryPairs.HasEffects

	// `const name = await receiver.method(args)` as { name, call, method, receiver }; nil where the TS returns
	// undefined.
	awaitedConstCall := func(statement *ast.Node) *model.CountedCall {
		if !ast.IsVariableStatement(statement) {
			return nil
		}
		declarationList := statement.AsVariableStatement().DeclarationList
		if !coresyntaxast.HasBitFlag(declarationList.Flags, ast.NodeFlagsConst) {
			return nil
		}
		declarations := declarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) != 1 {
			return nil
		}
		declaration := declarations[0]
		if !ast.IsIdentifier(declaration.Name()) {
			return nil
		}
		awaited := tsx.Unreparse(declaration.Initializer())
		if awaited == nil || !ast.IsAwaitExpression(awaited) || !ast.IsCallExpression(tsx.Unreparse(awaited.Expression())) {
			return nil
		}
		call := tsx.Unreparse(awaited.Expression())
		callee := tsx.Unreparse(call.Expression())
		if !ast.IsPropertyAccessExpression(callee) || callee.AsPropertyAccessExpression().QuestionDotToken != nil {
			return nil
		}
		return &model.CountedCall{
			Name: declaration.Name().Text(), Call: call, Method: callee.Name(), Receiver: tsx.Unreparse(callee.Expression()),
		}
	}

	// Option name -> source text of its value, or nil when the argument is not a plain object literal.
	optionsOf := func(call *ast.Node) *jskit.Map[string, string] {
		callArguments := astkit.Arguments(call)
		if len(callArguments) != 1 || !ast.IsObjectLiteralExpression(callArguments[0]) {
			return nil
		}
		entries := jskit.NewMap[string, string]()
		for _, property := range callArguments[0].Properties() {
			shorthand := ast.IsShorthandPropertyAssignment(property)
			named := ast.IsPropertyAssignment(property) || shorthand
			if !named || !(ast.IsIdentifier(property.Name()) || ast.IsStringLiteral(property.Name())) {
				return nil
			}
			if shorthand {
				entries.Set(property.Name().Text(), property.Name().Text())
			} else {
				entries.Set(property.Name().Text(), textOf(property.Initializer()))
			}
		}
		return entries
	}

	// The filter options a count call carries; an absent argument is an empty filter. nil is undefined.
	countOptions := func(call *ast.Node, allowed []string) *jskit.Map[string, string] {
		if len(astkit.Arguments(call)) == 0 {
			return jskit.NewMap[string, string]()
		}
		entries := optionsOf(call)
		if entries == nil {
			return nil
		}
		for _, name := range entries.Keys() {
			if !slices.Contains(allowed, name) {
				return nil
			}
		}
		return entries
	}

	sameFilter := func(count *jskit.Map[string, string], rows *jskit.Map[string, string], names []string) bool {
		for _, name := range names {
			countValue, _ := count.Get(name)
			rowsValue, _ := rows.Get(name)
			if countValue != rowsValue {
				return false
			}
		}
		return true
	}

	// `qb.skip(a).take(b)` -> qb; nil when the chain does anything but shape the page.
	chainRoot := func(expression *ast.Node) *ast.Node {
		current := expression
		for ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(tsx.Unreparse(current.Expression())) {
			callee := tsx.Unreparse(current.Expression())
			if !pageShapingMethods[callee.Name().Text()] {
				return nil
			}
			current = tsx.Unreparse(callee.Expression())
		}
		return current
	}

	isPageShapingChain := func(expression *ast.Node) bool {
		if !ast.IsCallExpression(expression) || !ast.IsPropertyAccessExpression(tsx.Unreparse(expression.Expression())) {
			return false
		}
		root := chainRoot(expression)
		return root != nil && isPlainReference(root)
	}

	// byMethods returns the count call first, then the rows call; ok is false where the TS returns undefined.
	byMethods := func(first model.CountedCall, second model.CountedCall, countMethod string, rowsMethod string) (count model.CountedCall, rows model.CountedCall, ok bool) {
		if first.Method.Text() == countMethod && second.Method.Text() == rowsMethod {
			return first, second, true
		}
		if second.Method.Text() == countMethod && first.Method.Text() == rowsMethod {
			return second, first, true
		}
		return model.CountedCall{}, model.CountedCall{}, false
	}

	builderPair := func(first model.CountedCall, second model.CountedCall) *model.PageCountMatch {
		count, rows, found := byMethods(first, second, "getCount", "getMany")
		if !found {
			return nil
		}
		if len(astkit.Arguments(count.Call)) > 0 || len(astkit.Arguments(rows.Call)) > 0 {
			return nil
		}
		root := chainRoot(rows.Receiver)
		if root == nil || !isPlainReference(count.Receiver) || textOf(root) != textOf(count.Receiver) {
			return nil
		}
		return &model.PageCountMatch{Kind: model.PageCountKindQueryBuilder, Count: count, Rows: rows, Receiver: count.Receiver}
	}

	paginatedPair := func(first model.CountedCall, second model.CountedCall, options paginatedPairOptions) *model.PageCountMatch {
		count, rows, found := byMethods(first, second, "count", options.rowsMethod)
		if !found {
			return nil
		}
		if !isPlainReference(count.Receiver) || textOf(count.Receiver) != textOf(rows.Receiver) {
			return nil
		}
		// A call or update in the filter (`where: nextFilter()`) can give the two queries different rows.
		for _, argument := range astkit.Arguments(count.Call) {
			if hasEffects(argument) {
				return nil
			}
		}
		countEntries := countOptions(count.Call, options.filterOptions)
		rowEntries := optionsOf(rows.Call)
		if countEntries == nil || rowEntries == nil {
			return nil
		}
		pages := false
		for _, name := range options.pageOptions {
			if rowEntries.Has(name) {
				pages = true
				break
			}
		}
		if !pages {
			return nil
		}
		for _, name := range rowEntries.Keys() {
			if options.extraRejected[name] {
				return nil
			}
		}
		if !sameFilter(countEntries, rowEntries, options.filterOptions) {
			return nil
		}
		return &model.PageCountMatch{Kind: options.kind, Count: count, Rows: rows, Receiver: count.Receiver}
	}

	var hasCallOrAwait func(node *ast.Node) bool
	hasCallOrAwait = func(node *ast.Node) bool {
		return ast.IsCallExpression(node) || ast.IsAwaitExpression(node) || tsx.ForEachChildUntil(node, hasCallOrAwait)
	}

	// `qb.offset(a).limit(b);` or `const skip = (page - 1) * limit;`, which cannot change what the
	// count sees.
	isHarmlessBetween := func(statement *ast.Node) bool {
		if ast.IsExpressionStatement(statement) {
			return isPageShapingChain(tsx.Unreparse(statement.Expression()))
		}
		if !ast.IsVariableStatement(statement) {
			return false
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			initializer := tsx.Unreparse(declaration.Initializer())
			if initializer == nil || hasCallOrAwait(initializer) {
				return false
			}
		}
		return true
	}

	pairOf := func(first model.CountedCall, second model.CountedCall, statements []*ast.Node) *model.PageCountPair {
		if first.Name == second.Name {
			return nil
		}
		for _, later := range statements[1:] {
			if mentionsIdentifier(later, first.Name) {
				return nil
			}
		}
		adjacent := len(statements) == 2
		pair := builderPair(first, second)
		if pair == nil && adjacent {
			pair = paginatedPair(first, second, paginatedPairOptions{
				kind: model.PageCountKindRepository, rowsMethod: "find", filterOptions: repositoryFilterOptions,
				pageOptions: skipTake, extraRejected: map[string]bool{},
			})
			if pair == nil {
				pair = paginatedPair(first, second, paginatedPairOptions{
					kind: model.PageCountKindPrisma, rowsMethod: "findMany", filterOptions: prismaFilterOptions,
					pageOptions: skipTake, extraRejected: prismaRowSetOptions,
				})
			}
			if pair == nil {
				pair = paginatedPair(first, second, paginatedPairOptions{
					kind: model.PageCountKindSequelize, rowsMethod: "findAll", filterOptions: sequelizeFilterOptions,
					pageOptions: sequelizePageOptions, extraRejected: sequelizeRowSetOptions,
				})
			}
			if pair == nil {
				pair = mongoPair(first, second)
			}
			if pair == nil {
				pair = mikroOrmPair(first, second)
			}
		}
		if pair == nil {
			return nil
		}
		return &model.PageCountPair{PageCountMatch: *pair, First: first, Second: second, Statements: statements}
	}

	// Syntactic match of the statement and the awaited const after it. Receiver types are confirmed
	// by the caller. Only query builders tolerate statements in between, since those can only add
	// paging to the same builder.
	return func(statement *ast.Node) *model.PageCountPair {
		block := tsx.Parent(statement)
		if !ast.IsBlock(block) && !ast.IsSourceFile(block) && !ast.IsModuleBlock(block) {
			return nil
		}
		first := awaitedConstCall(statement)
		if first == nil {
			return nil
		}
		blockStatements := tsx.Statements(block)
		start := slices.Index(blockStatements, statement)
		for index := start + 1; index < len(blockStatements) && index <= start+maxStatementsBetween+1; index++ {
			nextStatement := blockStatements[index]
			second := awaitedConstCall(nextStatement)
			between := blockStatements[start+1 : index]
			if second != nil {
				statements := append(append([]*ast.Node{statement}, between...), nextStatement)
				return pairOf(*first, *second, statements)
			}
			if !isHarmlessBetween(nextStatement) {
				return nil
			}
		}
		return nil
	}
}

var pairMatchers = rule.NewKey[func(statement *ast.Node) *model.PageCountPair](unitID + ".pairMatcher")

func pageCountPair(statement *ast.Node, context *rule.Context) *model.PageCountPair {
	matcher := pairMatchers.InFile(context, CreatePairMatcher)
	return matcher(statement)
}

func isInsideTransactionCallback(node *ast.Node) bool {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if !ast.IsFunctionLike(current) {
			continue
		}
		call := tsx.Parent(current)
		if ast.IsCallExpression(call) {
			callee := tsx.Unreparse(call.Expression())
			if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "$transaction" {
				return true
			}
		}
	}
	return false
}

var offsetPagingMethods = map[string]bool{"limit": true, "offset": true}

func callsMethod(node *ast.Node, matches func(name string) bool) bool {
	if ast.IsCallExpression(node) {
		callee := tsx.Unreparse(node.Expression())
		if ast.IsPropertyAccessExpression(callee) && matches(callee.Name().Text()) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return callsMethod(child, matches) })
}

// enclosingFunctionBody returns nil where the TS returns undefined.
func enclosingFunctionBody(node *ast.Node) *ast.Node {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if ast.IsFunctionLike(current) {
			return current.Body()
		}
	}
	return nil
}

// A builder declared in the same function from `createQueryBuilder(...)` that nothing joins onto.
func isVisiblyJoinFree(receiver *ast.Node) bool {
	if !ast.IsIdentifier(receiver) {
		return false
	}
	body := enclosingFunctionBody(receiver)
	if body == nil {
		return false
	}
	declared := false
	joined := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && node.Name().Text() == receiver.Text() {
			initializer := tsx.Unreparse(node.Initializer())
			declared = initializer != nil && callsMethod(initializer, func(name string) bool { return name == "createQueryBuilder" })
		}
		if ast.IsCallExpression(node) {
			callee := tsx.Unreparse(node.Expression())
			// JOIN_METHOD is /Join/, an unanchored literal.
			if ast.IsPropertyAccessExpression(callee) && strings.Contains(callee.Name().Text(), "Join") {
				joined = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return declared && !joined
}

// TypeORM's getManyAndCount always runs the count when a builder with joins pages with
// limit/offset, so the suggested change would save nothing. Silent unless the builder is visibly
// join-free.
func countsEveryPage(pair *model.PageCountPair) bool {
	if pair.Kind != model.PageCountKindQueryBuilder {
		return false
	}
	offsetPaged := false
	for _, statement := range pair.Statements {
		if callsMethod(statement, func(name string) bool { return offsetPagingMethods[name] }) {
			offsetPaged = true
			break
		}
	}
	return offsetPaged && !isVisiblyJoinFree(pair.Receiver)
}

var pageCountMessages = map[model.PageCountKind]string{
	model.PageCountKindQueryBuilder: "getCount() and getMany() on the same query builder run one after the other, so the page waits for the count. `const [rows, total] = await qb.getManyAndCount()` skips the count when the page comes back partly filled; a full page still runs it serially after the rows. Ignore if the count intentionally uses a different filter.",
	model.PageCountKindRepository:   "count() and find() with the same `where` run one after the other, so the page waits for the count. `const [rows, total] = await repo.findAndCount({ where, skip, take })` skips the count when the page comes back partly filled; a full page still runs it serially after the rows. Ignore if the count needs a different filter than the page.",
	model.PageCountKindPrisma:       "count() and findMany() with the same `where` run one after the other, so the page waits for the count and costs two round trips. Start both together with `const [total, rows] = await Promise.all([model.count({ where }), model.findMany({ where, skip, take })])`. Ignore inside an interactive transaction, where both share one connection.",
	model.PageCountKindSequelize:    "count() and findAll() with the same `where` run one after the other, so the page waits for the count and costs two round trips. Start both together with `Promise.all([Model.count({ where }), Model.findAll({ where, offset, limit })])`, or `Model.findAndCountAll({ where, offset, limit })`, which does the same. Ignore inside a transaction, where both share one connection.",
	model.PageCountKindMongo:        "countDocuments() and find() with the same filter run one after the other, so the page waits for the count and costs two round trips. Start both together with `const [total, rows] = await Promise.all([Model.countDocuments(filter), Model.find(filter).skip(skip).limit(limit)])`. Ignore inside a transaction session, where both share one connection.",
	model.PageCountKindMikroOrm:     "count() and find() with the same filter run one after the other, so the page waits for the count and costs two round trips. `const [rows, total] = await em.findAndCount(Entity, where, { limit, offset })` starts both together. Ignore inside a transaction, where both share one connection.",
}

// The packages whose count and list methods each kind is made of.
var libraryPackages = map[model.PageCountKind][]string{
	model.PageCountKindSequelize: ormresolverslibrary.SEQUELIZE_PACKAGES,
	model.PageCountKindMongo:     mongoPackages,
	model.PageCountKindMikroOrm:  ormresolverslibrary.MIKRO_ORM_PACKAGES,
}

func isExpectedReceiver(pair *model.PageCountPair, context *rule.Context) bool {
	if pair.Kind == model.PageCountKindPrisma {
		countModel, countFound := ormprisma.PrismaModelName(context.FS(), pair.Count.Method, context.Checker)
		if !countFound || countModel == "" {
			return false
		}
		rowsModel, rowsFound := ormprisma.PrismaModelName(context.FS(), pair.Rows.Method, context.Checker)
		return rowsFound && rowsModel != "" && !isInsideTransactionCallback(pair.First.Call)
	}
	if packages, found := libraryPackages[pair.Kind]; found {
		return perfanalysis.DeclaredInPackage(context.FS(), pair.Count.Method, context.Checker, packages) &&
			perfanalysis.DeclaredInPackage(context.FS(), pair.Rows.Method, context.Checker, packages)
	}
	typeName := "Repository"
	if pair.Kind == model.PageCountKindQueryBuilder {
		typeName = "SelectQueryBuilder"
	}
	return isPackageType(context, pair.Receiver, []string{"typeorm"}, []string{typeName})
}

func PageCountsCheck(node *ast.Node, context *rule.Context) {
	// call -> await -> declaration -> declaration list -> statement
	statement := node
	for range 4 {
		statement = tsx.Parent(statement)
		if statement == nil {
			return
		}
	}
	if !ast.IsVariableStatement(statement) {
		return
	}
	pair := pageCountPair(statement, context)
	if pair == nil || pair.First.Call != node || !isExpectedReceiver(pair, context) || countsEveryPage(pair) {
		return
	}
	context.Report(pair.First.Method, "count-then-page-serial", pageCountMessages[pair.Kind], "", nil)
}
