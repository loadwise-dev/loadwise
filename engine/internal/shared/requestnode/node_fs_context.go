package requestnode

import (
	"math"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var cliCommandDirectory = jsre.MustCompile(`/src/commands/`, "")

// Scripts, dev tooling, end-to-end suites and boot-time folders run once, not per request; a loop
// in them can still be heavy.
var toolingPath = jsre.MustCompile(`(?:^|/)(?:scripts?|tools?|tooling|bin|cli|e2e|startup|docker)/`, "")

// Folders and files named as one-off tasks stay contextual even when the call sits in a loop.
var oneOffTaskDirectory = jsre.MustCompile(`(?:^|/)(?:[\w.-]*(?:release|generator|scaffold)[\w.-]*|create-[\w-]+)/`, "")
var oneOffTaskFile = jsre.MustCompile(`(?:^|/)(?:export|generate|make|backup|migrate|seed|release)[A-Z_.-][^/]*$`, "")
var applicationType = jsre.MustCompile(`^(?:Nest\w*Application|INestApplication\w*)$`, "")
var lambdaHandlerFile = jsre.MustCompile(`(?:^|[./_-])lambda[./-]handler\.[cm]?[jt]s$`, "i")
var nodeTypesDeclaration = jsre.MustCompile(`[/\\]node_modules[/\\]@types[/\\]node[/\\]`, "")
var testTypesDeclaration = jsre.MustCompile(`[/\\]node_modules[/\\]@types[/\\](?:jest|mocha)[/\\]`, "")
var debugFlagName = jsre.MustCompile(`(?:^|_)DEBUG(?:_|$)`, "")

var projectRootMarkers = []string{"package.json", "tsconfig.json", "jsconfig.json"}
var gitMarkers = []string{".git"}
var unitRunners = []string{"node:test", "vitest", "@jest/globals", "mocha"}
var serialRegistrations = []string{"it", "test", "before", "after", "beforeAll", "afterAll"}
var promiseCombinators = []string{"all", "allSettled", "any", "race"}

// Nest lifecycle hooks that run once before the application serves traffic.
var startupHooks = []string{"onModuleInit", "onApplicationBootstrap"}

// detachedWorkKey is the TypeScript's `detachedWork` WeakMap: owner -> offset of its first detached call.
var detachedWorkKey = rule.NewKey[map[*ast.Node]int]("requestnode.detachedWork")
var privateEntriesKey = rule.NewKey[*jskit.Map[string, *ast.Node]]("requestnode.privateProcessEntries")

// RequiredModule is requiredModule; ok is false where TypeScript returns undefined.
func RequiredModule(node *ast.Node, typeChecker *checker.Checker, identify func(argument *ast.Node) (string, bool)) (module string, ok bool) {
	if node == nil ||
		!ast.IsCallExpression(node) ||
		!ast.IsIdentifier(expressionOf(node)) ||
		expressionOf(node).Text() != "require" ||
		len(tsx.Arguments(node)) != 1 {
		return "", false
	}
	moduleName, identified := identify(astkit.Argument(node, 0))
	if !identified || moduleName == "" {
		return "", false
	}

	// The global Node require may have no declaration in a plain JS project.
	var declarations []*ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(expressionOf(node)); symbol != nil {
		declarations = symbol.Declarations
	}
	for _, declaration := range declarations {
		file := ast.GetSourceFileOfNode(declaration)
		if !file.IsDeclarationFile || !nodeTypesDeclaration.Test(file.FileName()) {
			return "", false
		}
	}
	return moduleName, true
}

func unitRunner(specifier *ast.Node) (string, bool) {
	if specifier != nil && ast.IsStringLiteralLike(specifier) && slices.Contains(unitRunners, specifier.Text()) {
		return specifier.Text(), true
	}
	return "", false
}

func hasRegistrationOptions(call *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) != 2 {
		return len(arguments) > 2
	}
	first := skipOuterExpressions(arguments[0])
	return !ast.IsStringLiteralLike(first) && !ast.IsTemplateExpression(first)
}

func concurrentRegistration(expression *ast.Node) bool {
	for ast.IsCallExpression(expression) || ast.IsPropertyAccessExpression(expression) {
		if ast.IsPropertyAccessExpression(expression) && (expression.Name().Text() == "concurrent" || expression.Name().Text() == "parallel") {
			return true
		}
		expression = expressionOf(expression)
	}
	return false
}

func serialTestBody(owner *ast.Node, typeChecker *checker.Checker) bool {
	registration := tsx.Parent(owner)
	if !ast.IsCallExpression(registration) || !ast.IsIdentifier(expressionOf(registration)) || hasRegistrationOptions(registration) {
		return false
	}
	if registrationArguments := tsx.Arguments(registration); len(registrationArguments) == 0 || tsx.Unreparse(registrationArguments[len(registrationArguments)-1]) != owner {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(expressionOf(registration))
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	var runner string
	var name string
	hasName := false
	if ast.IsImportSpecifier(declaration) || ast.IsImportClause(declaration) {
		if importDeclaration := tsx.FindAncestor(declaration, ast.IsImportDeclaration); importDeclaration != nil {
			runner, _ = unitRunner(importDeclaration.ModuleSpecifier())
		}
		hasName = true
		if ast.IsImportSpecifier(declaration) {
			specifierName := declaration.PropertyName()
			if specifierName == nil {
				specifierName = declaration.Name()
			}
			name = specifierName.Text()
		} else {
			name = "default"
		}
	} else if ast.IsBindingElement(declaration) && ast.IsObjectBindingPattern(declaration.Parent) {
		variable := declaration.Parent.Parent
		if !ast.IsVariableDeclaration(variable) || variable.Parent.Flags&ast.NodeFlagsConst == 0 {
			return false
		}
		runner, _ = RequiredModule(variable.Initializer(), typeChecker, unitRunner)
		key := declaration.PropertyName()
		if key == nil {
			key = declaration.Name()
		}
		switch key.Kind {
		case ast.KindIdentifier, ast.KindStringLiteral, ast.KindNumericLiteral, ast.KindNoSubstitutionTemplateLiteral:
			name = key.Text()
			hasName = true
		}
	} else if ast.IsVariableDeclaration(declaration) &&
		declaration.Parent.Flags&ast.NodeFlagsConst != 0 &&
		isNodeTestRequire(declaration, typeChecker) {
		runner = "node:test"
		name = "default"
		hasName = true
	} else if file := ast.GetSourceFileOfNode(declaration); file.IsDeclarationFile && testTypesDeclaration.Test(file.FileName()) {
		runner = "global"
		name = expressionOf(registration).Text()
		hasName = true
	}
	if !(runner != "" &&
		((hasName && slices.Contains(serialRegistrations, name)) || (runner == "node:test" && hasName && name == "default"))) {
		return false
	}
	// A nested test inherits the enclosing suite's concurrency configuration.
	for parent := tsx.Parent(registration); parent != nil; parent = tsx.Parent(parent) {
		if ast.IsCallExpression(parent) && (hasRegistrationOptions(parent) || concurrentRegistration(expressionOf(parent))) {
			return false
		}
	}
	return true
}

// isNodeTestRequire is `requiredModule(declaration.initializer, checker, unitRunner) === node:test`.
func isNodeTestRequire(declaration *ast.Node, typeChecker *checker.Checker) bool {
	module, required := RequiredModule(declaration.Initializer(), typeChecker, unitRunner)
	return required && module == "node:test"
}

func isProperty(node *ast.Node, receiver string, property string) bool {
	return ast.IsPropertyAccessExpression(node) &&
		ast.IsIdentifier(expressionOf(node)) &&
		expressionOf(node).Text() == receiver &&
		node.Name().Text() == property
}

func commonJsMainGuard(test *ast.Node) bool {
	if !ast.IsBinaryExpression(test) || test.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return false
	}
	left := test.AsBinaryExpression().Left
	right := test.AsBinaryExpression().Right
	return (isProperty(left, "require", "main") && ast.IsIdentifier(right) && right.Text() == "module") ||
		(isProperty(right, "require", "main") && ast.IsIdentifier(left) && left.Text() == "module")
}

func setsProcessStatus(node *ast.Node) bool {
	if ast.IsCallExpression(node) && isProperty(expressionOf(node), "process", "exit") {
		return true
	}
	if ast.IsBinaryExpression(node) &&
		node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		isProperty(node.AsBinaryExpression().Left, "process", "exitCode") {
		return true
	}
	return tsx.ForEachChildUntil(node, setsProcessStatus)
}

func functionsEndingInProcessExit(source *ast.SourceFile) map[string]bool {
	entries := map[string]bool{}
	for _, item := range tsx.Statements(source.AsNode()) {
		if !ast.IsFunctionDeclaration(item) || item.Name() == nil {
			continue
		}
		var last *ast.Node
		if body := item.Body(); body != nil {
			if statements := tsx.Statements(body); len(statements) > 0 {
				last = statements[len(statements)-1]
			}
		}
		if last != nil &&
			ast.IsExpressionStatement(last) &&
			ast.IsCallExpression(last.Expression()) &&
			isProperty(expressionOf(last.Expression()), "process", "exit") {
			entries[item.Name().Text()] = true
		}
	}
	return entries
}

// PrivateProcessEntries returns a read-only index of process entry points. Review callers can follow a
// reference into another file, whose entries must never populate the current file's cache.
func PrivateProcessEntries(context *rule.Context, source *ast.SourceFile) *jskit.Map[string, *ast.Node] {
	if source != context.File {
		return collectPrivateProcessEntries(source)
	}
	return privateEntriesKey.InFile(context, func() *jskit.Map[string, *ast.Node] {
		return collectPrivateProcessEntries(source)
	})
}

func collectPrivateProcessEntries(source *ast.SourceFile) *jskit.Map[string, *ast.Node] {
	entries := jskit.NewMap[string, *ast.Node]()
	var exitsAtEnd map[string]bool
	var inspect func(statement *ast.Node, guarded bool)
	inspect = func(statement *ast.Node, guarded bool) {
		if ast.IsBlock(statement) {
			for _, child := range tsx.Statements(statement) {
				inspect(child, guarded)
			}
		} else if ast.IsIfStatement(statement) && commonJsMainGuard(statement.Expression()) {
			inspect(statement.AsIfStatement().ThenStatement, true)
		} else if ast.IsExpressionStatement(statement) {
			outer := skipOuterExpressions(statement.Expression())
			unwrapped := outer
			if ast.IsVoidExpression(outer) || ast.IsAwaitExpression(outer) {
				unwrapped = skipOuterExpressions(outer.Expression())
			}
			if !ast.IsCallExpression(unwrapped) {
				return
			}
			call := unwrapped
			if ast.IsPropertyAccessExpression(expressionOf(call)) &&
				expressionOf(call).Name().Text() == "catch" &&
				ast.IsCallExpression(expressionOf(expressionOf(call))) {
				if !guarded && !slices.ContainsFunc(tsx.Arguments(call), setsProcessStatus) {
					return
				}
				call = expressionOf(expressionOf(call))
				// `main().then(() => process.exit(0)).catch(...)`: the entry is the call the chain starts from.
				for ast.IsPropertyAccessExpression(expressionOf(call)) &&
					(expressionOf(call).Name().Text() == "then" || expressionOf(call).Name().Text() == "finally") &&
					ast.IsCallExpression(expressionOf(expressionOf(call))) {
					call = expressionOf(expressionOf(call))
				}
			} else if !guarded {
				// A CLI can terminate inside main itself, with no top-level catch handler.
				if !ast.IsIdentifier(expressionOf(call)) {
					return
				}
				if exitsAtEnd == nil {
					exitsAtEnd = functionsEndingInProcessExit(source)
				}
				if !exitsAtEnd[expressionOf(call).Text()] {
					return
				}
			}
			if ast.IsIdentifier(expressionOf(call)) {
				entries.Set(expressionOf(call).Text(), expressionOf(call))
			}
		}
	}
	for _, statement := range tsx.Statements(source.AsNode()) {
		inspect(statement, false)
	}
	// Shared/exported handlers can serve traffic even if the module also invokes them at startup.
	var discardShared func(node *ast.Node)
	discardShared = func(node *ast.Node) {
		if entries.Len() == 0 {
			return
		}
		if ast.IsIdentifier(node) {
			entry, known := entries.Get(node.Text())
			parent := tsx.Parent(node)
			if known &&
				entry != node &&
				!(ast.IsPropertyAccessExpression(parent) && parent.Name() == node) &&
				!(ast.IsPropertyAssignment(parent) && parent.Name() == node) &&
				!(ast.IsFunctionDeclaration(parent) && parent.Name() == node) {
				entries.Delete(node.Text())
			}
		}
		tsx.ForEachChild(node, discardShared)
	}
	if entries.Len() > 0 {
		discardShared(source.AsNode())
	}
	return entries
}

// firstDetachedCall is the offset of the first `void call()` in the owner's body, or math.MaxInt for Infinity.
func firstDetachedCall(context *rule.Context, owner model.FunctionWithBody) int {
	compute := func() map[*ast.Node]int { return map[*ast.Node]int{} }
	var known map[*ast.Node]int
	if context.Program != nil {
		known = detachedWorkKey.InProgram(context.Program, compute)
	} else {
		known = compute()
	}
	if offset, found := known[owner]; found {
		return offset
	}
	var find func(node *ast.Node) *ast.Node
	find = func(node *ast.Node) *ast.Node {
		if ast.IsFunctionLike(node) {
			return nil
		}
		if ast.IsVoidExpression(node) && ast.IsCallExpression(skipOuterExpressions(node.Expression())) {
			return node
		}
		var found *ast.Node
		tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
			found = find(child)
			return found != nil
		})
		return found
	}
	offset := math.MaxInt
	if detached := find(owner.Body()); detached != nil {
		offset = detached.Pos()
	}
	known[owner] = offset
	return offset
}

// isConstProcessEntry: `const bootstrap = async () => {…}; void bootstrap();`: a private top-level function the module
// runs once on load.
func isConstProcessEntry(owner *ast.Node) bool {
	declaration := tsx.Parent(owner)
	if !(ast.IsArrowFunction(owner) || ast.IsFunctionExpression(owner)) || !ast.IsVariableDeclaration(declaration) {
		return false
	}
	statement := declaration.Parent.Parent
	if tsx.Unreparse(declaration.Initializer()) != owner ||
		!ast.IsIdentifier(declaration.Name()) ||
		declaration.Parent.Flags&ast.NodeFlagsConst == 0 ||
		!ast.IsVariableStatement(statement) ||
		!ast.IsSourceFile(statement.Parent) ||
		ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
		return false
	}
	name := declaration.Name().Text()
	invocations := 0
	for _, item := range tsx.Statements(statement.Parent) {
		if !ast.IsExpressionStatement(item) {
			continue
		}
		call := skipOuterExpressions(item.Expression())
		if ast.IsVoidExpression(call) || ast.IsAwaitExpression(call) {
			call = skipOuterExpressions(call.Expression())
		}
		if ast.IsCallExpression(call) &&
			ast.IsPropertyAccessExpression(expressionOf(call)) &&
			slices.Contains([]string{"catch", "then", "finally"}, expressionOf(call).Name().Text()) {
			call = expressionOf(call).Expression()
		}
		if ast.IsCallExpression(call) && ast.IsIdentifier(expressionOf(call)) && expressionOf(call).Text() == name {
			invocations++
		}
	}
	if invocations != 1 {
		return false
	}
	// Any other mention (an export list, a route registration, a second call) means it may run again.
	mentions := 0
	var count func(node *ast.Node)
	count = func(node *ast.Node) {
		if ast.IsIdentifier(node) && node.Text() == name {
			parent := tsx.Parent(node)
			if !(ast.IsPropertyAccessExpression(parent) && parent.Name() == node) {
				mentions++
			}
		}
		tsx.ForEachChild(node, count)
	}
	count(statement.Parent)
	return mentions == 2
}

func hasMarker(fileSystem vfs.FS, directory string, markers []string) bool {
	return slices.ContainsFunc(markers, func(marker string) bool {
		return sharedcore.SafeExists(fileSystem, joinPath(directory, marker))
	})
}

// ancestorWith returns ok false where TypeScript returns undefined.
func ancestorWith(fileSystem vfs.FS, directory string, markers []string) (string, bool) {
	for current := directory; ; current = parentDirectory(current) {
		if hasMarker(fileSystem, current, markers) {
			return current, true
		}
		if parentDirectory(current) == current || sharedcore.IsTempRoot(fileSystem, current) {
			return "", false
		}
	}
}

// tempProjectRoot returns ok false where TypeScript returns undefined.
func tempProjectRoot(fileSystem vfs.FS, directory string) (string, bool) {
	for current := directory; ; {
		parent := parentDirectory(current)
		if parent == current {
			return "", false
		}
		if sharedcore.IsTempRoot(fileSystem, parent) {
			return current, true
		}
		current = parent
	}
}

// computeRootRelativePath returns ok false where TypeScript returns null.
func computeRootRelativePath(fileSystem vfs.FS, fileName string) (string, bool) {
	currentDirectory := rule.ScanOf(fileSystem).CurrentDirectory
	absolute := resolvePath(currentDirectory, fileName)
	directory := parentDirectory(absolute)
	if repositoryRoot, found := ancestorWith(fileSystem, directory, gitMarkers); found {
		return rule.RelativePosix(repositoryRoot, absolute), true
	}
	fromWorkingDirectory := rule.RelativePosix(currentDirectory, absolute)
	if !system.IsParentRelative(fromWorkingDirectory) && !isAbsolutePath(fromWorkingDirectory) {
		return fromWorkingDirectory, true
	}
	root, found := ancestorWith(fileSystem, directory, projectRootMarkers)
	if !found {
		root, found = tempProjectRoot(fileSystem, directory)
	}
	if found {
		return rule.RelativePosix(root, absolute), true
	}
	return "", false
}

type scopedPath struct {
	relative string
	found    bool
}

// Each program records its own marker reads for replay and has one working directory.
var scopedPaths = rule.NewKey[map[string]scopedPath]("requestnode.scopedPaths")

func scopedRelativePath(fileSystem vfs.FS, fileName string) (string, bool) {
	program := rule.ProgramOfFS(fileSystem)
	if program == nil {
		return computeRootRelativePath(fileSystem, fileName)
	}
	paths := scopedPaths.InProgram(program, func() map[string]scopedPath { return map[string]scopedPath{} })
	result, known := paths[fileName]
	if !known {
		result.relative, result.found = computeRootRelativePath(fileSystem, fileName)
		paths[fileName] = result
	}
	return result.relative, result.found
}

// RootRelativePath is rootRelativePath. It probes the file system (project markers) and reads the working
// directory, hence the leading fileSystem parameter.
func RootRelativePath(fileSystem vfs.FS, fileName string) string {
	if relative, found := scopedRelativePath(fileSystem, fileName); found {
		return relative
	}
	return baseName(system.NormalizeSlashes(fileName))
}

// TestRelativePath is testRelativePath: explicit files can have no project or scan directory. Preserve their directory
// test exemptions.
func TestRelativePath(fileSystem vfs.FS, fileName string) string {
	if relative, found := scopedRelativePath(fileSystem, fileName); found {
		return relative
	}
	return fileName
}

// IsOneOffTaskFile is isOneOffTaskFile: `export-users.ts` or `generate.ts` names a one-off task, but
// `export.controller.ts` can hold a route handler, and a handler serves requests whatever its file is called.
func IsOneOffTaskFile(node *ast.Node, relative string) bool {
	return oneOffTaskFile.Test(relative) && requestsources.EnclosingRequestHandler(node) == nil
}

// pathContext returns ok false where TypeScript returns undefined.
func pathContext(fileSystem vfs.FS, call *ast.Node, isRepeated func(node *ast.Node) bool, awaitedHelper bool) (string, bool) {
	relative := RootRelativePath(fileSystem, ast.GetSourceFileOfNode(call).FileName())
	if cliCommandDirectory.Test("/" + relative) {
		return "Runs in a CLI command under src/commands rather than a request path; assess only if it shares a process with request handling.", true
	}
	// An awaited request chain outweighs a helper's filename (e.g. generate-report.ts).
	// Retain tooling directory and runtime checks, and the ordinary file check at the read.
	if oneOffTaskDirectory.Test(relative) ||
		(!awaitedHelper && IsOneOffTaskFile(call, relative)) ||
		(!isRepeated(call) && toolingPath.Test(relative)) {
		return "Runs in a script, tooling or boot-time file rather than a request path; assess only if it shares a process with request handling.", true
	}
	return "", false
}

func inPromiseCombinator(call *ast.Node, owner *ast.Node) bool {
	for parent := tsx.Parent(call); parent != nil && parent != owner; parent = tsx.Parent(parent) {
		if ast.IsCallExpression(parent) &&
			ast.IsPropertyAccessExpression(expressionOf(parent)) &&
			ast.IsIdentifier(expressionOf(expressionOf(parent))) &&
			expressionOf(expressionOf(parent)).Text() == "Promise" &&
			slices.Contains(promiseCombinators, expressionOf(parent).Name().Text()) {
			return true
		}
	}
	return false
}

func isDebugFlag(expression *ast.Node) bool {
	flag := skipOuterExpressions(expression)
	return ast.IsPropertyAccessExpression(flag) &&
		debugFlagName.Test(flag.Name().Text()) &&
		isProperty(expressionOf(flag), "process", "env")
}

// debugFlagReason returns ok false where TypeScript returns undefined.
func debugFlagReason(call *ast.Node, owner *ast.Node) (string, bool) {
	child := call
	for parent := tsx.Parent(call); parent != nil && parent != owner; child, parent = parent, tsx.Parent(parent) {
		if ast.IsIfStatement(parent) && child == parent.AsIfStatement().ThenStatement && isDebugFlag(parent.Expression()) {
			return "Synchronous work runs only when the debug environment flag is enabled; check deployments using that flag.", true
		}
	}
	return "", false
}

func isStartupHook(owner *ast.Node) bool {
	return ast.IsMethodDeclaration(owner) && ast.IsIdentifier(owner.Name()) && slices.Contains(startupHooks, owner.Name().Text())
}

// configuresApplication: a function that receives the Nest application wires it up once, before it serves traffic.
func configuresApplication(owner model.FunctionWithBody) bool {
	file := ast.GetSourceFileOfNode(owner)
	for _, parameter := range tsx.Parameters(owner) {
		if typeNode := tsx.DeclaredType(parameter); typeNode != nil && applicationType.Test(tsx.Text(file, typeNode)) {
			return true
		}
	}
	return false
}

func isPrivateEntryDeclaration(context *rule.Context, owner *ast.Node) bool {
	return ast.IsFunctionDeclaration(owner) &&
		owner.Name() != nil &&
		ast.IsSourceFile(owner.Parent) &&
		!ast.HasSyntacticModifier(owner, ast.ModifierFlagsExport) &&
		PrivateProcessEntries(context, owner.Parent.AsSourceFile()).Has(owner.Name().Text())
}

func isUnitTestBody(owner *ast.Node, typeChecker *checker.Checker) bool {
	return (ast.IsFunctionExpression(owner) || ast.IsArrowFunction(owner)) && serialTestBody(owner, typeChecker)
}

// handlerStatement returns nil where TypeScript returns undefined.
func handlerStatement(owner model.FunctionWithBody) *ast.Node {
	if ast.IsFunctionDeclaration(owner) {
		if owner.Name() != nil && owner.Name().Text() == "handler" {
			return owner
		}
		return nil
	}
	declaration := tsx.Parent(owner)
	if !ast.IsVariableDeclaration(declaration) ||
		!ast.IsIdentifier(declaration.Name()) ||
		declaration.Name().Text() != "handler" {
		return nil
	}
	statement := declaration.Parent.Parent
	if ast.IsVariableStatement(statement) && statement.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst != 0 {
		return statement
	}
	return nil
}

// isLambdaEntry: a handler used elsewhere in its module may also serve concurrent work in a shared process.
func isLambdaEntry(fileSystem vfs.FS, owner model.FunctionWithBody) bool {
	statement := handlerStatement(owner)
	if statement == nil || !ast.IsSourceFile(statement.Parent) || !ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
		return false
	}
	if !lambdaHandlerFile.Test(RootRelativePath(fileSystem, statement.Parent.AsSourceFile().FileName())) {
		return false
	}
	handlers, _ := sharedmisc.IdentifiersByName(statement.Parent).Get("handler")
	return len(handlers) == 1
}

const entryPointReason = "One operation directly in a private process entry point; assess startup cost or concurrent work."

// singleOperationReason: reasons that only hold for a single operation, so a call inside a loop never qualifies.
// ok is false where TypeScript returns undefined.
func singleOperationReason(call *ast.Node, context *model.PerformanceRuleContext, moduleName string, owner model.FunctionWithBody) (string, bool) {
	if configuresApplication(owner) {
		return "Runs once while the application is configured; assess startup time rather than request latency.", true
	}
	beforeDetachedWork := call.Pos() < firstDetachedCall(context.Context, owner)
	if moduleName == "fs" && beforeDetachedWork && perfanalysis.RunsOnlyInSchemaTooling(context.Context, owner) {
		return perfanalysis.SchemaToolingReason, true
	}
	if beforeDetachedWork && (isPrivateEntryDeclaration(context.Context, owner) || isConstProcessEntry(owner)) {
		return entryPointReason, true
	}
	if beforeDetachedWork && isLambdaEntry(context.FS(), owner) && requestsources.EnclosingRequestHandler(call) == nil {
		return "Direct operation in a Lambda handler. Check input size and whether the execution environment handles concurrent work.", true
	}
	if isUnitTestBody(owner, context.Checker) {
		return "One operation directly in a unit-test body or suite hook; assess test-worker contention.", true
	}
	return "", false
}

// ownerContext returns ok false where TypeScript returns undefined.
func ownerContext(call *ast.Node, context *model.PerformanceRuleContext, moduleName string, owner model.FunctionWithBody) (string, bool) {
	if inPromiseCombinator(call, owner) {
		return "", false
	}
	if debugReason, found := debugFlagReason(call, owner); found {
		return debugReason, true
	}
	if isStartupHook(owner) {
		return "Runs once from an application startup hook; assess boot time rather than request latency.", true
	}
	if !context.IsRepeated(call) {
		return singleOperationReason(call, context, moduleName, owner)
	}
	return "", false
}

// ContextualReason is contextualReason: why a blocking call is probably not on a request path, when the code shows it;
// owner is its async function, if any. ok is false where TypeScript returns undefined.
func ContextualReason(call *ast.Node, context *model.PerformanceRuleContext, moduleName string, owner model.FunctionWithBody, awaitedHelper bool) (reason string, ok bool) {
	if pathReason, found := pathContext(context.FS(), call, context.IsRepeated, awaitedHelper); found {
		return pathReason, true
	}
	runtime := sharedmisc.ClassifyExecutionContext(context.FS(), ast.GetSourceFileOfNode(call), context.Program.TS).Runtime
	if runtime == sharedmisc.RuntimeTestFixture {
		return "Synchronous call in a test or fixture source rather than a request path.", true
	}
	if runtime == sharedmisc.RuntimeCLITooling {
		return "Synchronous call in CLI or dev tooling rather than a request path.", true
	}
	if owner != nil {
		return ownerContext(call, context, moduleName, owner)
	}
	return "", false
}
