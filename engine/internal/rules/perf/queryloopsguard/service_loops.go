package queryloopsguard

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormorm"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormormloop"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormtypeorm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopstransaction"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/servicecallsservice"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A database, cache or queue call and any intervening project functions.
type operation struct {
	model.EffectSite
	family, label string
	via           []string
}

type bodySummary struct {
	operations, scopedReads []operation
	callees                 []*ast.Node
	memberCalls             map[*ast.Node][]*ast.Node
}

type taggedQuerySite struct {
	family, label string
	at            *ast.Node
}

const serviceLoopsRuleID = "service-query-in-loop"

// The message names a few operations; the rest are summarized by the count.
const maxListedOperations = 4

// Wrappers up to this many statements are followed into the project functions they call.
const maxWrapperStatements = 5

// Callbacks handed to these wrappers run only on a cache miss.
var cacheWrapperName = jsre.MustCompile("^(?:(?:get|fetch|load|read)Or(?:Set|Fetch|Load|Compute|Cache)|remember|memoi[sz]e|cached|withCache)", "i")
var cacheReceiverName = jsre.MustCompile("cache", "i")

// A summary names functions in other files, so a watch refresh that reuses this file's syntax tree must not reuse it.
var summariesByChecker = rule.NewKey[map[*ast.Node]*bodySummary]("R-perf-query-loops-guard.summariesByChecker")

func receiverLabel(receiver *ast.Node) string {
	current := ast.SkipOuterExpressions(receiver, ast.OEKAll)
	// Walk a builder chain back to the object it started from.
	for ast.IsCallExpression(current) {
		access := tsx.Unreparse(current.Expression())
		if !ast.IsPropertyAccessExpression(access) {
			break
		}
		current = ast.SkipOuterExpressions(access.Expression(), ast.OEKAll)
	}
	if ast.IsIdentifier(current) {
		return current.Text()
	}
	if ast.IsPropertyAccessExpression(current) {
		return current.Name().Text()
	}
	return "db"
}

// Functions only returned or stored run later, if ever. A loader handed to a cache wrapper runs only on a miss.
func runsWithBody(node *ast.Node) bool {
	if !ast.IsArrowFunction(node) && !ast.IsFunctionExpression(node) {
		return false
	}
	expression := node
	for ast.IsParenthesizedExpression(tsx.Parent(expression)) {
		expression = tsx.Parent(expression)
	}
	parent := tsx.Parent(expression)
	return ast.IsCallExpression(parent) && slices.ContainsFunc(tsx.Arguments(parent), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == expression }) && !isCacheWrapper(parent)
}

func isCacheWrapper(call *ast.Node) bool {
	callee := tsx.Unreparse(call.Expression())
	if ast.IsIdentifier(callee) {
		return cacheWrapperName.Test(callee.Text())
	}
	name, known := coresyntaxast.StaticMemberName(callee)
	return known && (cacheWrapperName.Test(name) ||
		// cache-manager style cache.wrap(key, load).
		(name == "wrap" && cacheReceiverName.Test(receiverLabel(callee.Expression()))))
}

func transactionFamily(target *ast.Node) string {
	owningPackage, _ := perfanalysis.PackageOf(target)
	if owningPackage == "@prisma/client" || owningPackage == ".prisma" || ormprisma.IsGeneratedPrismaFile(ast.GetSourceFileOfNode(target)) {
		return "prisma"
	}
	if owningPackage != "" {
		if entry := ormormloop.FamilyEntry(owningPackage); entry != nil {
			return entry.Family
		}
	}
	return ""
}

// tx.$executeRaw and sql tagged templates of an executing client are queries written as templates.
func taggedQuery(fileSystem vfs.FS, node *ast.Node, typeChecker *checker.Checker) *taggedQuerySite {
	tag := tsx.Unreparse(node.AsTaggedTemplateExpression().Tag)
	if ast.IsPropertyAccessExpression(tag) && reportcontextunit.PrismaRawTags.Has(tag.Name().Text()) {
		if symbol := typeChecker.GetSymbolAtLocation(tag.Name()); symbol != nil && len(symbol.Declarations) > 0 {
			if family, _ := ormormloop.OperationFamilyWithFileSystem(fileSystem, tag.Name().Text(), symbol.Declarations[0]); family == "prisma" {
				return &taggedQuerySite{"prisma", receiverLabel(tag.Expression()) + "." + tag.Name().Text(), tag.Name()}
			}
		}
		return nil
	}
	if !ast.IsIdentifier(tag) && !ast.IsPropertyAccessExpression(tag) {
		return nil
	}
	symbol := typeChecker.GetTypeAtLocation(tag).Symbol()
	if symbol == nil {
		return nil
	}
	for _, declaration := range symbol.Declarations {
		packageName, _ := perfanalysis.PackageOf(declaration)
		if reportcontextunit.ExecutingTagPackages.Has(packageName) {
			name := tag
			if !ast.IsIdentifier(tag) {
				name = tag.Name()
			}
			return &taggedQuerySite{"pg", name.Text(), tag}
		}
	}
	return nil
}

func operationAt(file *ast.SourceFile, node *ast.Node, family, label string) operation {
	line, character := tsx.ECMALineAndCharacter(file, tsx.Start(file, node))
	return operation{EffectSite: model.EffectSite{File: file.FileName(), Line: line + 1, Column: character + 1}, family: family, label: label}
}

// The client family of a call that resolves to a declaration outside the project.
func resolvedTargetFamily(fileSystem vfs.FS, method string, target, access *ast.Node, typeChecker *checker.Checker) string {
	if family, _ := ormormloop.OperationFamilyWithFileSystem(fileSystem, method, target); family != "" {
		return family
	}
	// A property typed by a function alias resolves to the alias; the property itself names the owning type.
	if target.Kind != ast.KindMethodSignature && !ast.IsMethodDeclaration(target) {
		if symbol := typeChecker.GetSymbolAtLocation(access.Name()); symbol != nil && len(symbol.Declarations) > 0 && symbol.Declarations[0] != target {
			if family, _ := ormormloop.OperationFamilyWithFileSystem(fileSystem, method, symbol.Declarations[0]); family != "" {
				return family
			}
		}
	}
	// A source-only MikroORM stub can declare the method without naming a recognized package.
	if reportcontextunit.MikroOrmOperations.Has(method) && relcore.DeclaredMikroOrmOwner(tsx.Unreparse(access.Expression()), typeChecker, nil) != nil {
		return "mikro-orm"
	}
	return ""
}

type memberCallSite struct {
	summary      *bodySummary
	file         *ast.SourceFile
	node, access *ast.Node
	chained      map[*ast.Node]bool
	typeChecker  *checker.Checker
}

func summarizeMemberCall(fileSystem vfs.FS, site memberCallSite) {
	summary, file, node, access, typeChecker := site.summary, site.file, site.node, site.access, site.typeChecker
	method := access.Name().Text()
	receiver := tsx.Unreparse(access.Expression())
	operationLabel := receiverLabel(receiver) + "." + method
	target := ormormloop.ServiceSignatureDeclaration(node, typeChecker)
	// BEGIN and COMMIT add a round trip around the work inside the callback, which is counted too.
	if target != nil && reportcontextunit.TransactionMethods.Has(method) && !ormormloop.IsProjectFunction(target) {
		if family := transactionFamily(target); family != "" {
			summary.operations = append(summary.operations, operationAt(file, access.Name(), family, operationLabel))
		}
	}
	if target != nil && ormormloop.IsProjectFunction(target) {
		summary.callees = append(summary.callees, target)
		summary.memberCalls[target] = append(summary.memberCalls[target], node)
		return
	}
	if site.chained[node] {
		return
	}
	if target != nil {
		family := resolvedTargetFamily(fileSystem, method, target, access, typeChecker)
		// Builders of these families run only when the finished chain is awaited.
		if family == "" || ((family == "knex" || family == "objection") && !runsBuilder(node, typeChecker)) {
			return
		}
		markInnerQueryCalls(access, site.chained)
		summary.operations = append(summary.operations, operationAt(file, access.Name(), family, operationLabel))
		return
	}
	var sourceFamily string
	switch {
	case servicecallsservice.ProvenSourcePrismaRead(fileSystem, node, access, typeChecker):
		sourceFamily = "prisma"
	case reportcontextunit.TypeormOperations.Has(method) && relcore.DeclaredTypeormOwner(receiver, typeChecker) != nil:
		sourceFamily = "typeorm"
	case reportcontextunit.MikroOrmOperations.Has(method) && relcore.DeclaredMikroOrmOwner(receiver, typeChecker, nil) != nil:
		sourceFamily = "mikro-orm"
	case servicecallsservice.ProvenSourceMongoOperation(access, typeChecker):
		sourceFamily = "mongodb"
	case servicecallsservice.ExecutedMongooseQuery(fileSystem, node, access, typeChecker):
		sourceFamily = "mongoose"
	default:
		if servicecallsservice.ProvenSourceSequelizeScopeRead(node, access, typeChecker) {
			summary.scopedReads = append(summary.scopedReads, operationAt(file, access.Name(), "sequelize", operationLabel))
		}
		return
	}
	markInnerQueryCalls(access, site.chained)
	summary.operations = append(summary.operations, operationAt(file, access.Name(), sourceFamily, operationLabel))
}

// Only the last step of a Knex or Objection chain decides whether it runs.
func continuesChain(node *ast.Node) bool {
	expression := node
	for ast.IsParenthesizedExpression(tsx.Parent(expression)) {
		expression = tsx.Parent(expression)
	}
	parent := tsx.Parent(expression)
	return ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == expression
}

// The chain sends the statement only when consumed or returned for the caller to await.
func runsBuilder(node *ast.Node, typeChecker *checker.Checker) bool {
	if continuesChain(node) {
		return false
	}
	outer := sharedmisc.OutermostExpression(node)
	parent := tsx.Parent(outer)
	return queryloopsquery.ConsumesLazyQuery(node, typeChecker) || ast.IsReturnStatement(parent) || (ast.IsArrowFunction(parent) && tsx.Unreparse(parent.Body()) == outer)
}

func summarize(declaration *ast.Node, typeChecker *checker.Checker, fileSystem vfs.FS, cache map[*ast.Node]*bodySummary) *bodySummary {
	if cached := cache[declaration]; cached != nil {
		return cached
	}
	summary := &bodySummary{memberCalls: make(map[*ast.Node][]*ast.Node)}
	cache[declaration] = summary
	file := ast.GetSourceFileOfNode(declaration)
	// Inner steps of a chain that already ends in a counted operation, such as update() before execute().
	chained := make(map[*ast.Node]bool)
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) && node != declaration && !summarizeCallback(node, typeChecker) {
			return
		}
		// Work in a catch block runs on failures only, not once per item.
		if ast.IsClassLike(node) || ast.IsCatchClause(node) {
			return
		}
		if ast.IsTaggedTemplateExpression(node) {
			if query := taggedQuery(fileSystem, node, typeChecker); query != nil {
				summary.operations = append(summary.operations, operationAt(file, query.at, query.family, query.label))
			}
		}
		if ast.IsCallExpression(node) {
			// A memoised load runs once per distinct key, not once per call.
			if queryloopsquery.IsMemoised(node, typeChecker, nil) {
				return
			}
			access := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(access) {
				summarizeMemberCall(fileSystem, memberCallSite{summary, file, node, access, chained, typeChecker})
			} else if ast.IsIdentifier(access) {
				if local := ormormloop.ServiceSignatureDeclaration(node, typeChecker); ormormloop.IsProjectFunction(local) {
					summary.callees = append(summary.callees, local)
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(tsx.Unreparse(declaration.Body()))
	return summary
}

func markInnerQueryCalls(access *ast.Node, chained map[*ast.Node]bool) {
	for step := tsx.Unreparse(access.Expression()); ast.IsCallExpression(step); {
		chained[step] = true
		callee := tsx.Unreparse(step.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			break
		}
		step = tsx.Unreparse(callee.Expression())
	}
}

func isDirectCallOnDeclaringClass(call, callee *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsMethodDeclaration(callee) || !ast.IsClassDeclaration(tsx.Parent(callee)) {
		return false
	}
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return false
	}
	receiver := ast.SkipOuterExpressions(access.Expression(), ast.OEKAll)
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := perfanalysis.ResolvedSymbol(receiver, typeChecker)
	return symbol != nil && symbol.ValueDeclaration == tsx.Parent(callee) && perfanalysis.StableModelBinding(receiver, typeChecker)
}

func distinctOperations(operations []operation) []operation {
	seen := make(map[string]bool)
	var result []operation
	for _, item := range operations {
		site := item.File + ":" + jskit.NumberToString(float64(item.Line)) + ":" + jskit.NumberToString(float64(item.Column)) + ":" + item.label
		if !seen[site] {
			seen[site] = true
			result = append(result, item)
		}
	}
	return result
}

// Include the direct operations and one hop through short wrappers. Deeper calls in larger
// helpers can be incidental work, such as writing an audit row.
func calleeOperations(call, callee *ast.Node, context *model.PerformanceRuleContext) (operations []operation, complete, needsDeepSummary bool) {
	typeChecker := context.Checker
	cache := summariesByChecker.InProgram(context.Program, func() map[*ast.Node]*bodySummary { return make(map[*ast.Node]*bodySummary) })
	summary := summarize(callee, typeChecker, context.FS(), cache)
	operations = slices.Clone(summary.operations)
	complete = true
	if len(summary.scopedReads) > 0 {
		if isDirectCallOnDeclaringClass(call, callee, typeChecker) {
			operations = append(operations, summary.scopedReads...)
		} else {
			complete = false
		}
	}
	statements := 1
	if body := tsx.Unreparse(callee.Body()); ast.IsBlock(body) {
		statements = len(tsx.Statements(body))
	}
	for _, nested := range jskit.NewSet(summary.callees...).Values() {
		if nested == callee {
			continue
		}
		body := summarize(nested, typeChecker, context.FS(), cache)
		if statements <= maxWrapperStatements {
			operations = append(operations, body.operations...)
		} else if len(body.operations) > 0 {
			needsDeepSummary = true
		}
		if len(body.scopedReads) > 0 {
			if statements <= maxWrapperStatements && slices.ContainsFunc(summary.memberCalls[nested], func(call *ast.Node) bool { return isDirectCallOnDeclaringClass(call, nested, typeChecker) }) {
				operations = append(operations, body.scopedReads...)
			} else {
				complete = false
			}
		}
		if slices.ContainsFunc(body.callees, func(inner *ast.Node) bool { return inner != callee && inner != nested }) {
			complete = false
			needsDeepSummary = true
		}
	}
	return distinctOperations(operations), complete, needsDeepSummary
}

// HTTP calls belong to http-call-without-timeout.
func summarizedOperations(call *ast.Node, program *compiler.Program) ([]operation, bool) {
	summary := FunctionSummaries(program).SummaryOfCall(call)
	if summary == nil {
		return nil, false
	}
	var operations []operation
	for _, query := range summary.Queries {
		if query.Fact.Kind != "http" {
			operations = append(operations, operation{query.Fact.EffectSite, query.Fact.Family, query.Fact.Label, query.Via})
		}
	}
	return operations, summary.Complete
}

func contains(outer, inner *ast.Node) bool {
	return ast.GetSourceFileOfNode(outer) == ast.GetSourceFileOfNode(inner) && outer.Pos() <= inner.Pos() && inner.End() <= outer.End()
}

// The project functions between the callee and the first listed operation, outermost first.
func operationPath(operations []operation) string {
	if len(operations[0].via) == 0 {
		return ""
	}
	return "`" + strings.Join(operations[0].via, "` -> `") + "`"
}

func batchReads(family string) string {
	switch family {
	case "prisma":
		return "one `{ in: ids }` read"
	case "typeorm":
		return "one `In(ids)` read"
	case "sequelize":
		return "one `[Op.in]: ids` read"
	case "mongoose", "mongodb":
		return "one `$in` read"
	case "drizzle":
		return "one `inArray()` read"
	case "mikro-orm":
		return "one `{ id: ids }` read"
	case "payload":
		return "one `find` with `where: { id: { in: ids } }`"
	case "pg":
		return "one `= ANY($1)` read"
	case "knex":
		return "one `whereIn(column, ids)` read"
	case "kysely":
		return "one `where('id', 'in', ids)` read"
	case "objection":
		return "one `findByIds(ids)` read"
	case "mysql2":
		return "one `WHERE id IN (?)` read"
	}
	return ""
}

// The site fixes read the client family from these markers, so a write-only loop names its key shape too.
func batchWrites(family string) string {
	switch family {
	case "prisma":
		return "one bulk write over `{ in: ids }`"
	case "typeorm":
		return "one bulk write over `In(ids)`"
	}
	return ""
}

func cacheFamily(family string) bool {
	return family == "redis" || family == "queue"
}

// Generic entry points such as query, execute and $transaction can do either, so they stay unclassified.
var readMethod = jsre.MustCompile("^(?:find|get|fetch|load|read|select|list|search|lookup|retrieve|count|exists|aggregate)", "i")
var writeMethod = jsre.MustCompile("^(?:create|insert|update|upsert|delete|destroy|remove|save|set|add|put|patch|increment|decrement)", "i")

const neutralAdvice = "one batched query"

func accessOf(item operation) string {
	method := item.label[strings.LastIndexByte(item.label, '.')+1:]
	if readMethod.Test(method) {
		return "read"
	}
	if writeMethod.Test(method) {
		return "write"
	}
	return ""
}

// Suggests the batch that matches what the loop does. Keep the first applicable advice in family order.
func databaseAdvice(operations []operation) []string {
	if len(operations) == 0 {
		return nil
	}
	var readAdvice, writeAdvice string
	var reads, writes bool
	for _, item := range operations {
		switch accessOf(item) {
		case "read":
			reads = true
		case "write":
			writes = true
		default:
			return []string{neutralAdvice}
		}
		if readAdvice == "" {
			readAdvice = batchReads(item.family)
		}
		if writeAdvice == "" {
			writeAdvice = batchWrites(item.family)
		}
	}
	if readAdvice == "" {
		readAdvice = "one set-based read"
	}
	if writeAdvice == "" {
		writeAdvice = "one bulk write"
	}
	if reads && writes {
		return []string{readAdvice, writeAdvice}
	}
	if reads {
		return []string{readAdvice}
	}
	return []string{writeAdvice}
}

func batchAdvice(operations []operation) string {
	var database []operation
	var redis, queue bool
	for _, item := range operations {
		switch item.family {
		case "redis":
			redis = true
		case "queue":
			queue = true
		default:
			database = append(database, item)
		}
	}
	parts := databaseAdvice(database)
	if redis {
		parts = append(parts, "one Redis pipeline or multi-key command")
	}
	if queue {
		parts = append(parts, "one `addBulk()`")
	}
	return strings.Join(parts, ", ")
}

func operationNoun(families *jskit.Set[string], count int) string {
	plural := "s"
	if count == 1 {
		plural = ""
	}
	database := slices.ContainsFunc(families.Values(), func(family string) bool { return !cacheFamily(family) })
	if families.Has("queue") {
		kinds := []string{"queue"}
		if families.Has("redis") {
			kinds = append(kinds, "Redis")
		}
		if database {
			kinds = append(kinds, "database")
		}
		return strings.Join(kinds, " and ") + " call" + plural
	}
	if !database {
		return "Redis command" + plural
	}
	if families.Has("redis") {
		return "database and Redis call" + plural
	}
	return "database call" + plural
}

func describe(operations []operation) string {
	groups := jskit.NewMap[string, []operation]()
	for _, item := range operations[:min(len(operations), maxListedOperations)] {
		group, _ := groups.Get(item.File)
		groups.Set(item.File, append(group, item))
	}
	var parts []string
	for _, file := range groups.Keys() {
		group, _ := groups.Get(file)
		jskit.SortStable(group, func(left, right operation) int { return left.Line - right.Line })
		var labels []string
		for _, item := range group {
			labels = append(labels, item.label)
		}
		base := strings.TrimRight(system.NormalizeSlashes(file), "/")
		base = base[strings.LastIndexByte(base, '/')+1:]
		parts = append(parts, strings.Join(labels, ", ")+" in "+base+":"+jskit.NumberToString(float64(group[0].Line)))
	}
	description := strings.Join(parts, "; ")
	if unlisted := len(operations) - maxListedOperations; unlisted > 0 {
		description += " and " + jskit.NumberToString(float64(unlisted)) + " more"
	}
	return description
}

// The callee commits or locks in its own transaction step, called one item at a time on purpose.
// Test, seed and tooling sources get their context from review-context, like the other per-item query rules.
func perItemTransactionReason(node *ast.Node, owner model.RepeatOwner, operations []operation, typeChecker *checker.Checker) string {
	if !slices.ContainsFunc(operations, func(item operation) bool {
		return reportcontextunit.TransactionMethods.Has(item.label[strings.LastIndexByte(item.label, '.')+1:])
	}) {
		return ""
	}
	if ormorm.SortedBeforeLoop(owner, typeChecker) && ormorm.PassesTransactionClient(node, typeChecker) {
		return "The loop walks ids sorted just before it and hands each call the transaction client, and the callee runs its own transaction step that locks rows, so the fixed order keeps concurrent writers from deadlocking. A batch version must lock every row in the same order in one statement (for example `SELECT ... ORDER BY id FOR UPDATE`). Review if the list can grow large."
	}
	if ormorm.StopsOnLostLease(owner, typeChecker) {
		return "The job stops between items once its lease is lost, and each call commits in its own transaction, so finished items stay done and the next run resumes the rest. A batch version must keep those commit points. Review if the list can grow large."
	}
	return ""
}

func shouldSkipLoop(node *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	collection := ormormloop.IteratedCollection(owner)
	return servicecallsservice.CallsInjectedInstance(node, owner, typeChecker) ||
		ormormloop.IsConstantCollection(collection, typeChecker, 0) ||
		(ast.IsForInStatement(owner) && collection != nil && ormormloop.IsConstantObject(collection, typeChecker)) ||
		ormormloop.HasLiteralDomain(owner, typeChecker) ||
		ormorm.IsSequentialByDesign(node, owner) ||
		!queryloopsquery.ShouldReportLoopQuery(node, typeChecker, model.LoopQueryOptions{Owner: owner})
}

type loopCall struct {
	owner       model.RepeatOwner
	declaration model.FunctionWithBody
}

func loopCallOf(node *ast.Node, typeChecker *checker.Checker) *loopCall {
	callee := tsx.Unreparse(node.Expression())
	if !isStaticLoopCallee(callee) {
		return nil
	}
	owner := collections.FindRepeatOwner(node, typeChecker)
	// Syntax first: on the native engine every checker request is a synchronous round trip.
	if owner == nil || ormormloop.IteratedCollection(owner) == nil || ormormloop.InsideCatch(node, owner) {
		return nil
	}
	declaration := ormormloop.ServiceSignatureDeclaration(node, typeChecker)
	if !ormormloop.IsProjectFunction(declaration) || contains(declaration, node) {
		return nil
	}
	return &loopCall{owner, declaration}
}

type reachedViaCall struct {
	operations, primaryOperations []operation
	deep, complete                bool
}

func reachedOperations(node, declaration *ast.Node, context *model.PerformanceRuleContext) reachedViaCall {
	// The cached summary rules out most calls before the per-call loop and argument checks.
	shallow, complete, needsDeepSummary := calleeOperations(node, declaration, context)
	if !needsDeepSummary {
		return reachedViaCall{shallow, shallow, false, complete}
	}
	nested, nestedComplete := summarizedOperations(node, context.Program.TS)
	primary := shallow
	if len(shallow) == 0 {
		primary = nested
	}
	return reachedViaCall{distinctOperations(append(shallow, nested...)), primary, len(shallow) == 0, complete && nestedComplete}
}

func isReportedElsewhere(node *ast.Node, call *loopCall, operations []operation, context *model.PerformanceRuleContext) bool {
	typeChecker := context.Checker
	if shouldSkipLoop(node, call.owner, typeChecker) || ormormloop.PassesCollection(context.FS(), node, call.declaration, call.owner, typeChecker) {
		return true
	}
	if queryloopstransaction.IsThrowOnMissValidation(node, call.owner, call.declaration, typeChecker) {
		return true
	}
	// typeorm-transaction-in-loop already reports a per-item call to a transaction wrapper.
	if ormtypeorm.TransactionLoopTarget(node, typeChecker) != nil {
		return true
	}
	// queue-add-in-loop already reports a per-item call to a wrapper that only enqueues.
	return !slices.ContainsFunc(operations, func(item operation) bool { return item.family != "queue" }) && wrappedQueueAdd(node, context) != nil
}

func perItemCost(owner model.RepeatOwner, typeChecker *checker.Checker) string {
	if combinator, _ := collections.PromiseCombinatorOf(owner, typeChecker); combinator != "" {
		return "Calls for different items passed to `Promise." + combinator + "` can overlap and increase concurrent load."
	}
	return "Calling it in the loop can repeat this work for multiple items."
}

func reportLegacyMongoLoop(node *ast.Node, context *model.PerformanceRuleContext) bool {
	callee := tsx.Unreparse(node.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	legacyMongo := servicecallsservice.LegacyMongoServiceLoop(context.FS(), node, context.Program.TS)
	if legacyMongo == nil || ormormloop.InsideCatch(node, legacyMongo.Owner) || shouldSkipLoop(node, legacyMongo.Owner, context.Checker) {
		return false
	}
	query := legacyMongo.Operation
	label := ormormloop.CalleeLabel(node)
	receiver := receiverLabel(query.Expression())
	site := operationAt(ast.GetSourceFileOfNode(query), query.Name(), "mongodb", receiver)
	related := rule.NewObject().Set("file", context.Scan.RelativeToWorkingDirectory(site.File)).Set("line", site.Line).Set("column", site.Column).Set("message", "The MongoDB query can run here when the cursor loop calls `"+label+"()`.")
	context.Report(callee.Name(), serviceLoopsRuleID, "`"+label+"()` can run a MongoDB query while processing each cursor row (`"+receiver+".findOne`). Consider fetching matching rows together if the application can preserve error handling and ordering.", "", rule.NewObject().Set("related", []*rule.Object{related}))
	return true
}

func checkSourceRead(node *ast.Node, context *model.PerformanceRuleContext) {
	access := tsx.Unreparse(node.Expression())
	typeChecker := context.Checker
	if !ast.IsPropertyAccessExpression(access) {
		return
	}
	if access.Name().Text() == "findOne" {
		if owner := servicecallsservice.BookshelfReadLoop(context.FS(), node, typeChecker); owner != nil && !shouldSkipLoop(node, owner, typeChecker) {
			context.Report(access.Name(), serviceLoopsRuleID, "`"+ormormloop.CalleeLabel(node)+"()` can query a Bookshelf model for each row in the collection. Consider fetching the matching rows together while preserving order and handling missing records.", "", nil)
		}
		return
	}
	if access.Name().Text() != "list" || !queryloopsquery.ConsumesLazyQuery(node, typeChecker) {
		return
	}
	owner := collections.FindRepeatOwner(node, typeChecker)
	if owner == nil || ormormloop.IteratedCollection(owner) == nil || !servicecallsservice.HasMedusaListAnnotation(access, typeChecker) {
		return
	}
	var predicate *ast.Node
	if arguments := tsx.Arguments(node); len(arguments) > 0 {
		predicate = tsx.Unreparse(arguments[0])
	}
	family := "Medusa"
	if shouldSkipLoop(node, owner, typeChecker) || queryloopsquery.BatchPredicate(predicate, owner, typeChecker, &family, 0) {
		return
	}
	reason := ""
	if !servicecallsservice.TransactionalMedusaList(access, typeChecker) {
		reason = "An imported Medusa internal service annotation identifies the interface. Check which implementation is registered at runtime."
	}
	context.Report(access.Name(), serviceLoopsRuleID, "`"+ormormloop.CalleeLabel(node)+"()` can query the database separately for each item. If the service reads from the database, fetch matching rows together where the selectors can be batched and preserve matching, order and transaction scope.", reason, nil)
}

// ServiceLoopsCheck is check.
func ServiceLoopsCheck(node *ast.Node, context *model.PerformanceRuleContext) {
	typeChecker := context.Checker
	callee := tsx.Unreparse(node.Expression())
	call := loopCallOf(node, typeChecker)
	if call == nil {
		if !reportLegacyMongoLoop(node, context) {
			checkSourceRead(node, context)
		}
		return
	}
	reached := reachedOperations(node, call.declaration, context)
	operations := reached.operations
	count := len(operations)
	if count == 0 {
		reportLegacyMongoLoop(node, context)
		return
	}
	if isReportedElsewhere(node, call, reached.primaryOperations, context) {
		return
	}
	label := ormormloop.CalleeLabel(node)
	families := jskit.NewSet[string]()
	for _, item := range operations {
		families.Add(item.family)
	}
	reachedVia := ""
	if reached.deep {
		if path := operationPath(operations); path != "" {
			reachedVia = ", reached through " + path
		}
	}
	kind := operationNoun(families, count)
	if count == 1 {
		kind = "a " + kind
	}
	cost := perItemCost(call.owner, typeChecker)
	reason, payloadAdvice := reviewServiceOperationPath(context.FS(), serviceOperationPath{node: node, declaration: call.declaration, deep: reached.deep, count: count}, typeChecker)
	coverage := ""
	if !reached.complete {
		coverage = " The listed operations may be incomplete."
	}
	if ast.IsPropertyAccessExpression(callee) {
		callee = callee.Name()
	} else if ast.IsElementAccessExpression(callee) {
		callee = sharedmisc.UnwrapExpression(callee.AsElementAccessExpression().ArgumentExpression)
	}
	message := "`" + label + "()` can run " + kind + " while processing an item (" + describe(operations) + reachedVia + ")." + coverage + payloadAdvice + " " + cost + " Consider a batch variant (" + batchAdvice(operations) + ") and call it once outside the loop only if it preserves branch conditions, per-item validation, input order, failure handling and transaction scope. Batch only the ids that would take each operation's branch. Check whether later items must remain unattempted after a failure."
	if transactionReason := perItemTransactionReason(node, call.owner, reached.primaryOperations, typeChecker); transactionReason != "" {
		reason = transactionReason
	}
	var related []*rule.Object
	for _, item := range operations[:min(count, maxListedOperations)] {
		related = append(related, rule.NewObject().Set("file", context.Scan.RelativeToWorkingDirectory(item.File)).Set("line", item.Line).Set("column", item.Column).Set("message", "`"+item.label+"` can run here when the loop calls `"+label+"()`."))
	}
	context.Report(callee, serviceLoopsRuleID, message, reason, rule.NewObject().Set("related", related))
}
