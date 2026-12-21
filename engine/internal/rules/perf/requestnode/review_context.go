// Port of lib/performance/analysis/review-context.ts.
package requestnode

import (
	"reflect"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormorm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	requesthelpers "github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/astnav"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const unitID = "R-perf-request-node"

var ReviewMarkers = []string{"loadwise-reviewed"}
var directive = jsre.MustCompile(`^[\t ]*\/\/[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+(\S[^\r\n]*)$`, "")

var protectedRules = setOf(
	"pg-transaction-on-pool",
	"prisma-scope-unverified",
	"drizzle-scope-unverified",
	"prisma-transaction-client-escape",
	"typeorm-transaction-client-escape",
	"orm-transaction-client-escape",
	"prisma-read-modify-write",
)

var testWriteRules = setOf("prisma-dependent-writes", "drizzle-unfiltered-write", "orm-unfiltered-write")

func ReviewedReason(source *ast.SourceFile, line int, ruleID string) string {
	if line == 0 || protectedRules[ruleID] {
		return ""
	}
	starts := source.ECMALineMap()
	text := source.Text()
	if line < 0 || line > len(starts) {
		return ""
	}
	end := len(text)
	if line < len(starts) {
		end = int(starts[line])
	}
	previous := jskit.TrimEnd(text[starts[line-1]:end])
	match := directive.Exec(previous)
	if match == nil {
		return ""
	}
	matchedID, _ := match.Group(1)
	if matchedID != ruleID {
		return ""
	}
	// Template text, JSX, and a line inside a block comment can look like a directive.
	// Only a standalone line comment in the compiler's leading trivia is authoritative.
	offset := int(starts[line-1]) + strings.Index(previous, "//")
	token := astnav.GetTokenAtPosition(source, offset)
	for comment := range scanner.GetLeadingCommentRanges(nil, text, token.Pos()) {
		if comment.Pos() == offset && comment.Kind == ast.KindSingleLineCommentTrivia {
			reason, _ := match.Group(2)
			return "Reviewed in source: " + reason
		}
	}
	return ""
}

func testWriteContext(fileSystem vfs.FS, file, ruleID string) string {
	if !testWriteRules[ruleID] {
		return ""
	}
	if sharedmisc.TestPathKindInProject(fileSystem, file, func(name string) string { return requesthelpers.RootRelativePath(fileSystem, name) }) != sharedmisc.TestPathNone {
		return "Write in a test source. Verify fixture setup or cleanup semantics."
	}
	return ""
}

// smallCatalogue is smallCatalogue of review-context.ts: a for-of over a literal list of at most eight objects.
func smallCatalogue(context *rule.Context, loop *ast.Node) bool {
	values := ast.SkipOuterExpressions(tsx.Unreparse(loop.Expression()), ast.OEKAll)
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
			tsx.Parent(binding).Flags&ast.NodeFlagsConst == 0 {
			return false
		}
		values = ast.SkipOuterExpressions(tsx.Unreparse(binding.Initializer()), ast.OEKAll)
	}
	if values.Kind != ast.KindArrayLiteralExpression {
		return false
	}
	elements := values.AsArrayLiteralExpression().Elements.Nodes
	if len(elements) > 8 {
		return false
	}
	for _, element := range elements {
		if tsx.Unreparse(element).Kind != ast.KindObjectLiteralExpression {
			return false
		}
	}
	return true
}

// waitsBetweenPolls is waitsBetweenPolls of review-context.ts: a counted loop that awaits a timer between attempts.
func waitsBetweenPolls(loop *ast.Node) bool {
	statement := loop.AsForStatement()
	if statement.Statement.Kind != ast.KindBlock || statement.Condition == nil ||
		tsx.Unreparse(statement.Condition).Kind != ast.KindBinaryExpression {
		return false
	}
	condition := tsx.Unreparse(statement.Condition).AsBinaryExpression()
	if condition.OperatorToken.Kind != ast.KindLessThanToken || tsx.Unreparse(condition.Right).Kind != ast.KindNumericLiteral {
		return false
	}
	for _, inner := range tsx.Statements(statement.Statement) {
		if inner.Kind == ast.KindExpressionStatement && tsx.Unreparse(inner.Expression()).Kind == ast.KindAwaitExpression &&
			isTimerPromise(tsx.Unreparse(tsx.Unreparse(inner.Expression()).Expression())) {
			return true
		}
	}
	return false
}

// isTimerPromise is `new Promise((resolve) => setTimeout(resolve, …))`.
func isTimerPromise(promise *ast.Node) bool {
	if promise.Kind != ast.KindNewExpression || !ast.IsIdentifier(tsx.Unreparse(promise.Expression())) || tsx.Unreparse(promise.Expression()).Text() != "Promise" {
		return false
	}
	arguments := tsx.Arguments(promise)
	if len(arguments) == 0 || tsx.Unreparse(arguments[0]).Kind != ast.KindArrowFunction {
		return false
	}
	callback := tsx.Unreparse(arguments[0])
	body := tsx.Unreparse(callback.Body())
	if body == nil || body.Kind != ast.KindCallExpression || !ast.IsIdentifier(tsx.Unreparse(body.Expression())) || tsx.Unreparse(body.Expression()).Text() != "setTimeout" {
		return false
	}
	timerArguments := tsx.Arguments(body)
	parameters := tsx.Parameters(callback)
	return len(timerArguments) >= 2 && tsx.Unreparse(timerArguments[0]).Kind == ast.KindIdentifier && len(parameters) > 0 &&
		parameters[0].Name().Kind == ast.KindIdentifier && tsx.Unreparse(timerArguments[0]).Text() == parameters[0].Name().Text()
}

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

var ClientSourcePattern = jsre.MustCompile(`\.[jt]sx$`, "i")

// Only unambiguous demo-data names: a bare "data" directory often holds production code.
var seedSourcePattern = jsre.MustCompile(`(?:^|[/\\])(?:seeds?|seeders?|rich-data|demo-data|sample-data)[/\\]|[.-]seed\.[cm]?[jt]sx?$|(?:^|[/\\])seed\.[cm]?[jt]sx?$`, "i")

// Matched from the repository root, so a checkout below a folder named bench is not a benchmark.
var benchmarkSourcePattern = jsre.MustCompile(`(?:^|[/\\.-])bench(?:mark)?[.-][^/\\]*$|(?:^|[/\\])(?:bench|benchmarks)[/\\]`, "i")
var toolingDirectoryPattern = jsre.MustCompile(`(?:^|[/\\])(?:scripts?|deploy|migrations?|seeds?|seeders?|database[/\\]commands)[/\\]`, "i")
var predefinedMigrationPattern = jsre.MustCompile(`(?:^|[/\\])predefined[-_]?migrations[/\\]v\d+-v\d+[/\\]`, "i")

// A data migration script by name: `migrate-users.ts` or `users.migration.ts`. Files under a migrations folder
// are tooling by toolingDirectoryPattern; `migration.service.ts` or `migration-worker.ts` can be app code,
// and so can a request entry point such as `migrate-users.controller.ts` or `migrate-routes.ts`.
var migrationScriptPattern = jsre.MustCompile(`(?:^|[/\\])migrate[-_](?![^/\\]*[._-](?:controllers?|routes?|router|services?|handlers?|resolvers?)\.[cm]?[jt]s$)[^/\\]+\.[cm]?[jt]s$|\.migrations?\.[cm]?[jt]s$`, "i")

// A runnable script under a database folder, such as `database/run-backfill.ts` or
// `database/seed.cli.ts`.
var databaseScriptPattern = jsre.MustCompile(`(?:^|[/\\])database[/\\](?:[^/\\]+[/\\])*(?:run-[^/\\]+|[^/\\]+\.cli)\.[cm]?[jt]s$`, "i")

// Blocking calls in these places run at build time, at boot, in container or codemod tooling or in
// test support, even inside a loop. The path is taken from the repository root, because a tooling
// folder often has its own package.json.
var blockingToolingDirectoryPattern = jsre.MustCompile(`(?:^|\/)(?:docker|tools?|codemods?|startup|migrations?|tests?-[\w-]+|rsn)\/`, "i")
var buildConfigPattern = jsre.MustCompile(`[.-]config\.[cm]?[jt]s$`, "i")

// Folders holding operator or container tooling, matched from the repository root.
var lookupToolingDirectoryPattern = jsre.MustCompile(`(?:^|\/)(?:docker|tools?|scripts?)\/`, "i")
var seedModuleFile = jsre.MustCompile(`[/\\](?:seeds?|seeders?)[/\\][^/\\]+$`, "i")
var specOrTestFile = jsre.MustCompile(`[.-](?:spec|test)\.[cm]?[jt]sx?$`, "i")
var hookNamePattern = jsre.MustCompile(`^use[A-Z]`, "")

var projectRootMarkers = [...]string{"package.json", "tsconfig.json", "jsconfig.json", ".git"}

type projectRelativizer func(file string, fromWorkingDirectoryWhenMarkerless bool) string

func createProjectRelativizer(fileSystem vfs.FS, workingDirectory string) projectRelativizer {
	roots := map[string]string{}
	relatives := map[string]string{}
	var projectRoot func(string) string
	projectRoot = func(directory string) string {
		if root, known := roots[directory]; known {
			return root
		}
		parent := tspath.GetDirectoryPath(directory)
		root := ""
		for _, marker := range projectRootMarkers {
			if sharedcore.SafeExists(fileSystem, tspath.CombinePaths(directory, marker)) {
				root = directory
				break
			}
		}
		if root == "" && parent != directory && !sharedcore.IsTempRoot(fileSystem, directory) {
			root = projectRoot(parent)
		}
		roots[directory] = root
		return root
	}
	return func(file string, fromWorkingDirectoryWhenMarkerless bool) string {
		cached, known := relatives[file]
		if !fromWorkingDirectoryWhenMarkerless && known {
			return cached
		}
		if workingDirectory == "" && !tspath.IsRootedDiskPath(file) {
			workingDirectory = system.NormalizeSlashes(system.FileKey("."))
		}
		absolute := tspath.GetNormalizedAbsolutePath(file, workingDirectory)
		root := projectRoot(tspath.GetDirectoryPath(absolute))
		if root != "" || !fromWorkingDirectoryWhenMarkerless {
			if !known {
				cached = tspath.GetBaseFileName(absolute)
				if root != "" {
					cached = rule.RelativePosix(root, absolute)
				}
				relatives[file] = cached
			}
			return cached
		}
		if workingDirectory == "" {
			workingDirectory = system.NormalizeSlashes(system.FileKey("."))
		}
		relative := rule.RelativePosix(workingDirectory, absolute)
		if tspath.IsRootedDiskPath(relative) || relative == ".." || strings.HasPrefix(relative, "../") {
			return tspath.GetBaseFileName(absolute)
		}
		return relative
	}
}

// Cache probes per program so each job records its own file dependencies.
var reviewPathsKey = rule.NewKey[projectRelativizer]("R-perf-request-node.reviewPaths")

func reviewPaths(context *rule.Context) projectRelativizer {
	create := func() projectRelativizer {
		return createProjectRelativizer(context.FS(), context.Scan.CurrentDirectory)
	}
	if context.Program != nil {
		return reviewPathsKey.InProgram(context.Program, create)
	}
	return reviewPathsKey.InFile(context, create)
}

// Program state scopes path caching, including nested scans.
func WithReviewPaths[Result any](scan func() Result) Result { return scan() }

// reviewWorkingDirectory is process.cwd(); "" for a file system the engine did not hand out.
func reviewWorkingDirectory(fileSystem vfs.FS) (directory string) {
	defer func() {
		if recover() != nil {
			directory = ""
		}
	}()
	return rule.ScanOf(fileSystem).CurrentDirectory
}

func RelativeToProject(fileSystem vfs.FS, file string, fromWorkingDirectoryWhenMarkerless bool) string {
	workingDirectory := reviewWorkingDirectory(fileSystem)
	// Only the job's own filesystem can share its probe cache. Wrappers may expose a different project tree
	// or use a non-comparable value type.
	if program := rule.ProgramOfFS(fileSystem); program != nil && program.Scan != nil &&
		reflect.TypeOf(fileSystem).Kind() == reflect.Pointer && program.FS == fileSystem &&
		program.Scan.CurrentDirectory == workingDirectory {
		paths := reviewPathsKey.InProgram(program, func() projectRelativizer {
			return createProjectRelativizer(fileSystem, workingDirectory)
		})
		return paths(file, fromWorkingDirectoryWhenMarkerless)
	}
	return createProjectRelativizer(fileSystem, workingDirectory)(file, fromWorkingDirectoryWhenMarkerless)
}

var isTestSourceKey = rule.NewKey[*rule.Memo[string, bool]]("requestnode.isTestSource")

func IsTestSource(fileSystem vfs.FS, file string) bool {
	if provider, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan }); ok {
		if scan := provider.LoadwiseScan(); scan != nil {
			memo := isTestSourceKey.InScan(scan, func() *rule.Memo[string, bool] {
				return &rule.Memo[string, bool]{}
			})
			return memo.Get(file, func() bool {
				return sharedmisc.TestPathKindInProject(fileSystem, file, nil) != sharedmisc.TestPathNone
			})
		}
	}
	return sharedmisc.TestPathKindInProject(fileSystem, file, nil) != sharedmisc.TestPathNone
}

func isBenchmarkSource(context *rule.Context, file string) bool {
	return benchmarkSourcePattern.Test(requesthelpers.RootRelativePath(context.FS(), file))
}

func IsSeedSource(fileSystem vfs.FS, file string) bool {
	return seedSourcePattern.Test(RelativeToProject(fileSystem, file, false))
}

// Operator tooling is a tooling folder, a database run script, or a standalone process entry point
// (a require.main === module guard, or a top-level main() that sets the exit status).
func IsToolingSource(context *rule.Context, source *ast.SourceFile) bool {
	relative := reviewPaths(context)(source.FileName(), false)
	return toolingDirectoryPattern.Test(relative) ||
		// A tooling package such as packages/scripts has its own package.json, which hides the folder name.
		toolingDirectoryPattern.Test(requesthelpers.RootRelativePath(context.FS(), source.FileName())) ||
		databaseScriptPattern.Test(relative) ||
		migrationScriptPattern.Test(relative) ||
		(requesthelpers.PrivateProcessEntries(source).Len() > 0 && !exportsFromModule(context, source))
}

var (
	moduleExportsKey = rule.NewKey[bool]("R-perf-request-node.exports-from-module")
	hookExportsKey   = rule.NewKey[bool]("R-perf-request-node.exports-hook")
	uiFrameworkKey   = rule.NewKey[bool]("R-perf-request-node.imports-ui-framework")
)

func cachedFlag(context *rule.Context, source *ast.SourceFile, key *rule.Key[bool], compute func() bool) bool {
	if context.File != source {
		return compute()
	}
	return key.InFile(context, compute)
}

func isCommonJsExportTarget(node *ast.Node) bool {
	for current := node; ast.IsPropertyAccessExpression(current); {
		parent := tsx.Unreparse(current.Expression())
		if ast.IsIdentifier(parent) {
			return parent.Text() == "exports" || (parent.Text() == "module" && current.Name().Text() == "exports")
		}
		current = parent
	}
	return false
}

// module.exports = …, module.exports.name = … or exports.name = ….
func isCommonJsExport(statement *ast.Node) bool {
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	assignment := tsx.Unreparse(statement.Expression())
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	return isCommonJsExportTarget(tsx.Unreparse(assignment.AsBinaryExpression().Left))
}

func hasExportModifier(statement *ast.Node) bool {
	return ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport)
}

// exportsFromModule is exportsFromModule of review-context.ts: a module that exports code is also imported by other
// code, so its entry point does not make it standalone tooling.
func exportsFromModule(context *rule.Context, source *ast.SourceFile) bool {
	return cachedFlag(context, source, moduleExportsKey, func() bool {
		for _, statement := range tsx.Statements(source.AsNode()) {
			if statement.Kind == ast.KindExportDeclaration || statement.Kind == ast.KindExportAssignment ||
				isCommonJsExport(statement) || hasExportModifier(statement) {
				return true
			}
		}
		return false
	})
}

// Browser UI modules import a UI framework and export a hook or composable, or the code
// runs inside such a hook or a hook callback. Their lists hold UI state, not server data.
var uiFrameworkModules = setOf("react", "preact", "vue", "svelte", "solid-js")

func importsUiFramework(context *rule.Context, source *ast.SourceFile) bool {
	return cachedFlag(context, source, uiFrameworkKey, func() bool {
		for _, statement := range tsx.Statements(source.AsNode()) {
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
		if statement.Name() != nil {
			return statement.Name().Text()
		}
		return ""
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
	value := ast.SkipOuterExpressions(tsx.Unreparse(declaration.Initializer), ast.OEKAll)
	if ast.IsFunctionLike(value) && declaration.Name().Kind == ast.KindIdentifier {
		return declaration.Name().Text()
	}
	return ""
}

func exportsHook(context *rule.Context, source *ast.SourceFile) bool {
	return cachedFlag(context, source, hookExportsKey, func() bool {
		for _, statement := range tsx.Statements(source.AsNode()) {
			if hasExportModifier(statement) && hookNamePattern.Test(hookDeclarationName(statement)) {
				return true
			}
		}
		return false
	})
}

func runsInsideHook(node *ast.Node) bool {
	return tsx.FindAncestor(node, func(ancestor *ast.Node) bool {
		if !ast.IsFunctionLike(ancestor) {
			return false
		}
		holder := tsx.Parent(ancestor)
		name := ""
		if ancestor.Kind == ast.KindFunctionDeclaration {
			if ancestor.Name() != nil {
				name = ancestor.Name().Text()
			}
		} else if holder.Kind == ast.KindVariableDeclaration && holder.Name().Kind == ast.KindIdentifier {
			name = holder.Name().Text()
		}
		if name != "" && hookNamePattern.Test(name) {
			return true
		}
		if holder.Kind != ast.KindCallExpression || tsx.Unreparse(holder.Expression()).Kind != ast.KindIdentifier ||
			!hookNamePattern.Test(tsx.Unreparse(holder.Expression()).Text()) {
			return false
		}
		for _, argument := range tsx.Arguments(holder) {
			if tsx.Unreparse(argument) == ancestor {
				return true
			}
		}
		return false
	}) != nil
}

func ClientHookContext(context *rule.Context, node *ast.Node, source *ast.SourceFile) string {
	if !importsUiFramework(context, source) || !(exportsHook(context, source) || runsInsideHook(node)) {
		return ""
	}
	return "Runs in a browser UI hook or composable module over UI state rather than on a server request path. Review in a front-end context if the list can grow large."
}

const SEED_REASON = "Runs in seed or demo-data setup rather than a request path."

func setupSourceContext(context *rule.Context, ruleID string, source *ast.SourceFile) string {
	file := source.FileName()
	runtime := sharedmisc.ClassifyExecutionContextOf(context, source, nil).Runtime
	if sharedmisc.TestPathKindInProjectOf(context, file, nil) != sharedmisc.TestPathNone || runtime == sharedmisc.RuntimeTestFixture {
		return "Runs in a test source rather than a request path."
	}
	if runtime == sharedmisc.RuntimeCLITooling && ruleID != "http-call-without-timeout" {
		return "Runs in CLI or developer tooling rather than a request path."
	}
	if ruleID == "await-before-early-exit" && runtime == sharedmisc.RuntimeBrowser {
		return "Runs in a browser UI hook rather than a server request path."
	}
	if seedSourcePattern.Test(reviewPaths(context)(file, false)) {
		return SEED_REASON
	}
	if buildConfigPattern.Test(file) {
		return "Runs in a build or tool configuration file rather than a request path."
	}
	if IsToolingSource(context, source) {
		return "Runs in operator tooling (scripts, standalone entry points, deployment, migrations or commands) rather than a request path."
	}
	return ""
}

func IsPredefinedMigrationSource(fileSystem vfs.FS, file string) bool {
	return predefinedMigrationPattern.Test(RelativeToProject(fileSystem, file, true))
}

func perItemQueryContext(context *rule.Context, ruleID string, source *ast.SourceFile) string {
	file := source.FileName()
	dynamicText := ruleID == "pg-dynamic-query-text"
	subject, advice := "A per-item query", "Review only if the data set can grow large or setup time matters."
	if dynamicText {
		subject, advice = "Dynamic SQL text", "Review only if any part of the text can come from user input."
	}
	switch {
	case sharedmisc.TestPathKindInProjectOf(context, file, nil) != sharedmisc.TestPathNone:
		return subject + " in a test source rather than a request path. " + advice
	case seedSourcePattern.Test(reviewPaths(context)(file, false)):
		return subject + " in seed or demo-data setup rather than a request path. " + advice
	case isBenchmarkSource(context, file):
		return subject + " in a benchmark rather than a request path. " + advice
	case IsToolingSource(context, source) || (!dynamicText && predefinedMigrationPattern.Test(reviewPaths(context)(file, true))):
		return subject + " in operator tooling (scripts, standalone entry points, deployment, migrations or commands) rather than a request path. " + advice
	}
	return ""
}

func lookupSourceContext(context *rule.Context, node *ast.Node, source *ast.SourceFile) string {
	file := source.FileName()
	runtime := sharedmisc.ClassifyExecutionContextOf(context, source, nil).Runtime
	if sharedmisc.TestPathKindInProjectOf(context, file, nil) != sharedmisc.TestPathNone || runtime == sharedmisc.RuntimeTestFixture {
		return "Lookup in a test source. Review only if the fixture can grow large."
	}
	if ClientSourcePattern.Test(file) {
		return "Client UI render code rather than a server request path. Review in a front-end context."
	}
	if reason := ClientHookContext(context, node, source); reason != "" {
		return reason
	}
	if seedSourcePattern.Test(reviewPaths(context)(file, false)) {
		return "Seed or demo-data setup runs outside request paths. Review if the data set can grow large."
	}
	if IsToolingSource(context, source) || runtime == sharedmisc.RuntimeCLITooling ||
		lookupToolingDirectoryPattern.Test(requesthelpers.RootRelativePath(context.FS(), file)) {
		return "Lookup in operator or container tooling that runs once rather than on a request path. Review if the data set can grow large."
	}
	return ""
}

func blockingSourceContext(context *rule.Context, node *ast.Node, source *ast.SourceFile) string {
	file := source.FileName()
	runtime := sharedmisc.ClassifyExecutionContextOf(context, source, nil).Runtime
	switch {
	case sharedmisc.TestPathKindInProjectOf(context, file, nil) != sharedmisc.TestPathNone || runtime == sharedmisc.RuntimeTestFixture:
		return "Synchronous call in a test source rather than a request path."
	case seedSourcePattern.Test(reviewPaths(context)(file, false)):
		return "Synchronous call in seed or demo-data setup rather than a request path."
	case buildConfigPattern.Test(file):
		return "Synchronous call in a build or tool configuration file, which runs when the tool starts rather than on a request path."
	case blockingToolingDirectoryPattern.Test(requesthelpers.RootRelativePath(context.FS(), file)):
		return "Synchronous call in container, boot, codemod, tooling or test-support code rather than a request path."
	case (runtime == sharedmisc.RuntimeCLITooling || IsToolingSource(context, source)) && collections.FindRepeatOwner(node, context.Checker) == nil:
		return "Synchronous call in operator or CLI tooling (scripts, deployment, migrations or commands). Prioritize if the server also imports this module."
	}
	return ""
}

func sourceKindContext(context *rule.Context, node *ast.Node, ruleID string, source *ast.SourceFile) string {
	switch {
	case perItemQueryRules[ruleID]:
		return perItemQueryContext(context, ruleID, source)
	case setupContextRules[ruleID]:
		return setupSourceContext(context, ruleID, source)
	case lookupRules[ruleID]:
		return lookupSourceContext(context, node, source)
	case blockingRules[ruleID]:
		return blockingSourceContext(context, node, source)
	}
	return ""
}

func RepeatedReviewContext(context *rule.Context, node *ast.Node, ruleID string, source *ast.SourceFile) string {
	if reason := specificReviewContext(context, node, ruleID, source); reason != "" {
		return reason
	}
	if reason := sourceKindContext(context, node, ruleID, source); reason != "" {
		return reason
	}
	return loopShapeContext(context, node, ruleID)
}

func loopShapeContext(context *rule.Context, node *ast.Node, ruleID string) string {
	if !loopRules[ruleID] {
		return ""
	}
	call := tsx.FindAncestor(node, ast.IsCallExpression)
	if call == nil {
		return ""
	}
	if reason := ormorm.LoopReviewReason(call, collections.FindRepeatOwner(call, context.Checker), context.Checker, ruleID); reason != nil {
		return *reason
	}
	return ""
}

func specificReviewContext(context *rule.Context, node *ast.Node, ruleID string, source *ast.SourceFile) string {
	file := source.FileName()
	if ruleID == "typeorm-existence-materialization" && seedModuleFile.Test(file) &&
		requesthelpers.PrivateProcessEntries(source).Len() > 0 && collections.FindRepeatOwner(node, context.Checker) == nil {
		return "One existence check in a seed module with a standalone process entry. Prioritize if this path also runs during requests."
	}
	if ruleID != "array-repeated-membership" && ruleID != "orm-query-in-loop" {
		return ""
	}
	fixture := specOrTestFile.Test(file)
	if ruleID == "orm-query-in-loop" && (fixture || seedModuleFile.Test(file)) {
		owner := collections.FindRepeatOwner(node, context.Checker)
		if owner != nil && owner.Kind == ast.KindForOfStatement && collections.FindRepeatOwner(owner, context.Checker) == nil &&
			smallCatalogue(context, owner) {
			return "The seed or test iterates a small literal catalogue. Review round trips if it grows or setup time matters."
		}
	}
	if ruleID == "array-repeated-membership" && fixture {
		owner := collections.FindRepeatOwner(node, context.Checker)
		if owner != nil && owner.Kind == ast.KindForStatement && owner.AsForStatement().Condition != nil && waitsBetweenPolls(owner) {
			return "This test polls with a timer between attempts. Compare lookup cost with the wait before allocating a Set."
		}
	}
	if isBenchmarkSource(context, file) {
		return benchmarkContext(context, node, source)
	}
	return ""
}

// benchmarkContext is the benchmark branch of specificReviewContext: work in a private benchmark entry point, reached
// only through standard array callbacks.
func benchmarkContext(context *rule.Context, node *ast.Node, source *ast.SourceFile) string {
	for parent := tsx.Parent(node); parent != nil; parent = tsx.Parent(parent) {
		if !ast.IsFunctionLike(parent) {
			continue
		}
		if parent.Kind == ast.KindFunctionDeclaration && tsx.Parent(parent) == source.AsNode() && parent.Name() != nil &&
			!hasExportModifier(parent) {
			if requesthelpers.PrivateProcessEntries(source).Has(parent.Name().Text()) {
				return "This work runs in a standalone benchmark. Check measurement isolation and per-run dependencies before changing it."
			}
		}
		call := tsx.Parent(parent)
		if call.Kind != ast.KindCallExpression || len(tsx.Arguments(call)) == 0 || tsx.Unreparse(tsx.Arguments(call)[0]) != parent ||
			!collections.IsStandardArrayCall(call, context.Checker) {
			return ""
		}
	}
	return ""
}

func createTestWriteClassifier(fileSystem vfs.FS) func(file, ruleID string) string {
	relativize := createProjectRelativizer(fileSystem, reviewWorkingDirectory(fileSystem))
	return func(file, ruleID string) string {
		if !testWriteRules[ruleID] {
			return ""
		}
		return testWriteContext(fileSystem, relativize(file, false), ruleID)
	}
}
