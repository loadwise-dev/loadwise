package requestsequelize

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormorm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	drizzleQueryInLoopRuleID     = "drizzle-query-in-loop"
	drizzleUnfilteredWriteRuleID = "drizzle-unfiltered-write"
)

func init() {
	rule.Register(rule.Entry{
		Hook:  perf.HookCall,
		Name:  "orm/drizzle#checkDrizzleCall",
		Unit:  "R-perf-request-sequelize",
		Rules: []string{drizzleQueryInLoopRuleID, drizzleUnfilteredWriteRuleID},
		Guard: perf.IncludesDrizzle,
		Node: func(context *rule.Context, call *ast.Node) {
			CheckDrizzleCall(call, context)
		},
	})
}

// Drizzle moves its declaration files between releases. The dialect and
// declaring type identify a method across both flat and async layouts.
type drizzleOrigin struct {
	path             string
	module           string
	relationalModule bool
	// owner is "" where TypeScript has undefined.
	owner string
}

// drizzleChain is DrizzleChain: a Drizzle call that is awaited, returned or executed, with the builder chain it ends,
// if any.
type drizzleChain struct {
	// access is a PropertyAccessExpression.
	access           *ast.Node
	method           string
	possibleTerminal bool
	awaited          bool
	adopted          bool
	// query is nil where TypeScript has undefined.
	query *model.DrizzleQuery
}

var databaseMethods = map[string]bool{
	"select": true, "selectDistinct": true, "selectDistinctOn": true, "update": true, "delete": true, "insert": true,
	"$count": true,
}
var relationalMethods = map[string]bool{"findFirst": true, "findMany": true}
var builderMethods = map[string]bool{
	"from":                 true,
	"set":                  true,
	"values":               true,
	"where":                true,
	"returning":            true,
	"$returningId":         true,
	"$dynamic":             true,
	"groupBy":              true,
	"having":               true,
	"orderBy":              true,
	"limit":                true,
	"offset":               true,
	"for":                  true,
	"leftJoin":             true,
	"rightJoin":            true,
	"innerJoin":            true,
	"fullJoin":             true,
	"crossJoin":            true,
	"onConflictDoNothing":  true,
	"onConflictDoUpdate":   true,
	"onDuplicateKeyUpdate": true,
	"prepare":              true,
}
var terminalMethods = map[string]bool{"execute": true, "run": true, "all": true, "get": true, "values": true}
var setOperations = map[string]bool{
	"union": true, "unionAll": true, "intersect": true, "intersectAll": true, "except": true, "exceptAll": true,
}
var safeWriteSteps = map[string]bool{
	"set": true, "returning": true, "orderBy": true, "$dynamic": true, "prepare": true,
	"execute": true, "run": true, "all": true, "get": true, "values": true,
}
var drizzleFile = jsre.MustCompile(`\/node_modules\/drizzle-orm\/([\w-]+-core)\/([\w-]+(?:\/[\w-]+)*)\.d\.[cm]?ts$`, "")

// normalizeSlashes is normalizeSlashes of lib/shared/system/posix-path.ts.
// TODO(H-system): use the shared helper once shared/system lands.
func normalizeSlashes(text string) string {
	return strings.ReplaceAll(text, "\\", "/")
}

// skipOuterExpressions is ts.skipOuterExpressions(node).
func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// findStep is the inline `query.steps.find((step) => step.name === name)`; nil where TypeScript has undefined.
func findStep(query *model.DrizzleQuery, name string) *model.DrizzleStep {
	for index := range query.Steps {
		if query.Steps[index].Name == name {
			return &query.Steps[index]
		}
	}
	return nil
}

func declarationFile(name *ast.Node, typeChecker *checker.Checker) *drizzleOrigin {
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	var origin *drizzleOrigin
	for _, declaration := range symbol.Declarations {
		source := normalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName())
		match := drizzleFile.Exec(source)
		if match == nil || (origin != nil && source != origin.path) {
			return nil
		}
		container := declaration.Parent
		owner := ""
		if ast.IsInterfaceDeclaration(container) || ast.IsClassLike(container) {
			if containerName := container.Name(); containerName != nil {
				owner = containerName.Text()
			}
		}
		module, _ := match.Group(1)
		file, _ := match.Group(2)
		// Effect builders do not execute by awaiting them.
		if strings.Contains(file, "node_modules/") || strings.HasPrefix(file, "effect/") ||
			(origin != nil && origin.owner != owner) {
			return nil
		}
		origin = &drizzleOrigin{path: source, module: module, owner: owner,
			relationalModule: file == "query-builders/query"}
	}
	return origin
}

func (origin *drizzleOrigin) database() bool {
	return origin != nil && (strings.HasSuffix(origin.owner, "Database") || strings.HasSuffix(origin.owner, "Transaction"))
}

func (origin *drizzleOrigin) relational() bool {
	// The dedicated relational module can declare builders under other names.
	return origin != nil && (origin.relationalModule || strings.HasSuffix(origin.owner, "RelationalQueryBuilder"))
}

// IsPostgresTransactionWrite requires both operations to come from the
// PostgreSQL dialect, including its separate async layout.
func IsPostgresTransactionWrite(transaction, write *ast.Node, typeChecker *checker.Checker) bool {
	if transaction.Text() != "transaction" || write.Text() != "set" {
		return false
	}
	origin := declarationFile(transaction, typeChecker)
	update := declarationFile(write, typeChecker)
	return origin.database() && origin.module == "pg-core" && update != nil && update.module == origin.module
}

// IsDrizzleRelationalList is isDrizzleRelationalList. name is a MemberName.
func IsDrizzleRelationalList(name *ast.Node, checker *checker.Checker) bool {
	if name.Text() != "findMany" {
		return false
	}
	return declarationFile(name, checker).relational()
}

var drizzleSqlFile = jsre.MustCompile(`\/node_modules\/drizzle-orm\/sql\/sql\.d\.[cm]?ts$`, "")

func isDrizzleSql(argument *ast.Node, checker *checker.Checker) bool {
	if argument == nil || !ast.IsTaggedTemplateExpression(argument) {
		return false
	}
	signature := checker.GetResolvedSignature(argument)
	if signature == nil {
		return false
	}
	declaration := signature.Declaration()
	if declaration == nil || !ast.IsFunctionDeclaration(declaration) {
		return false
	}
	name := declaration.Name()
	return name != nil && name.Text() == "sql" &&
		drizzleSqlFile.Test(normalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName()))
}

var rawReadLeading = jsre.MustCompile(`^\s*(?:select|with)\b`, "i")

// rawRead returns a TaggedTemplateExpression, or nil where TypeScript has undefined.
func rawRead(call *ast.Node, context *rule.Context) *ast.Node {
	var argument *ast.Node
	if first := astkit.RawArgument(call, 0); first != nil {
		argument = skipOuterExpressions(first)
	}
	if argument == nil || !ast.IsTaggedTemplateExpression(argument) || !isDrizzleSql(argument, context.Checker) {
		return nil
	}
	template := argument.AsTaggedTemplateExpression().Template
	var leading string
	if ast.IsNoSubstitutionTemplateLiteral(template) {
		leading = template.Text()
	} else {
		leading = template.AsTemplateExpression().Head.Text()
	}
	// getText().slice(1, -1): the delimiters are one ASCII character each.
	body := context.NodeText(template)
	body = body[1 : len(body)-1]
	if rawReadLeading.Test(leading) && !strings.Contains(strings.TrimSuffix(jskit.TrimEnd(body), ";"), ";") {
		return argument
	}
	return nil
}

var batchedPrefix = jsre.MustCompile(`(?:=\s*ANY|\bIN)\s*\(\s*$`, "i")
var batchedSuffix = jsre.MustCompile(`^\s*\)`, "")

func isBatchedRawRead(raw *ast.Node, owner model.RepeatOwner, checker *checker.Checker) bool {
	template := raw.AsTaggedTemplateExpression().Template
	if !ast.IsTemplateExpression(template) {
		return false
	}
	spans := template.AsTemplateExpression().TemplateSpans.Nodes
	for index, span := range spans {
		var prefix string
		if index == 0 {
			prefix = template.AsTemplateExpression().Head.Text()
		} else {
			prefix = spans[index-1].AsTemplateSpan().Literal.Text()
		}
		spanData := span.AsTemplateSpan()
		if batchedPrefix.Test(prefix) &&
			batchedSuffix.Test(spanData.Literal.Text()) &&
			queryloopsquery.IsBatchCollection(spanData.Expression, owner, checker, 0) {
			return true
		}
	}
	return false
}

func consumesRawRead(call *ast.Node, checker *checker.Checker) bool {
	receiver := sharedmisc.OutermostExpression(call)
	member := tsx.Parent(receiver)
	if queryloopsquery.ConsumesLazyQuery(call, checker) {
		return true
	}
	if !ast.IsPropertyAccessExpression(member) || tsx.Unreparse(member.Expression()) != receiver {
		return false
	}
	switch member.Name().Text() {
	case "then", "catch", "finally", "execute":
	default:
		return false
	}
	memberParent := tsx.Parent(member)
	return ast.IsCallExpression(memberParent) && tsx.Unreparse(memberParent.Expression()) == member
}

func checkRawRead(call *ast.Node, name *ast.Node, dialect string, raw *ast.Node, context *rule.Context) {
	checker := context.Checker
	if dialect == "pg-core" && !consumesRawRead(call, checker) {
		return
	}
	owner := collections.FindRepeatOwner(call, checker)
	if owner == nil || ormorm.IsSequentialByDesign(call, owner) || isBatchedRawRead(raw, owner, checker) {
		return
	}
	if queryloopsquery.ShouldReportLoopQuery(call, checker, model.LoopQueryOptions{Owner: owner}) {
		context.Report(
			name,
			drizzleQueryInLoopRuleID,
			"This Drizzle SELECT runs once per iteration. Batch independent reads, and keep the original ordering and missing-row behavior.",
			"",
			nil,
		)
	}
}

// isBuilderRoot is isBuilderRoot, a type guard for DrizzleRoot.
func isBuilderRoot(name *ast.Node) bool {
	parent := tsx.Parent(name)
	return ast.IsPropertyAccessExpression(parent) && ast.IsCallExpression(tsx.Parent(parent))
}

// directBuilder: with withSetOperations, a chain through union/intersect/except is accepted and marked. Nil where
// TypeScript has undefined.
func directBuilder(call *ast.Node, withSetOperations bool) *model.DrizzleQuery {
	steps := []model.DrizzleStep{}
	hasSetOperation := false
	current := call
	for ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(tsx.Unreparse(current.Expression())) {
		callee := tsx.Unreparse(current.Expression())
		name := callee.Name()
		text := name.Text()
		if databaseMethods[text] || relationalMethods[text] {
			if isBuilderRoot(name) {
				return &model.DrizzleQuery{Root: name, Steps: steps, HasSetOperation: hasSetOperation}
			}
			return nil
		}
		if !builderMethods[text] && !terminalMethods[text] {
			if !withSetOperations || !setOperations[text] {
				return nil
			}
			hasSetOperation = true
		}
		steps = append(steps, model.DrizzleStep{Name: text, Call: current})
		current = skipOuterExpressions(callee.Expression())
	}
	return nil
}

func returnsThenableQuery(call *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(call), "then")
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if !(ast.IsMethodSignatureDeclaration(declaration) || ast.IsMethodDeclaration(declaration)) || declaration.QuestionToken() != nil {
			return false
		}
	}
	return true
}

// Builders chained with these never hold null in a Drizzle column definition.
var notNullBuilders = map[string]bool{"notNull": true, "primaryKey": true}

// columnDefinitions: `pgTable('name', { … })` or `pgTable('name', (t) => ({ … }))`: the object literal of column
// definitions. Nil where TypeScript has undefined.
func columnDefinitions(tableCall *ast.Node) *ast.Node {
	for _, argument := range tsx.Arguments(tableCall) {
		body := argument
		if ast.IsArrowFunction(argument) {
			body = argument.Body()
		}
		if ast.IsBlock(body) {
			continue
		}
		columns := skipOuterExpressions(body)
		if ast.IsObjectLiteralExpression(columns) {
			return columns
		}
	}
	return nil
}

// isNotNullColumn reads the table's schema declaration from source (the native checker cannot read a symbol's type),
// so a column is NOT NULL only when its definition visibly chains `.notNull()` or `.primaryKey()`.
func isNotNullColumn(table *ast.Node, fieldName string, typeChecker *checker.Checker) bool {
	name := table
	if ast.IsPropertyAccessExpression(table) {
		name = table.Name()
	}
	if !ast.IsIdentifier(name) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	target := symbol
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		target = typeChecker.GetAliasedSymbol(symbol)
	}
	var declaration *ast.Node
	if target != nil {
		declaration = target.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	tableCall := skipOuterExpressions(declaration.Initializer())
	var columns *ast.Node
	if ast.IsCallExpression(tableCall) {
		columns = columnDefinitions(tableCall)
	}
	var column *ast.Node
	if columns != nil {
		for _, property := range columns.Properties() {
			if ast.IsPropertyAssignment(property) && ast.IsIdentifier(property.Name()) && property.Name().Text() == fieldName {
				column = property
				break
			}
		}
	}
	var builder *ast.Node
	if column != nil {
		builder = tsx.Unreparse(column.Initializer())
	}
	for builder != nil && ast.IsCallExpression(builder) {
		callee := tsx.Unreparse(builder.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			return false
		}
		if notNullBuilders[callee.Name().Text()] {
			return true
		}
		builder = tsx.Unreparse(callee.Expression())
	}
	return false
}

const unfilteredMutationMessage = "This Drizzle mutation has no effective WHERE condition, so it changes or deletes every row. Add `.where(and(scope, eq(table.id, id)))` unless a whole-table change is intended."

func unfilteredWriteMessage(query *model.DrizzleQuery, typeChecker *checker.Checker) string {
	if query.Root.Text() != "update" {
		return unfilteredMutationMessage
	}
	var fields *ast.Node
	if set := findStep(query, "set"); set != nil {
		if assignments := astkit.RawArgument(set.Call, 0); assignments != nil {
			fields = skipOuterExpressions(assignments)
		}
	}
	if fields == nil || !ast.IsObjectLiteralExpression(fields) || len(fields.Properties()) != 1 {
		return unfilteredMutationMessage
	}
	field := fields.Properties()[0]
	if !ast.IsPropertyAssignment(field) {
		return unfilteredMutationMessage
	}
	value := skipOuterExpressions(tsx.Unreparse(field.Initializer()))
	if value.Kind != ast.KindTrueKeyword && value.Kind != ast.KindFalseKeyword {
		return unfilteredMutationMessage
	}
	table := astkit.RawArgument(tsx.Parent(tsx.Parent(query.Root)), 0)
	if table != nil && ast.IsIdentifier(field.Name()) && isNotNullColumn(table, field.Name().Text(), typeChecker) {
		return "This unfiltered UPDATE rewrites every row with the same boolean, including rows already holding it. The column is declared NOT NULL, so add `.where(ne(column, value))` unless unchanged rows need locks, triggers or returned values."
	}
	return "This unfiltered UPDATE rewrites every row with the same boolean, including rows already holding it. Add a null-safe filter such as `.where(sql`${column} is distinct from ${value}`)` unless unchanged rows need locks, triggers or returned values."
}

func isExecutableChain(query *model.DrizzleQuery, explicit bool, awaited bool) bool {
	operation := query.Root.Text()
	names := make([]string, 0, len(query.Steps))
	includes := map[string]bool{}
	for _, step := range query.Steps {
		names = append(names, step.Name)
		includes[step.Name] = true
	}
	if strings.HasPrefix(operation, "select") && !includes["from"] {
		return false
	}
	if operation == "update" && !includes["set"] {
		return false
	}
	if operation == "insert" && !includes["values"] {
		return false
	}
	// prepare() builds a reusable statement; it runs only on a subsequent execution call.
	if len(names) > 0 && names[0] == "prepare" {
		return false
	}
	return explicit || awaited
}

var tautologyText = jsre.MustCompile(`^(?:true|1\s*=\s*1)$`, "i")
var drizzleConditionsFile = jsre.MustCompile(`\/node_modules\/drizzle-orm\/sql\/expressions\/conditions\.d\.[cm]?ts$`, "")

func ineffectivePredicate(expression *ast.Node, typeChecker *checker.Checker) bool {
	argument := skipOuterExpressions(expression)
	if ast.IsVoidExpression(argument) {
		return true
	}
	if ast.IsIdentifier(argument) {
		if argument.Text() != "undefined" {
			return false
		}
		symbol := typeChecker.GetSymbolAtLocation(argument)
		return symbol == nil || symbol.ValueDeclaration == nil
	}
	if ast.IsTaggedTemplateExpression(argument) &&
		ast.IsStringLiteralLike(argument.AsTaggedTemplateExpression().Template) &&
		tautologyText.Test(jskit.Trim(argument.AsTaggedTemplateExpression().Template.Text())) {
		return isDrizzleSql(argument, typeChecker)
	}
	if !ast.IsCallExpression(argument) {
		return false
	}
	var declaration *ast.Node
	if signature := typeChecker.GetResolvedSignature(argument); signature != nil {
		declaration = signature.Declaration()
	}
	declaredName := ""
	hasDeclaredName := false
	if declaration != nil && ast.IsFunctionDeclaration(declaration) {
		if name := declaration.Name(); name != nil {
			declaredName = name.Text()
			hasDeclaredName = true
		}
	}
	if declaration == nil ||
		!hasDeclaredName ||
		(declaredName != "and" && declaredName != "or") ||
		!drizzleConditionsFile.Test(normalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName())) {
		return false
	}
	// Drizzle discards undefined arguments in and()/or(), then returns undefined for an empty group.
	// A SQL tautology still has a value, so it cannot be treated as an absent argument to OR/AND.
	for _, condition := range tsx.Arguments(argument) {
		if ast.IsTaggedTemplateExpression(skipOuterExpressions(condition)) || !ineffectivePredicate(condition, typeChecker) {
			return false
		}
	}
	return true
}

// chainCall: a Drizzle call whose result is awaited, returned or executed, with the builder chain it ends, if any. Nil
// where TypeScript has undefined.
func chainCall(call *ast.Node, withSetOperations bool, typeChecker *checker.Checker) *drizzleChain {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return nil
	}
	method := access.Name().Text()
	possibleTerminal := terminalMethods[method]
	if !possibleTerminal &&
		!builderMethods[method] &&
		!databaseMethods[method] &&
		!relationalMethods[method] &&
		!(withSetOperations && setOperations[method]) {
		return nil
	}
	awaited := queryloopsquery.AwaitedResult(call) != nil
	// Promise combinators and async returns adopt thenables. Merely mapping
	// a collection to unexecuted builders does not trigger a query.
	adopted := !awaited && queryloopsquery.ConsumesLazyQuery(call, typeChecker)
	if !awaited && !adopted && !possibleTerminal {
		return nil
	}
	return &drizzleChain{
		access:           access,
		method:           method,
		possibleTerminal: possibleTerminal,
		awaited:          awaited,
		adopted:          adopted,
		query:            directBuilder(call, withSetOperations),
	}
}

// isExplicitTerminal: on Drizzle insert builders, values(rows) constructs the query rather than executing it.
func isExplicitTerminal(query *model.DrizzleQuery, method string, possibleTerminal bool) bool {
	isInsertValues := query.Root.Text() == "insert" && method == "values" && len(query.Steps) == 1
	return possibleTerminal && !isInsertValues
}

// isSupportedRoot: the chain's root resolves to a supported Drizzle dialect's database or relational query API.
func isSupportedRoot(fileSystem vfs.FS, query *model.DrizzleQuery, method string, explicit bool, typeChecker *checker.Checker) bool {
	origin := declarationFile(query.Root, typeChecker)
	// Without drizzle's types the dialect is unknown, so only a call that is not an explicit terminal
	// can be taken.
	if origin == nil && typeChecker.GetSymbolAtLocation(query.Root) == nil {
		if fileSystem == nil {
			// A caller without a context: the program the checker belongs to holds the recording file system.
			fileSystem = rule.ProgramOfChecker(typeChecker).FS
		}
		fallback := perfanalysis.ModelFallback(fileSystem, tsx.Parent(query.Root), typeChecker)
		return fallback != nil && fallback.Orm == model.ModelFamilyDrizzle && (!explicit || method == "execute")
	}
	supported := origin.database()
	if relationalMethods[query.Root.Text()] {
		supported = origin.relational()
	}
	return supported && (!explicit || method == "execute" || origin.module == "sqlite-core")
}

// ExecutedQueryIn is executedQuery: the executed Drizzle chain at `call`, including set operations, for checks that
// inspect the tables it reads; nil where TypeScript returns undefined. The model fallback reads fileSystem
// (`context.FS()`), and a nil one is resolved through the checker's program.
func ExecutedQueryIn(fileSystem vfs.FS, call *ast.Node, typeChecker *checker.Checker) *model.DrizzleQuery {
	chain := chainCall(call, true, typeChecker)
	if chain == nil || chain.query == nil {
		return nil
	}
	explicit := isExplicitTerminal(chain.query, chain.method, chain.possibleTerminal)
	if !isExecutableChain(chain.query, explicit, chain.awaited || chain.adopted) {
		return nil
	}
	if isSupportedRoot(fileSystem, chain.query, chain.method, explicit, typeChecker) {
		return chain.query
	}
	return nil
}

func checkTerminalCall(call *ast.Node, chain *drizzleChain, context *rule.Context) {
	// An alias or prepared statement can prove execution without its earlier WHERE clauses.
	access, method, possibleTerminal := chain.access, chain.method, chain.possibleTerminal
	if !possibleTerminal || !collections.IsRepeated(call, context.Checker) {
		return
	}
	origin := declarationFile(access.Name(), context.Checker)
	if origin.database() && method == "execute" {
		if raw := rawRead(call, context); raw != nil {
			checkRawRead(call, access.Name(), origin.module, raw, context)
		}
		return
	}
	if origin == nil || !ownerTypeSuffix.Test(origin.owner) {
		return
	}
	if !ormorm.IsSequentialByDesign(call, collections.FindRepeatOwner(call, context.Checker)) &&
		queryloopsquery.ShouldReportLoopQuery(call, context.Checker, model.LoopQueryOptions{}) {
		context.Report(
			access.Name(),
			drizzleQueryInLoopRuleID,
			"This Drizzle statement runs once per iteration, adding a round trip per item. Batch independent work with `inArray(column, ids)` or a single `.values(rows)` insert; keep ordering and transaction semantics.",
			"",
			nil,
		)
	}
}

var ownerTypeSuffix = jsre.MustCompile(`(?:PreparedQuery|SelectBase|InsertBase|DeleteBase|UpdateBase|RelationalQuery)$`, "")

func batchWhere(query *model.DrizzleQuery, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	var condition *ast.Node
	if where := findStep(query, "where"); where != nil {
		if predicate := astkit.RawArgument(where.Call, 0); predicate != nil {
			condition = skipOuterExpressions(predicate)
		}
	}
	if condition == nil || !ast.IsCallExpression(condition) || len(tsx.Arguments(condition)) != 2 {
		return false
	}
	helper := coresyntaxast.ImportedMember(tsx.Unreparse(condition.Expression()), typeChecker)
	return helper != nil &&
		helper.Module == "drizzle-orm" &&
		helper.Exported != nil && *helper.Exported == "inArray" &&
		queryloopsquery.IsBatchCollection(tsx.Arguments(condition)[1], owner, typeChecker, 0)
}

// CheckDrizzleCall is checkDrizzleCall.
func CheckDrizzleCall(call *ast.Node, context *rule.Context) {
	chain := chainCall(call, false, context.Checker)
	if chain == nil {
		return
	}
	method, possibleTerminal, query := chain.method, chain.possibleTerminal, chain.query
	if query == nil {
		checkTerminalCall(call, chain, context)
		return
	}

	explicit := isExplicitTerminal(query, method, possibleTerminal)
	if !isExecutableChain(query, explicit, chain.awaited || chain.adopted) {
		return
	}
	repeated := collections.IsRepeated(call, context.Checker)
	write := query.Root.Text() == "update" || query.Root.Text() == "delete"
	if !repeated && !write {
		return
	}
	if !isSupportedRoot(context.FS(), query, method, explicit, context.Checker) {
		return
	}
	if chain.adopted && !explicit && !returnsThenableQuery(call, context.Checker) {
		return
	}

	var insertRows *ast.Node
	if repeated && query.Root.Text() == "insert" {
		if values := findStep(query, "values"); values != nil {
			insertRows = astkit.RawArgument(values.Call, 0)
		}
	}
	var owner model.RepeatOwner
	if repeated {
		owner = collections.FindRepeatOwner(call, context.Checker)
	}
	if owner != nil &&
		!ormorm.IsSequentialByDesign(call, owner) &&
		!batchWhere(query, owner, context.Checker) &&
		queryloopsquery.ShouldReportLoopQuery(call, context.Checker, model.LoopQueryOptions{InsertRows: insertRows, Owner: owner}) {
		context.Report(
			query.Root,
			drizzleQueryInLoopRuleID,
			"This Drizzle query runs once per iteration, adding a round trip per item. Batch independent work with `inArray(column, ids)` or a single `.values(rows)` insert; keep ordering and transaction semantics.",
			"",
			nil,
		)
	}
	if !write {
		return
	}
	for _, step := range query.Steps {
		if step.Name != "where" && !safeWriteSteps[step.Name] {
			return
		}
	}
	// Dynamic Drizzle builders replace an earlier WHERE clause with the last one.
	var where *ast.Node
	if step := findStep(query, "where"); step != nil {
		where = step.Call
	}
	if where == nil || len(tsx.Arguments(where)) == 0 || ineffectivePredicate(tsx.Arguments(where)[0], context.Checker) {
		context.Report(query.Root, drizzleUnfilteredWriteRuleID, unfilteredWriteMessage(query, context.Checker), "", nil)
	}
}
