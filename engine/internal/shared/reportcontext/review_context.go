package reportcontext

import (
	"regexp"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/astnav"
	"github.com/microsoft/typescript-go/internal/scanner"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// This file is lib/performance/analysis/review-context.ts.

const reviewMarker = "loadwise-reviewed"

// directive is `directive` of review-context.ts with JavaScript's `\S` spelled out.
var directive = regexp.MustCompile(`^[\t ]*//[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+([^` + javaScriptSpace + `][^\r\n]*)$`)

var protectedRules = setOf(
	"pg-transaction-on-pool",
	"prisma-scope-unverified",
	"drizzle-scope-unverified",
	"prisma-transaction-client-escape",
	"typeorm-transaction-client-escape",
	"orm-transaction-client-escape",
	"prisma-read-modify-write",
)

var lookupRules = setOf("array-repeated-membership", "array-repeated-find")

var blockingRules = setOf(
	"node-sync-fs-in-async",
	"node-sync-crypto-in-async",
	"node-sync-compression-in-async",
	"node-sync-process-in-async",
	"password-hash-sync-in-async",
)

var perItemQueryRules = setOf(
	"prisma-query-in-loop",
	"drizzle-query-in-loop",
	"pg-query-in-loop",
	"redis-command-in-loop",
	"pg-dynamic-query-text",
	"orm-query-in-loop",
	"service-query-in-loop",
)

// setupContextRules are the rules whose findings only matter on a request path, so tests, seeds and operator tooling
// are contextual.
var setupContextRules = setOf(
	"serial-awaits-in-literal",
	"redis-keys-command",
	"index-missing-order",
	"index-missing-filter",
	"password-hash-pure-js",
	"queue-add-in-loop",
	"typeorm-transaction-in-loop",
	"orm-transaction-in-loop",
	"typeorm-unused-count",
	"orm-unused-count",
	"repeated-workbook-decode",
	"prisma-count-for-existence",
	"orm-count-for-existence",
	"external-call-in-transaction",
	"http-call-without-timeout",
	"await-before-early-exit",
	"find-then-create-race",
	"unbounded-list-query",
	"list-query-overfetch",
	"orm-deep-offset",
	"list-count-per-request",
	"stream-pipe-unhandled-error",
	"orm-count-materialization",
	"session-memory-store",
	"whole-payload-in-memory",
)

// loopRules are the per-item loop rules whose loops can be one-at-a-time on purpose; see loopReviewReason.
var loopRules = setOf(
	"orm-query-in-loop",
	"service-query-in-loop",
	"typeorm-transaction-in-loop",
	"orm-transaction-in-loop",
	"queue-add-in-loop",
)

func setOf(values ...string) map[string]bool {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		set[value] = true
	}
	return set
}

// The path patterns of review-context.ts. Only unambiguous demo-data names count as seeds: a bare "data" directory
// often holds production code.
var (
	clientSourcePattern = regexp.MustCompile(`(?i)\.[jt]sx$`)
	seedSourcePattern   = regexp.MustCompile(`(?i)(?:^|[/\\])(?:seeds?|seeders?|rich-data|demo-data|sample-data)[/\\]|[.-]seed\.[cm]?[jt]sx?$|(?:^|[/\\])seed\.[cm]?[jt]sx?$`)
	// Matched from the repository root, so a checkout below a folder named bench is not a benchmark.
	benchmarkSourcePattern  = regexp.MustCompile(`(?i)(?:^|[/\\.-])bench(?:mark)?[.-][^/\\]*$|(?:^|[/\\])(?:bench|benchmarks)[/\\]`)
	toolingDirectoryPattern = regexp.MustCompile(`(?i)(?:^|[/\\])(?:scripts?|deploy|migrations?|seeds?|seeders?|database[/\\]commands)[/\\]`)
	predefinedMigration     = regexp.MustCompile(`(?i)(?:^|[/\\])predefined[-_]?migrations[/\\]v\d+-v\d+[/\\]`)
	// A runnable script under a database folder, such as `database/run-backfill.ts` or `database/seed.cli.ts`.
	databaseScriptPattern = regexp.MustCompile(`(?i)(?:^|[/\\])database[/\\](?:[^/\\]+[/\\])*(?:run-[^/\\]+|[^/\\]+\.cli)\.[cm]?[jt]s$`)
	// Blocking calls in these places run at build time, at boot, in container or codemod tooling or in test support,
	// even inside a loop. The path is taken from the repository root, because a tooling folder often has its own
	// package.json.
	blockingToolingDirectoryPattern = regexp.MustCompile(`(?i)(?:^|/)(?:docker|tools?|codemods?|startup|migrations?|tests?-[\w-]+|rsn)/`)
	buildConfigPattern              = regexp.MustCompile(`(?i)[.-]config\.[cm]?[jt]s$`)
	// Folders holding operator or container tooling, matched from the repository root.
	lookupToolingDirectoryPattern = regexp.MustCompile(`(?i)(?:^|/)(?:docker|tools?|scripts?)/`)

	migrationScriptStart  = regexp.MustCompile(`(?i)(?:^|[/\\])migrate[-_]([^/\\]*)$`)
	migrationScriptFile   = regexp.MustCompile(`(?i)^[^/\\]+\.[cm]?[jt]s$`)
	migrationRequestFile  = regexp.MustCompile(`(?i)^[^/\\]*[._-](?:controllers?|routes?|router|services?|handlers?|resolvers?)\.[cm]?[jt]s$`)
	migrationSuffixScript = regexp.MustCompile(`(?i)\.migrations?\.[cm]?[jt]s$`)

	seedModuleFile  = regexp.MustCompile(`(?i)[/\\](?:seeds?|seeders?)[/\\][^/\\]+$`)
	specOrTestFile  = regexp.MustCompile(`(?i)[.-](?:spec|test)\.[cm]?[jt]sx?$`)
	hookNamePattern = regexp.MustCompile(`^use[A-Z]`)
)

var uiFrameworkModules = setOf("react", "preact", "vue", "svelte", "solid-js")

// isMigrationScript is migrationScriptPattern of review-context.ts: a data migration script by name, `migrate-users.ts`
// or `users.migration.ts`. A request entry point such as `migrate-users.controller.ts` is app code. The pattern's
// negative lookahead is spelled out because RE2 has none.
func isMigrationScript(relative string) bool {
	if migrationSuffixScript.MatchString(relative) {
		return true
	}
	match := migrationScriptStart.FindStringSubmatch(relative)
	return match != nil && migrationScriptFile.MatchString(match[1]) && !migrationRequestFile.MatchString(match[1])
}

// HasReviewMarkers is `reviewMarkers.some((marker) => text.includes(marker))` of review-context.ts.
func HasReviewMarkers(text string) bool {
	return strings.Contains(text, reviewMarker)
}

// ReviewedReason is reviewedReason(sourceFile, line, ruleId) of review-context.ts; line is zero-based.
func ReviewedReason(context *rule.Context, line int, ruleID string) string {
	if line == 0 || protectedRules[ruleID] {
		return ""
	}
	starts := context.File.ECMALineMap()
	text := context.Text
	previous := trimEnd(text[starts[line-1]:starts[line]])
	match := directive.FindStringSubmatch(previous)
	if match == nil || match[1] != ruleID {
		return ""
	}
	// Template text, JSX, and a line inside a block comment can look like a directive.
	// Only a standalone line comment in the compiler's leading trivia is authoritative.
	offset := int(starts[line-1]) + strings.Index(previous, "//")
	token := astnav.GetTokenAtPosition(context.File, offset)
	for comment := range scanner.GetLeadingCommentRanges(nil, text, token.Pos()) {
		if comment.Pos() == offset && comment.Kind == ast.KindSingleLineCommentTrivia {
			return "Reviewed in source: " + match[2]
		}
	}
	return ""
}

// RelativeToProject is normalizeSlashes(relativeToProject(fileName)) of review-context.ts.
func RelativeToProject(context *rule.Context) string {
	return projectFilesOf(context).relativeToProject(context.FileName(), false)
}

// IsTestSource is isTestSource of review-context.ts. It reads the disk without recording what it read for the job, so
// prefer IsTestSourceIn when a context is at hand.
func IsTestSource(fileName string) bool {
	known := false
	withFallbackFiles(func(files *projectFiles) { known = files.testPathKindInProject(fileName) != "" })
	return known
}

// IsTestSourceIn is isTestSource of review-context.ts, reading through the context's program.
func IsTestSourceIn(context *rule.Context, fileName string) bool {
	return projectFilesOf(context).testPathKindInProject(fileName) != ""
}

func isBenchmarkSource(context *rule.Context, file string) bool {
	return benchmarkSourcePattern.MatchString(projectFilesOf(context).rootRelativePath(file))
}

func isSeedSource(context *rule.Context, file string) bool {
	return seedSourcePattern.MatchString(projectFilesOf(context).relativeToProject(file, false))
}

// isToolingSource is isToolingSource of review-context.ts: operator tooling is a tooling folder, a database run
// script, or a standalone process entry point (a `require.main === module` guard, or a top-level `main()` that sets
// the exit status).
func isToolingSource(context *rule.Context) bool {
	files := projectFilesOf(context)
	fileName := context.FileName()
	relative := files.relativeToProject(fileName, false)
	return toolingDirectoryPattern.MatchString(relative) ||
		// A tooling package such as packages/scripts has its own package.json, which hides the folder name.
		toolingDirectoryPattern.MatchString(files.rootRelativePath(fileName)) ||
		databaseScriptPattern.MatchString(relative) ||
		isMigrationScript(relative) ||
		(len(privateProcessEntries(context)) > 0 && !exportsFromModule(context))
}

var (
	moduleExportsKey = rule.NewKey[*bool]("reportcontext.exports-from-module")
	hookExportsKey   = rule.NewKey[*bool]("reportcontext.exports-hook")
	uiFrameworkKey   = rule.NewKey[*bool]("reportcontext.imports-ui-framework")
)

// cachedFlag computes a per-file boolean once, as the WeakMap caches of review-context.ts do.
func cachedFlag(context *rule.Context, key *rule.Key[*bool], compute func() bool) bool {
	flag := key.InFile(context, func() *bool {
		computed := compute()
		return &computed
	})
	return *flag
}

// isCommonJsExportTarget is isCommonJsExportTarget of review-context.ts.
func isCommonJsExportTarget(node *ast.Node) bool {
	for current := node; current.Kind == ast.KindPropertyAccessExpression; current = current.Expression() {
		parent := current.Expression()
		if parent.Kind == ast.KindIdentifier {
			return parent.Text() == "exports" || (parent.Text() == "module" && current.Name().Text() == "exports")
		}
	}
	return false
}

// isCommonJsExport is `module.exports = …`, `module.exports.name = …` or `exports.name = …`.
func isCommonJsExport(statement *ast.Node) bool {
	if statement.Kind != ast.KindExpressionStatement || statement.Expression().Kind != ast.KindBinaryExpression {
		return false
	}
	assignment := statement.Expression().AsBinaryExpression()
	return assignment.OperatorToken.Kind == ast.KindEqualsToken && isCommonJsExportTarget(assignment.Left)
}

// exportsFromModule is exportsFromModule of review-context.ts: a module that exports code is also imported by other
// code, so its entry point does not make it standalone tooling.
func exportsFromModule(context *rule.Context) bool {
	return cachedFlag(context, moduleExportsKey, func() bool {
		for _, statement := range context.File.Statements.Nodes {
			if statement.Kind == ast.KindExportDeclaration || statement.Kind == ast.KindExportAssignment ||
				isCommonJsExport(statement) || hasExportModifier(statement) {
				return true
			}
		}
		return false
	})
}

// importsUIFramework is importsUiFramework of review-context.ts.
func importsUIFramework(context *rule.Context) bool {
	return cachedFlag(context, uiFrameworkKey, func() bool {
		for _, statement := range context.File.Statements.Nodes {
			if statement.Kind != ast.KindImportDeclaration {
				continue
			}
			specifier := statement.AsImportDeclaration().ModuleSpecifier
			if specifier.Kind == ast.KindStringLiteral && uiFrameworkModules[specifier.Text()] {
				return true
			}
		}
		return false
	})
}

// hookDeclarationName is hookDeclarationName of review-context.ts; "" is undefined.
func hookDeclarationName(statement *ast.Node) string {
	if statement.Kind == ast.KindFunctionDeclaration {
		return functionName(statement)
	}
	if statement.Kind != ast.KindVariableStatement {
		return ""
	}
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) == 0 {
		return ""
	}
	declaration := declarations[0].AsVariableDeclaration()
	if declaration.Initializer == nil {
		return ""
	}
	value := skipOuterExpressions(declaration.Initializer)
	if ast.IsFunctionLike(value) && declaration.Name().Kind == ast.KindIdentifier {
		return declaration.Name().Text()
	}
	return ""
}

// exportsHook is exportsHook of review-context.ts.
func exportsHook(context *rule.Context) bool {
	return cachedFlag(context, hookExportsKey, func() bool {
		for _, statement := range context.File.Statements.Nodes {
			if hasExportModifier(statement) && hookNamePattern.MatchString(hookDeclarationName(statement)) {
				return true
			}
		}
		return false
	})
}

// runsInsideHook is runsInsideHook of review-context.ts.
func runsInsideHook(node *ast.Node) bool {
	return tsx.FindAncestor(node, func(ancestor *ast.Node) bool {
		if !ast.IsFunctionLike(ancestor) {
			return false
		}
		holder := ancestor.Parent
		name := ""
		if ancestor.Kind == ast.KindFunctionDeclaration {
			name = functionName(ancestor)
		} else if holder.Kind == ast.KindVariableDeclaration && holder.Name().Kind == ast.KindIdentifier {
			name = holder.Name().Text()
		}
		if name != "" && hookNamePattern.MatchString(name) {
			return true
		}
		if holder.Kind != ast.KindCallExpression || holder.Expression().Kind != ast.KindIdentifier ||
			!hookNamePattern.MatchString(holder.Expression().Text()) {
			return false
		}
		for _, argument := range callArguments(holder) {
			if argument == ancestor {
				return true
			}
		}
		return false
	}) != nil
}

// clientHookContext is clientHookContext of review-context.ts.
func clientHookContext(context *rule.Context, node *ast.Node) string {
	if !importsUIFramework(context) || !(exportsHook(context) || runsInsideHook(node)) {
		return ""
	}
	return "Runs in a browser UI hook or composable module over UI state rather than on a server request path. Review in a front-end context if the list can grow large."
}

const seedReason = "Runs in seed or demo-data setup rather than a request path."

// setupSourceContext is setupSourceContext of review-context.ts.
func setupSourceContext(context *rule.Context, ruleID string) string {
	file := context.FileName()
	runtime := executionRuntime(context)
	if IsTestSourceIn(context, file) || runtime == runtimeTestFixture {
		return "Runs in a test source rather than a request path."
	}
	if runtime == runtimeCLITooling && ruleID != "http-call-without-timeout" {
		return "Runs in CLI or developer tooling rather than a request path."
	}
	if ruleID == "await-before-early-exit" && runtime == runtimeBrowser {
		return "Runs in a browser UI hook rather than a server request path."
	}
	if isSeedSource(context, file) {
		return seedReason
	}
	if buildConfigPattern.MatchString(file) {
		return "Runs in a build or tool configuration file rather than a request path."
	}
	if isToolingSource(context) {
		return "Runs in operator tooling (scripts, standalone entry points, deployment, migrations or commands) rather than a request path."
	}
	return ""
}

// isPredefinedMigrationSource is isPredefinedMigrationSource of review-context.ts.
func isPredefinedMigrationSource(context *rule.Context, file string) bool {
	return predefinedMigration.MatchString(projectFilesOf(context).relativeToProject(file, true))
}

// perItemQueryContext is perItemQueryContext of review-context.ts.
func perItemQueryContext(context *rule.Context, ruleID string) string {
	file := context.FileName()
	dynamicText := ruleID == "pg-dynamic-query-text"
	subject, advice := "A per-item query", "Review only if the data set can grow large or setup time matters."
	if dynamicText {
		subject, advice = "Dynamic SQL text", "Review only if any part of the text can come from user input."
	}
	switch {
	case IsTestSourceIn(context, file):
		return subject + " in a test source rather than a request path. " + advice
	case isSeedSource(context, file):
		return subject + " in seed or demo-data setup rather than a request path. " + advice
	case isBenchmarkSource(context, file):
		return subject + " in a benchmark rather than a request path. " + advice
	case isToolingSource(context) || (!dynamicText && isPredefinedMigrationSource(context, file)):
		return subject + " in operator tooling (scripts, standalone entry points, deployment, migrations or commands) rather than a request path. " + advice
	}
	return ""
}

// lookupSourceContext is lookupSourceContext of review-context.ts.
func lookupSourceContext(context *rule.Context, node *ast.Node) string {
	file := context.FileName()
	runtime := executionRuntime(context)
	if IsTestSourceIn(context, file) || runtime == runtimeTestFixture {
		return "Lookup in a test source. Review only if the fixture can grow large."
	}
	if clientSourcePattern.MatchString(file) {
		return "Client UI render code rather than a server request path. Review in a front-end context."
	}
	if reason := clientHookContext(context, node); reason != "" {
		return reason
	}
	if isSeedSource(context, file) {
		return "Seed or demo-data setup runs outside request paths. Review if the data set can grow large."
	}
	if isToolingSource(context) || runtime == runtimeCLITooling ||
		lookupToolingDirectoryPattern.MatchString(projectFilesOf(context).rootRelativePath(file)) {
		return "Lookup in operator or container tooling that runs once rather than on a request path. Review if the data set can grow large."
	}
	return ""
}

// blockingSourceContext is blockingSourceContext of review-context.ts.
func blockingSourceContext(context *rule.Context, node *ast.Node) string {
	file := context.FileName()
	runtime := executionRuntime(context)
	switch {
	case IsTestSourceIn(context, file) || runtime == runtimeTestFixture:
		return "Synchronous call in a test source rather than a request path."
	case isSeedSource(context, file):
		return "Synchronous call in seed or demo-data setup rather than a request path."
	case buildConfigPattern.MatchString(file):
		return "Synchronous call in a build or tool configuration file, which runs when the tool starts rather than on a request path."
	case blockingToolingDirectoryPattern.MatchString(projectFilesOf(context).rootRelativePath(file)):
		return "Synchronous call in container, boot, codemod, tooling or test-support code rather than a request path."
	case (runtime == runtimeCLITooling || isToolingSource(context)) && findRepeatOwner(context, node) == nil:
		return "Synchronous call in operator or CLI tooling (scripts, deployment, migrations or commands). Prioritize if the server also imports this module."
	}
	return ""
}

// sourceKindContext is sourceKindContext of review-context.ts.
func sourceKindContext(context *rule.Context, node *ast.Node, ruleID string) string {
	switch {
	case perItemQueryRules[ruleID]:
		return perItemQueryContext(context, ruleID)
	case setupContextRules[ruleID]:
		return setupSourceContext(context, ruleID)
	case lookupRules[ruleID]:
		return lookupSourceContext(context, node)
	case blockingRules[ruleID]:
		return blockingSourceContext(context, node)
	}
	return ""
}

// RepeatedReviewContext is repeatedReviewContext(node, ruleId, checker, sourceFile) of review-context.ts.
func RepeatedReviewContext(context *rule.Context, node *ast.Node, ruleID string) string {
	if reason := specificReviewContext(context, node, ruleID); reason != "" {
		return reason
	}
	if reason := sourceKindContext(context, node, ruleID); reason != "" {
		return reason
	}
	return loopShapeContext(context, node, ruleID)
}

// loopShapeContext is loopShapeContext of review-context.ts.
// TODO(port): lib/performance/query-loops/sequential-loops.ts#loopReviewReason — the one-at-a-time loop shapes (about
// 680 lines) are not ported, so the per-item loop rules get no loop-shape reason. No rule that reaches it is ported yet.
func loopShapeContext(context *rule.Context, node *ast.Node, ruleID string) string {
	return ""
}

// smallCatalogue is smallCatalogue of review-context.ts: a for-of over a literal list of at most eight objects.
func smallCatalogue(context *rule.Context, loop *ast.Node) bool {
	values := skipOuterExpressions(loop.Expression())
	if values.Kind == ast.KindIdentifier {
		symbol := context.Checker.GetSymbolAtLocation(values)
		if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
			symbol = context.Checker.GetAliasedSymbol(symbol)
		}
		if symbol == nil || symbol.ValueDeclaration == nil {
			return false
		}
		binding := symbol.ValueDeclaration
		if binding.Kind != ast.KindVariableDeclaration || binding.Initializer() == nil ||
			binding.Parent.Flags&ast.NodeFlagsConst == 0 {
			return false
		}
		values = skipOuterExpressions(binding.Initializer())
	}
	if values.Kind != ast.KindArrayLiteralExpression {
		return false
	}
	elements := values.AsArrayLiteralExpression().Elements.Nodes
	if len(elements) > 8 {
		return false
	}
	for _, element := range elements {
		if element.Kind != ast.KindObjectLiteralExpression {
			return false
		}
	}
	return true
}

// waitsBetweenPolls is waitsBetweenPolls of review-context.ts: a counted loop that awaits a timer between attempts.
func waitsBetweenPolls(loop *ast.Node) bool {
	statement := loop.AsForStatement()
	if statement.Statement.Kind != ast.KindBlock || statement.Condition == nil ||
		statement.Condition.Kind != ast.KindBinaryExpression {
		return false
	}
	condition := statement.Condition.AsBinaryExpression()
	if condition.OperatorToken.Kind != ast.KindLessThanToken || condition.Right.Kind != ast.KindNumericLiteral {
		return false
	}
	for _, inner := range statement.Statement.Statements() {
		if inner.Kind == ast.KindExpressionStatement && inner.Expression().Kind == ast.KindAwaitExpression &&
			isTimerPromise(inner.Expression().Expression()) {
			return true
		}
	}
	return false
}

// isTimerPromise is `new Promise((resolve) => setTimeout(resolve, …))`.
func isTimerPromise(promise *ast.Node) bool {
	if promise.Kind != ast.KindNewExpression || !isIdentifierNamed(promise.Expression(), "Promise") {
		return false
	}
	arguments := callArguments(promise)
	if len(arguments) == 0 || arguments[0].Kind != ast.KindArrowFunction {
		return false
	}
	callback := arguments[0]
	body := callback.Body()
	if body == nil || body.Kind != ast.KindCallExpression || !isIdentifierNamed(body.Expression(), "setTimeout") {
		return false
	}
	timerArguments := callArguments(body)
	parameters := callback.Parameters()
	return len(timerArguments) >= 2 && timerArguments[0].Kind == ast.KindIdentifier && len(parameters) > 0 &&
		parameters[0].Name().Kind == ast.KindIdentifier && timerArguments[0].Text() == parameters[0].Name().Text()
}

// specificReviewContext is specificReviewContext of review-context.ts.
func specificReviewContext(context *rule.Context, node *ast.Node, ruleID string) string {
	file := context.FileName()
	if ruleID == "typeorm-existence-materialization" && seedModuleFile.MatchString(file) &&
		len(privateProcessEntries(context)) > 0 && findRepeatOwner(context, node) == nil {
		return "One existence check in a seed module with a standalone process entry. Prioritize if this path also runs during requests."
	}
	if ruleID != "array-repeated-membership" && ruleID != "orm-query-in-loop" {
		return ""
	}
	fixture := specOrTestFile.MatchString(file)
	if ruleID == "orm-query-in-loop" && (fixture || seedModuleFile.MatchString(file)) {
		owner := findRepeatOwner(context, node)
		if owner != nil && owner.Kind == ast.KindForOfStatement && findRepeatOwner(context, owner) == nil &&
			smallCatalogue(context, owner) {
			return "The seed or test iterates a small literal catalogue. Review round trips if it grows or setup time matters."
		}
	}
	if ruleID == "array-repeated-membership" && fixture {
		owner := findRepeatOwner(context, node)
		if owner != nil && owner.Kind == ast.KindForStatement && owner.AsForStatement().Condition != nil && waitsBetweenPolls(owner) {
			return "This test polls with a timer between attempts. Compare lookup cost with the wait before allocating a Set."
		}
	}
	if isBenchmarkSource(context, file) {
		return benchmarkContext(context, node)
	}
	return ""
}

// benchmarkContext is the benchmark branch of specificReviewContext: work in a private benchmark entry point, reached
// only through standard array callbacks.
func benchmarkContext(context *rule.Context, node *ast.Node) string {
	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if !ast.IsFunctionLike(parent) {
			continue
		}
		if parent.Kind == ast.KindFunctionDeclaration && parent.Parent == context.File.AsNode() && parent.Name() != nil &&
			!hasModifierKind(parent, ast.KindExportKeyword) {
			if _, isEntry := privateProcessEntries(context)[parent.Name().Text()]; isEntry {
				return "This work runs in a standalone benchmark. Check measurement isolation and per-run dependencies before changing it."
			}
		}
		call := parent.Parent
		if call.Kind != ast.KindCallExpression || len(callArguments(call)) == 0 || callArguments(call)[0] != parent ||
			!isStandardArrayCall(context, call) {
			return ""
		}
	}
	return ""
}
