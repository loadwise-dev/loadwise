// list-count-per-request count sites for MikroORM, Knex, Kysely, Objection, mysql2 and the MongoDB
// driver. Each needs type evidence that the call belongs to the library.
package collectionsjson

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ResultSlot is a step into the result of a count call: a tuple index or an object field name.
type ResultSlot struct {
	// Index is the tuple index when IsIndex is set, else Name is the object field.
	Index   int
	Name    string
	IsIndex bool
}

func indexSlot(index int) ResultSlot  { return ResultSlot{Index: index, IsIndex: true} }
func nameSlot(name string) ResultSlot { return ResultSlot{Name: name} }

// PagePackages is `pagePackages?: readonly string[] | 'prisma' | 'mikro-orm'`: Libraries is the array form, Named the
// string form; both empty is undefined.
type PagePackages struct {
	Libraries []string
	Named     string
}

func (packages PagePackages) isSet() bool {
	return packages.Libraries != nil || packages.Named != ""
}

// includes is `Array.isArray(packages) && packages.includes(name)`.
func (packages PagePackages) includes(name string) bool {
	return packages.Libraries != nil && slices.Contains(packages.Libraries, name)
}

// CountSite is a count call, the filter it runs over, and how its total reaches the code. It is exported because the
// TypeScript exports the type; its optional members are nil or zero when undefined.
type CountSite struct {
	Filter *ast.Node
	// The call whose awaited value holds the total, when it is not the count call itself: the end of
	// a builder chain such as `knex('users').count('* as total').where(filter)`.
	ResultCall *ast.Node
	// The steps from that value to the total, when the method name alone does not tell. nil is undefined; an empty
	// non-nil slice is `[]`, which TypeScript treats as known.
	Slots []ResultSlot
	// The same call or handler already proves that the endpoint pages rows. nil is undefined.
	ListsRows *bool
	// The builder or SQL query already filters by a parent ID column.
	HasParentFilter bool
	// The count site is a lazy query builder whose SQL runs only when awaited/consumed.
	IsLazyBuilder bool
	// Which package must own a separate list call when the count does not include rows.
	PagePackages PagePackages
	// PageTable is nil when undefined.
	PageTable *string
}

var (
	mongodbPackages  = []string{"mongodb"}
	mongoListReads   = map[string]bool{"toArray": true}
	objectionPackage = []string{"objection"}
	knexPackage      = []string{"knex"}
	kyselyPackage    = []string{"kysely"}
	mysql2Package    = []string{"mysql2"}
	knexCounts       = map[string]bool{"count": true, "countDistinct": true}
	kyselyCounts     = map[string]bool{"count": true, "countAll": true}
	kyselyExecutes   = map[string]bool{"execute": true, "executeTakeFirst": true, "executeTakeFirstOrThrow": true}
	objectionPages   = map[string]bool{"page": true, "range": true}
	sqlMethods       = map[string]bool{"query": true, "execute": true}
)

// The patterns spell the backtick as \x60 because a Go raw string cannot hold one; the regular expression is the same.
var (
	librariesSQLGroupBy = jsre.MustCompile(`\bgroup\s+by\b`, "i")
	sqlSelect           = jsre.MustCompile(`^\s*select\s`, "i")
	sqlFromTablePattern = jsre.MustCompile(`^from\s+((?:\w+|[\x60"]\w+[\x60"])(?:\.(?:\w+|[\x60"]\w+[\x60"]))?)`, "i")
	sqlSelectCountStart = jsre.MustCompile(`^\s*select\s+count\s*\(`, "i")
	sqlCountFromTail    = jsre.MustCompile(`^(?:\s+(?:as\s+)?([\w\x60"]+))?\s+from\b`, "i")
	sqlAliasQuotes      = jsre.MustCompile(`^[\x60"]|[\x60"]$`, "g")
)

// Grouping turns the total into per-group counts, and a promise callback replaces the result.
var groupingMethods = map[string]bool{"groupBy": true, "groupByRaw": true, "then": true, "catch": true, "finally": true}

// Extra selected columns mean the first row's field may not be the count.
var knexColumnMethods = map[string]bool{"select": true, "column": true, "columns": true, "distinct": true}

const (
	totalField = "total"
	totalIndex = 1
	rowsIndex  = 0
	firstRow   = 0
)

var (
	knexCountAlias           = jsre.MustCompile(`^(?:[\w.]+|\*)\s+as\s+(\w+)$`, "i")
	parentFilterKey          = jsre.MustCompile(`^(?:_?id|\w+Id|\w+_id)$`, "")
	sqlParentWhere           = jsre.MustCompilePredicate(`\bwhere\b[\s\S]*?\b(?:_?id|\w+Id|\w+_id)\s*=`, `\bwhere\b(?:(?!\bwhere\b)[\s\S])*?\b(?:_?id|\w+Id|\w+_id)\s*=`, "i")
	builderWhereMethods      = map[string]bool{"where": true, "andWhere": true}
	kyselyProjectionModifier = map[string]bool{"select": true, "selectAll": true, "clearSelect": true, "$if": true, "$call": true}
)

// byteAt is `text[index]`: the byte, or 0 past the end where JavaScript has undefined. The scans below only compare it
// with ASCII, so bytes and UTF-16 units agree.
func byteAt(text string, index int) byte {
	if index < 0 || index >= len(text) {
		return 0
	}
	return text[index]
}

func skipSqlQuoted(text string, index int, quote byte) int {
	i := index + 1
	for i < len(text) {
		if text[i] == '\\' || (text[i] == quote && byteAt(text, i+1) == quote) {
			i += 2
			continue
		}
		if text[i] == quote {
			return i + 1
		}
		i++
	}
	return len(text)
}

// skipSqlStringOrComment returns the index after a string or comment starting at index; false when none starts there.
func skipSqlStringOrComment(text string, index int) (int, bool) {
	character := byteAt(text, index)
	if character == '\'' || character == '"' || character == '`' {
		return skipSqlQuoted(text, index, character), true
	}
	// MySQL treats -- as a comment only before whitespace or a control character.
	// Otherwise a subtraction followed by a negative operand is ordinary arithmetic.
	dashComment := character == '-' && byteAt(text, index+1) == '-' && (byteAt(text, index+2) <= ' ' || byteAt(text, index+2) == 0x7f)
	if character == '#' || dashComment {
		searchFrom := index + 1
		newline := strings.Index(text[searchFrom:], "\n")
		if newline == -1 {
			return len(text), true
		}
		return searchFrom + newline + 1, true
	}
	if character == '/' && byteAt(text, index+1) == '*' {
		searchFrom := min(index+2, len(text))
		end := strings.Index(text[searchFrom:], "*/")
		if end == -1 {
			return len(text), true
		}
		return searchFrom + end + 2, true
	}
	return 0, false
}

// sqlCountOnly matches `SELECT COUNT(...) [AS alias] FROM ...` with balanced parentheses. alias is "" where the
// TypeScript alias is undefined (every reader tests it for truthiness).
func sqlCountOnly(text string) (alias string, ok bool) {
	start := sqlSelectCountStart.Exec(text)
	if start == nil {
		return "", false
	}
	depth := 1
	i := len(start.Groups[0])
	for i < len(text) && depth > 0 {
		if skipped, isSkipped := skipSqlStringOrComment(text, i); isSkipped {
			i = skipped
			continue
		}
		if text[i] == '(' {
			depth++
		} else if text[i] == ')' {
			depth--
		}
		i++
	}
	if depth != 0 {
		return "", false
	}
	tail := sqlCountFromTail.Exec(text[min(i, len(text)):])
	if tail == nil {
		return "", false
	}
	if captured, matched := tail.Group(1); matched {
		alias = sqlAliasQuotes.Replace(captured, func(match *jsre.Match) string { return "" })
	}
	return alias, true
}

// isSqlWordBoundaryByte is `/[\w$"\x60]/.test(character)` for one byte.
func isSqlWordBoundaryByte(character byte) bool {
	return character == '$' || character == '"' || character == '`' || character == '_' ||
		(character >= '0' && character <= '9') || (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
}

// sqlFromTable reads the table name from the top-level FROM clause, ignoring literals, comments, and subqueries. ""
// is undefined: a match always holds at least one character.
func sqlFromTable(text string) string {
	depth := 0
	input := jsre.NewInput(text)
	for i := 0; i < len(text); {
		if skipped, isSkipped := skipSqlStringOrComment(text, i); isSkipped {
			i = skipped
			continue
		}
		character := text[i]
		if character == '(' {
			depth++
			i++
			continue
		}
		if character == ')' {
			if depth > 0 {
				depth--
			}
			i++
			continue
		}
		// The pattern starts with FROM; trying it on every other tail too is quadratic.
		if depth == 0 && (character == 'f' || character == 'F') && (i == 0 || !isSqlWordBoundaryByte(text[i-1])) {
			if match := sqlFromTablePattern.ExecTail(input, i); match != nil {
				return match.Groups[1]
			}
		}
		i++
	}
	return ""
}

// argument is `argument(call, index)`: the argument without outer expressions, nil past the end.
func argument(call *ast.Node, index int) *ast.Node {
	value := argumentAt(call, index)
	if value == nil {
		return nil
	}
	return ast.SkipOuterExpressions(value, ast.OEKAll)
}

// skipOuterExpressions is `ts.skipOuterExpressions(node)`.
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// chainEnd is the outermost call of the builder chain that `call` belongs to.
func chainEnd(call *ast.Node) *ast.Node {
	end := call
	for {
		parent := tsx.Parent(end)
		if parent == nil || !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != end {
			return end
		}
		grandparent := tsx.Parent(parent)
		if grandparent == nil || !ast.IsCallExpression(grandparent) || tsx.Unreparse(grandparent.Expression()) != parent {
			return end
		}
		end = grandparent
	}
}

// chainMethods lists the method names of every call in the chain that ends at `end`.
func chainMethods(end *ast.Node) []string {
	names := []string{}
	for current := end; ast.IsCallExpression(current); {
		callee := skipOuterExpressions(tsx.Unreparse(current.Expression()))
		if !ast.IsPropertyAccessExpression(callee) {
			break
		}
		names = append(names, callee.Name().Text())
		current = skipOuterExpressions(tsx.Unreparse(callee.Expression()))
	}
	return names
}

// literalBuilderTable is nil where TypeScript returns undefined.
func literalBuilderTable(call *ast.Node) *string {
	for current := call; ast.IsCallExpression(current); {
		callee := skipOuterExpressions(tsx.Unreparse(current.Expression()))
		if ast.IsIdentifier(callee) {
			return stringValueOf(argumentAt(current, 0))
		}
		if !ast.IsPropertyAccessExpression(callee) {
			return nil
		}
		name := callee.Name().Text()
		if name == "selectFrom" || name == "table" || name == "from" {
			return stringValueOf(argumentAt(current, 0))
		}
		current = skipOuterExpressions(tsx.Unreparse(callee.Expression()))
	}
	return nil
}

// stringValueOf is `stringValue(node)`: nil where TypeScript returns undefined.
func stringValueOf(node *ast.Node) *string {
	if value, ok := perfanalysis.StringValue(node); ok {
		return &value
	}
	return nil
}

func pageQueryExecutes(call *ast.Node, packages PagePackages, context *rule.Context) bool {
	end := chainEnd(call)
	if packages.includes("kysely") {
		executes := tsx.Unreparse(end.Expression())
		if !ast.IsPropertyAccessExpression(executes) || !kyselyExecutes[executes.Name().Text()] {
			return false
		}
		if !perfanalysis.DeclaredInPackage(context.FS(), executes, context.Checker, kyselyPackage) {
			return false
		}
	}
	consumer := tsx.Parent(coresyntaxast.OuterParentheses(end))
	return ast.IsAwaitExpression(consumer) || ast.IsReturnStatement(consumer) ||
		coresyntaxast.AwaitedPromiseGroupInput(end, context.Checker)
}

// builderChainFilter is `{ filter, hasParentFilter }`; filter is nil where undefined.
func builderChainFilter(end *ast.Node) (filter *ast.Node, hasParentFilter bool) {
	for current := end; ast.IsCallExpression(current); {
		callee := skipOuterExpressions(tsx.Unreparse(current.Expression()))
		if !ast.IsPropertyAccessExpression(callee) {
			break
		}
		var firstArgument *ast.Node
		if builderWhereMethods[callee.Name().Text()] {
			firstArgument = argument(current, 0)
		}
		current = skipOuterExpressions(tsx.Unreparse(callee.Expression()))
		if firstArgument == nil {
			continue
		}
		if ast.IsObjectLiteralExpression(firstArgument) {
			if filter == nil {
				filter = firstArgument
			}
			continue
		}
		if text, ok := perfanalysis.StringValue(firstArgument); ok {
			column := text[strings.LastIndex(text, ".")+1:]
			if column != "" && parentFilterKey.Test(column) {
				hasParentFilter = true
			}
		}
	}
	return filter, hasParentFilter
}

func isEntityManagerMethod(method *ast.Node, typeChecker *checker.Checker) bool {
	symbol := perfanalysis.ResolvedSymbol(method, typeChecker)
	if symbol == nil {
		return false
	}
	return slices.ContainsFunc(symbol.Declarations, func(declaration *ast.Node) bool {
		owner := tsx.Parent(declaration)
		if owner == nil || (!ast.IsClassDeclaration(owner) && !ast.IsInterfaceDeclaration(owner)) {
			return false
		}
		return owner.Name() != nil && strings.HasSuffix(owner.Name().Text(), "EntityManager")
	})
}

func mikroPageTarget(call *ast.Node, context *rule.Context) *ast.Node {
	method := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(method) {
		return nil
	}
	if isEntityManagerMethod(method, context.Checker) {
		return argument(call, 0)
	}
	return skipOuterExpressions(tsx.Unreparse(method.Expression()))
}

func objectionPageTarget(call *ast.Node, context *rule.Context) *ast.Node {
	for current := call; ast.IsCallExpression(current); {
		method := skipOuterExpressions(tsx.Unreparse(current.Expression()))
		if !ast.IsPropertyAccessExpression(method) {
			return nil
		}
		if method.Name().Text() == "query" && perfanalysis.DeclaredInPackage(context.FS(), method, context.Checker, objectionPackage) {
			return skipOuterExpressions(tsx.Unreparse(method.Expression()))
		}
		current = skipOuterExpressions(tsx.Unreparse(method.Expression()))
	}
	return nil
}

func samePageTarget(left *ast.Node, right *ast.Node, context *rule.Context) bool {
	if ast.IsStringLiteralLike(left) && ast.IsStringLiteralLike(right) {
		return left.Text() == right.Text()
	}
	if ast.IsIdentifier(left) && ast.IsIdentifier(right) {
		symbol := perfanalysis.ResolvedSymbol(left, context.Checker)
		return symbol != nil && symbol == perfanalysis.ResolvedSymbol(right, context.Checker)
	}
	if ast.IsPropertyAccessExpression(left) && ast.IsPropertyAccessExpression(right) {
		return left.Name().Text() == right.Name().Text() &&
			samePageTarget(tsx.Unreparse(left.Expression()), tsx.Unreparse(right.Expression()), context)
	}
	return left.Kind == ast.KindThisKeyword && right.Kind == ast.KindThisKeyword
}

func pagesSameLibraryModel(count *ast.Node, rows *ast.Node, packages PagePackages, context *rule.Context) bool {
	var target func(call *ast.Node, context *rule.Context) *ast.Node
	if packages.Named == "mikro-orm" {
		target = mikroPageTarget
	} else if packages.includes("objection") {
		target = objectionPageTarget
	}
	if target == nil {
		return true
	}
	countTarget := target(count, context)
	rowsTarget := target(rows, context)
	return countTarget != nil && rowsTarget != nil && samePageTarget(countTarget, rowsTarget, context)
}

func isGrouped(end *ast.Node) bool {
	return slices.ContainsFunc(chainMethods(end), func(name string) bool { return groupingMethods[name] })
}

// `em.count(User, where)` or `repository.count(where)`, and `findAndCount` with its `[rows, total]`.
func mikroOrmCount(call *ast.Node, method string, context *rule.Context) *CountSite {
	if method != "count" && method != "findAndCount" {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	if !ormresolverslibrary.IsMikroOrmQueryMethod(callee, context.Checker) {
		return nil
	}
	var filter *ast.Node
	if isEntityManagerMethod(callee, context.Checker) {
		filter = argument(call, 1)
	} else {
		filter = argument(call, 0)
	}
	if method == "count" {
		return &CountSite{Filter: filter, PagePackages: PagePackages{Named: "mikro-orm"}}
	}
	listsRows := true
	return &CountSite{Filter: filter, Slots: []ResultSlot{indexSlot(totalIndex)}, ListsRows: &listsRows}
}

// `Person.query().resultSize()`, and `page()` or `range()` with its `{ results, total }`.
func objectionCount(call *ast.Node, method string, context *rule.Context) *CountSite {
	isPage := objectionPages[method] && len(tsx.Arguments(call)) > 0
	if method != "resultSize" && !isPage {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), tsx.Unreparse(call.Expression()), context.Checker, objectionPackage) {
		return nil
	}
	filter, hasParentFilter := builderChainFilter(chainEnd(call))
	if isPage {
		listsRows := true
		return &CountSite{Filter: filter, HasParentFilter: hasParentFilter, Slots: []ResultSlot{nameSlot(totalField)}, ListsRows: &listsRows, IsLazyBuilder: true}
	}
	return &CountSite{Filter: filter, HasParentFilter: hasParentFilter, PagePackages: PagePackages{Libraries: objectionPackage}, IsLazyBuilder: true}
}

func knexCountAliases(call *ast.Node) []string {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return []string{"count"}
	}
	if len(arguments) != 1 {
		return []string{}
	}
	firstArgument := argument(call, 0)
	if firstArgument == nil {
		return []string{}
	}
	if text, ok := perfanalysis.StringValue(firstArgument); ok {
		if match := knexCountAlias.Exec(text); match != nil {
			if alias, matched := match.Group(1); matched {
				return []string{alias}
			}
		}
		return []string{"count"}
	}
	if !ast.IsObjectLiteralExpression(firstArgument) {
		return []string{}
	}
	names := []string{}
	for _, property := range firstArgument.Properties() {
		if name, ok := perfanalysis.PropertyName(property); ok {
			names = append(names, name)
		}
	}
	return names
}

// `knex('users').count('* as total')`, whose rows hold the total; a grouped count is not a total.
func knexCount(call *ast.Node, method string, context *rule.Context) *CountSite {
	if !knexCounts[method] {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	isKnex := perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, knexPackage)
	pagePackages := objectionPackage
	if isKnex {
		pagePackages = knexPackage
	}
	if !isKnex && !perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, objectionPackage) {
		return nil
	}
	end := chainEnd(call)
	methods := chainMethods(end)
	if isGrouped(end) || slices.ContainsFunc(methods, func(name string) bool { return knexColumnMethods[name] }) {
		return nil
	}
	countMethods := 0
	for _, name := range methods {
		if knexCounts[name] {
			countMethods++
		}
	}
	if countMethods != 1 {
		return nil
	}
	isFirstRow := len(methods) > 0 && methods[0] == "first"
	if slices.Contains(methods, "first") && (!isFirstRow || len(tsx.Arguments(end)) > 0) {
		return nil
	}
	slots := make([]ResultSlot, 0, 4)
	if !isFirstRow {
		slots = append(slots, indexSlot(firstRow))
	}
	for _, alias := range knexCountAliases(call) {
		slots = append(slots, nameSlot(alias))
	}
	filter, hasParentFilter := builderChainFilter(end)
	var pageTable *string
	if isKnex {
		pageTable = literalBuilderTable(end)
	}
	return &CountSite{
		Filter:          filter,
		HasParentFilter: hasParentFilter,
		ResultCall:      end,
		Slots:           slots,
		PagePackages:    PagePackages{Libraries: pagePackages},
		PageTable:       pageTable,
		IsLazyBuilder:   true,
	}
}

// `select((eb) => eb.fn.countAll().as('total'))`: the count is the only selected expression.
func selectsOnlyCount(selectCall *ast.Node, count *ast.Node) bool {
	var selector *ast.Node
	if len(tsx.Arguments(selectCall)) == 1 {
		selector = argument(selectCall, 0)
	}
	if selector == nil || !ast.IsArrowFunction(selector) {
		return false
	}
	body := skipOuterExpressions(selector.Body())
	selection := body
	if ast.IsArrayLiteralExpression(body) && len(body.Elements()) == 1 {
		selection = skipOuterExpressions(tsx.Unreparse(body.Elements()[0]))
	}
	countParent := tsx.Parent(count)
	aliased := tsx.Parent(countParent)
	return selection == count ||
		(aliased != nil && ast.IsCallExpression(aliased) && tsx.Unreparse(aliased.Expression()) == countParent && selection == aliased)
}

func kyselyExecuteEnd(end *ast.Node, context *rule.Context) *ast.Node {
	callee := tsx.Unreparse(end.Expression())
	if ast.IsPropertyAccessExpression(callee) &&
		kyselyExecutes[callee.Name().Text()] &&
		perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, kyselyPackage) {
		return end
	}
	outer := coresyntaxast.OuterParentheses(end)
	declaration := tsx.Parent(outer)
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		tsx.Unreparse(declaration.Initializer()) != outer ||
		!ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	for _, use := range requestnode.BindingUses(declaration, context.Checker) {
		useOuter := coresyntaxast.OuterParentheses(use)
		parent := tsx.Parent(useOuter)
		if parent == nil || !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != useOuter {
			continue
		}
		parentOuter := coresyntaxast.OuterParentheses(parent)
		next := tsx.Parent(parentOuter)
		if next == nil || !ast.IsCallExpression(next) || tsx.Unreparse(next.Expression()) != parentOuter {
			continue
		}
		useEnd := chainEnd(next)
		endCallee := tsx.Unreparse(useEnd.Expression())
		if ast.IsPropertyAccessExpression(endCallee) &&
			kyselyExecutes[endCallee.Name().Text()] &&
			perfanalysis.DeclaredInPackage(context.FS(), endCallee, context.Checker, kyselyPackage) {
			return useEnd
		}
	}
	return nil
}

// `eb.fn.countAll()` selected by a query that ends in `execute*()`. A count inside a subquery belongs
// to that subquery's own `select`, whose chain does not end in an execute call.
func kyselyCount(call *ast.Node, method string, context *rule.Context) *CountSite {
	if !kyselyCounts[method] || !perfanalysis.DeclaredInPackage(context.FS(), tsx.Unreparse(call.Expression()), context.Checker, kyselyPackage) {
		return nil
	}
	selectCall := tsx.FindAncestor(tsx.Parent(call), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		callee := tsx.Unreparse(node.Expression())
		return ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "select"
	})
	if selectCall == nil || !ast.IsCallExpression(selectCall) {
		return nil
	}
	if !selectsOnlyCount(selectCall, call) {
		return nil
	}
	builderEnd := chainEnd(selectCall)
	methods := chainMethods(builderEnd)
	selectCount := 0
	for _, name := range methods {
		if name == "select" {
			selectCount++
		}
	}
	if len(methods) == 0 || methods[len(methods)-1] != "selectFrom" || selectCount != 1 {
		return nil
	}
	if slices.ContainsFunc(methods, func(name string) bool {
		return name == "selectAll" || name == "clearSelect" || name == "$if" || name == "$call"
	}) {
		return nil
	}
	end := kyselyExecuteEnd(builderEnd, context)
	if end == nil || isGrouped(end) || isGrouped(builderEnd) {
		return nil
	}
	if end != builderEnd && slices.ContainsFunc(chainMethods(end), func(name string) bool { return kyselyProjectionModifier[name] }) {
		return nil
	}
	callee := tsx.Unreparse(end.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	aliasCall := tsx.Parent(tsx.Parent(call))
	alias := ""
	if aliasCall != nil && ast.IsCallExpression(aliasCall) {
		aliasCallee := tsx.Unreparse(aliasCall.Expression())
		if ast.IsPropertyAccessExpression(aliasCallee) &&
			tsx.Unreparse(aliasCallee.Expression()) == call &&
			aliasCallee.Name().Text() == "as" {
			if value := stringValueOf(argumentAt(aliasCall, 0)); value != nil {
				alias = *value
			}
		}
	}
	slots := make([]ResultSlot, 0, 2)
	if callee.Name().Text() == "execute" {
		slots = append(slots, indexSlot(firstRow))
	}
	if alias != "" {
		slots = append(slots, nameSlot(alias))
	}
	filter, hasParentFilter := builderChainFilter(end)
	return &CountSite{
		Filter:          filter,
		HasParentFilter: hasParentFilter,
		ResultCall:      end,
		Slots:           slots,
		PagePackages:    PagePackages{Libraries: kyselyPackage},
		PageTable:       literalBuilderTable(builderEnd),
	}
}

// sqlText is the text of a string literal first argument; "" is undefined (every reader tests it for truthiness).
func sqlText(call *ast.Node) string {
	text := argument(call, 0)
	if text != nil && ast.IsStringLiteralLike(text) {
		return text.Text()
	}
	return ""
}

func handlerRunsCall(handler *ast.Node, matches func(call *ast.Node) bool) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsCallExpression(node) && matches(node) {
			return true
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(handler.Body())
}

// A separate mysql2 read of the counted table limits its rows to one page.
func pagesWithSql(handler *ast.Node, countText string, context *rule.Context) bool {
	table := sqlFromTable(countText)
	if table == "" {
		return false
	}
	return handlerRunsCall(handler, func(call *ast.Node) bool {
		method := tsx.Unreparse(call.Expression())
		if !ast.IsPropertyAccessExpression(method) || !sqlMethods[method.Name().Text()] {
			return false
		}
		consumer := tsx.Parent(coresyntaxast.OuterParentheses(call))
		if !ast.IsAwaitExpression(consumer) &&
			!ast.IsReturnStatement(consumer) &&
			!coresyntaxast.AwaitedPromiseGroupInput(call, context.Checker) {
			return false
		}
		text := sqlText(call)
		if text == "" || !sqlSelect.Test(text) {
			return false
		}
		if _, isCountOnly := sqlCountOnly(text); isCountOnly {
			return false
		}
		return !librariesSQLGroupBy.Test(text) &&
			sqlFromTable(text) == table &&
			perfanalysis.DeclaredInPackage(context.FS(), method, context.Checker, mysql2Package)
	})
}

func readsMongoList(handler *ast.Node, collection *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	symbol := typeChecker.GetSymbolAtLocation(collection)
	if symbol == nil {
		return false
	}
	return handlerRunsCall(handler, func(call *ast.Node) bool {
		method := tsx.Unreparse(call.Expression())
		if !ast.IsPropertyAccessExpression(method) ||
			method.Name().Text() != "find" ||
			typeChecker.GetSymbolAtLocation(tsx.Unreparse(method.Expression())) != symbol ||
			!perfanalysis.DeclaredInPackage(context.FS(), method, typeChecker, mongodbPackages) {
			return false
		}
		end := chainEnd(call)
		endCallee := tsx.Unreparse(end.Expression())
		return (ast.IsPropertyAccessExpression(endCallee) && endCallee.Name().Text() == "toArray") ||
			perfanalysis.StoredMongoCursorRuns(end, typeChecker, mongoListReads)
	})
}

// `pool.query('SELECT COUNT(*) AS total FROM users')`, which resolves to `[rows, fields]`.
func mysqlCount(call *ast.Node, method string, handler *ast.Node, context *rule.Context) *CountSite {
	text := ""
	if sqlMethods[method] {
		text = sqlText(call)
	}
	if text == "" {
		return nil
	}
	alias, isCountOnly := sqlCountOnly(text)
	if !isCountOnly || librariesSQLGroupBy.Test(text) {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), tsx.Unreparse(call.Expression()), context.Checker, mysql2Package) {
		return nil
	}
	slots := []ResultSlot{indexSlot(rowsIndex), indexSlot(firstRow)}
	if alias != "" {
		slots = append(slots, nameSlot(alias))
	}
	listsRows := pagesWithSql(handler, text, context)
	return &CountSite{
		Slots:           slots,
		HasParentFilter: sqlParentWhere.Test(text),
		ListsRows:       &listsRows,
	}
}

// libraryCountSite is a count call of one of these libraries, or nil for any other call.
func libraryCountSite(call *ast.Node, handler *ast.Node, context *rule.Context) *CountSite {
	callee := skipOuterExpressions(tsx.Unreparse(call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	method := callee.Name().Text()
	if method == "countDocuments" && perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, mongodbPackages) {
		if queryloopsguard.InsideUnusedLocalFunction(call, handler, context.Checker) {
			return nil
		}
		listsRows := readsMongoList(handler, tsx.Unreparse(callee.Expression()), context)
		return &CountSite{Filter: argument(call, 0), ListsRows: &listsRows}
	}
	if site := mikroOrmCount(call, method, context); site != nil {
		return site
	}
	if site := objectionCount(call, method, context); site != nil {
		return site
	}
	if site := knexCount(call, method, context); site != nil {
		return site
	}
	if site := kyselyCount(call, method, context); site != nil {
		return site
	}
	return mysqlCount(call, method, handler, context)
}

func kyselySelectsOnlyCount(selectCall *ast.Node, context *rule.Context) bool {
	hasCount := false
	var findCount func(node *ast.Node)
	findCount = func(node *ast.Node) {
		if hasCount {
			return
		}
		if ast.IsCallExpression(node) {
			callee := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(callee) &&
				kyselyCounts[callee.Name().Text()] &&
				perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, kyselyPackage) &&
				selectsOnlyCount(selectCall, node) {
				hasCount = true
				return
			}
		}
		tsx.ForEachChild(node, findCount)
	}
	findCount(selectCall)
	return hasCount
}

func isAggregateCountChain(end *ast.Node, packages PagePackages, context *rule.Context) bool {
	if packages.Libraries == nil {
		return false
	}
	methods := chainMethods(end)
	if packages.includes("knex") || packages.includes("objection") {
		if slices.Contains(methods, "first") || slices.Contains(methods, "resultSize") {
			return true
		}
		return slices.ContainsFunc(methods, func(name string) bool { return knexCounts[name] }) &&
			!slices.ContainsFunc(methods, func(name string) bool { return knexColumnMethods[name] })
	}
	if !packages.includes("kysely") {
		return false
	}
	if slices.ContainsFunc(methods, func(name string) bool { return name == "selectAll" || name == "clearSelect" }) {
		return false
	}
	for current := end; ast.IsCallExpression(current); {
		callee := skipOuterExpressions(tsx.Unreparse(current.Expression()))
		if !ast.IsPropertyAccessExpression(callee) {
			break
		}
		if callee.Name().Text() == "select" && kyselySelectsOnlyCount(current, context) {
			return true
		}
		current = skipOuterExpressions(tsx.Unreparse(callee.Expression()))
	}
	return false
}
