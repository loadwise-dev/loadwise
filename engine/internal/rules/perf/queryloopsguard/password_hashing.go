package queryloopsguard

import (
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	perfrequest "github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	nodeRsBcrypt     = "@node-rs/bcrypt"
	nodeRsArgon2     = "@node-rs/argon2"
	passwordHashRule = "password-hash-sync-in-async"
	passwordHashKind = "password-hash"
	// A hash reached through this many project functions below the callee is reported by default;
	// deeper is contextual.
	maxDefaultHelperHops = 1
	bcryptCost           = "about 50–100 ms at cost 10"
)

func asyncReplacements(name string) string {
	switch name {
	case "hashSync":
		return "await bcrypt.hash(password, rounds)"
	case "compareSync":
		return "await bcrypt.compare(password, hash)"
	case "genSaltSync":
		return "await bcrypt.genSalt(rounds)"
	case "verifySync":
		return "await bcrypt.verify(password, hash)"
	}
	return ""
}

// The argon2 package is async only; @node-rs/argon2 adds sync twins that take the same arguments.
func argon2SyncFunctions(name string) bool {
	return name == "hashSync" || name == "hashRawSync" || name == "verifySync"
}

// The Node fs rule reports these when they sit directly in async code; this module adds the one-hop
// helper case.
func cryptoReplacements(name string) string {
	switch name {
	case "scryptSync":
		return "await promisify(crypto.scrypt)(password, salt, keyLength)"
	case "pbkdf2Sync":
		return "await promisify(crypto.pbkdf2)(password, salt, iterations, keyLength, digest)"
	}
	return ""
}

var (
	syncHashNames = []string{"hashSync", "compareSync", "genSaltSync", "verifySync"}
	// The unflagged JavaScript pattern uses ASCII word boundaries, even next to non-ASCII letters.
	syncHashPattern        = regexp.MustCompile(`(?:^|[^A-Za-z0-9_])(?:` + strings.Join(syncHashNames, "|") + `)(?:$|[^A-Za-z0-9_])`)
	passwordHashModulePath = jsre.MustCompile(`[\\/]node_modules[\\/]`, "")
	syncHashPresence       = rule.NewKey[bool]("R-perf-query-loops-guard.syncHashPresence")
)

func mentionsSyncHash(filename, text string) bool {
	if !strings.Contains(text, "Sync") {
		return false
	}
	// Avoid scanning the whole file with a regexp for unrelated calls such as readFileSync.
	for _, name := range syncHashNames {
		if strings.Contains(text, name) {
			return coresyntaxast.IsSourceInput(filename) && !passwordHashModulePath.Test(filename) && syncHashPattern.MatchString(text)
		}
	}
	return false
}

func programHasSyncHash(program *rule.Program) bool {
	return syncHashPresence.InProgram(program, func() bool {
		if program.TS != nil {
			for _, source := range program.TS.SourceFiles() {
				// The native adapter has no getSourceFiles, so the TypeScript reads getToolingSourceFiles: the source inputs outside node_modules.
				if !source.IsDeclarationFile && mentionsSyncHash(source.FileName(), source.Text()) {
					return true
				}
			}
		}
		return false
	})
}

// syncHashCall is one blocking hashing call: the call, the name it is reported at and the operation.
type syncHashCall struct {
	node, name *ast.Node
	operation  string
}

// The wording of a sync call's async replacement and the time the sync call blocks for.
type syncHashAdvice struct {
	cost        string
	replacement string
}

// The async-owner walk of the Node fs rule, widened to request handlers.
func isRequestHandler(node *ast.Node) bool {
	parameters := tsx.Parameters(node)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
		return false
	}
	name := parameters[0].Name().Text()
	return name == "req" || name == "request"
}

func requestPathOwner(call *ast.Node) *ast.Node {
	for parent := tsx.Parent(call); parent != nil; parent = tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) && (coresyntaxast.IsAsyncFunction(parent) || isRequestHandler(parent)) {
			return parent
		}
	}
	return nil
}

func runsOnRequestPath(call *ast.Node, context *model.PerformanceRuleContext) bool {
	owner := requestPathOwner(call)
	if owner == nil {
		return false
	}
	// A server's listen callback runs at startup. Check only the immediate
	// owner so a route registered inside the callback still reports.
	registration := owner.Parent
	if !ast.IsCallExpression(registration) || !ast.IsPropertyAccessExpression(registration.Expression()) ||
		registration.Expression().Name().Text() != "listen" {
		return true
	}
	arguments := tsx.Arguments(registration)
	return len(arguments) < 2 || arguments[len(arguments)-1] != owner ||
		tsx.FindAncestor(call, ast.IsFunctionLike) != owner ||
		requestsql.StartedServerFramework(context.FS(), registration, context.Checker) == nil
}

// The module an import or require binds the call's root identifier to, for projects whose package
// types are not installed.
func importedModule(callee *ast.Node, typeChecker *checker.Checker) (string, bool) {
	root := callee
	if ast.IsPropertyAccessExpression(callee) {
		root = ast.SkipOuterExpressions(tsx.Unreparse(callee.Expression()), ast.OEKAll)
	}
	if !ast.IsIdentifier(root) {
		return "", false
	}
	symbol := typeChecker.GetSymbolAtLocation(root)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return "", false
	}
	declaration := symbol.Declarations[0]
	statement := tsx.FindAncestor(declaration, ast.IsImportDeclaration)
	if statement == nil {
		return requestnode.RequiredModuleOf(declaration, typeChecker)
	}
	imported := statement.AsImportDeclaration()
	if (imported.ImportClause != nil && imported.ImportClause.IsTypeOnly()) || !ast.IsStringLiteral(imported.ModuleSpecifier) {
		return "", false
	}
	return imported.ModuleSpecifier.Text(), true
}

// A call into one of packages: by the declaration's installed package, or by the import when the
// package types are missing.
func isPackageCall(call *ast.Node, typeChecker *checker.Checker, packages, modules []string) bool {
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		importedFrom, found := importedModule(tsx.Unreparse(call.Expression()), typeChecker)
		return found && slices.Contains(modules, importedFrom)
	}
	filename := system.NormalizeSlashes(ast.GetSourceFileOfNode(signature.Declaration()).FileName())
	const marker = "/node_modules/"
	start := strings.LastIndex(filename, marker)
	if start < 0 {
		return false
	}
	withinModules := filename[start+len(marker):]
	for _, name := range packages {
		if strings.HasPrefix(withinModules, name+"/") {
			return true
		}
	}
	return false
}

var filesWithSyncNames = rule.NewKey[bool]("R-perf-query-loops-guard.filesWithSyncNames")

// A renamed import or require still writes the export's name, so a file without one has nothing to resolve.
func writesSyncName(text string) bool {
	if !strings.Contains(text, "Sync") {
		return false
	}
	for _, names := range [][]string{syncHashNames, {"hashRawSync", "scryptSync", "pbkdf2Sync"}} {
		for _, name := range names {
			if strings.Contains(text, name) {
				return true
			}
		}
	}
	return false
}

// The export a called name stands for: `digest` in `import { hashSync as digest }` or a destructured
// require is hashSync. Resolving is skipped in files that never write a sync export name.
func calledOperation(name *ast.Node, context *rule.Context) string {
	mentionsSync := filesWithSyncNames.InFile(context, func() bool { return writesSyncName(context.File.Text()) })
	if !mentionsSync || ast.IsPropertyAccessExpression(tsx.Parent(name)) {
		return name.Text()
	}
	return exportedName(name, context.Checker)
}

// The export an identifier is bound to, else its own text.
func exportedName(name *ast.Node, typeChecker *checker.Checker) string {
	if binding := coresyntaxast.ResolveImportedBinding(name, typeChecker, nil); binding != nil && binding.Exported != nil {
		return *binding.Exported
	}
	return name.Text()
}

func isBcryptCall(call *ast.Node, typeChecker *checker.Checker) bool {
	return isPackageCall(call, typeChecker, []string{"bcrypt", "bcryptjs", nodeRsBcrypt, "@types/bcrypt", "@types/bcryptjs"}, []string{"bcrypt", "bcryptjs", nodeRsBcrypt})
}

func passwordHashingCalledName(callee *ast.Node) *ast.Node {
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name()
	}
	if ast.IsIdentifier(callee) {
		return callee
	}
	return nil
}

func passwordHashingReceiverLabel(callee *ast.Node, fallback string) string {
	if ast.IsPropertyAccessExpression(callee) {
		receiver := ast.SkipOuterExpressions(tsx.Unreparse(callee.Expression()), ast.OEKAll)
		if ast.IsIdentifier(receiver) {
			return receiver.Text()
		}
	}
	return fallback
}

func declarationName(node *ast.Node) string {
	if (ast.IsFunctionDeclaration(node) || ast.IsMethodDeclaration(node)) && node.Name() != nil && ast.IsIdentifier(node.Name()) {
		return node.Name().Text()
	}
	if ast.IsArrowFunction(node) || ast.IsFunctionExpression(node) {
		parent := tsx.Parent(node)
		if ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) {
			return parent.Name().Text()
		}
	}
	return ""
}

// The named sync function or method whose own body makes the call, so its callers decide where it runs.
func syncHelper(call *ast.Node) *ast.Node {
	helper := tsx.FindAncestor(tsx.Parent(call), ast.IsFunctionLike)
	if helper == nil || coresyntaxast.IsAsyncFunction(helper) ||
		(ast.IsFunctionDeclaration(helper) && helper.AsFunctionDeclaration().AsteriskToken != nil) ||
		(ast.IsMethodDeclaration(helper) && helper.AsMethodDeclaration().AsteriskToken != nil) ||
		(ast.IsFunctionExpression(helper) && helper.AsFunctionExpression().AsteriskToken != nil) ||
		isRequestHandler(helper) || declarationName(helper) == "" {
		return nil
	}
	return helper
}

func projectSources(context *model.PerformanceRuleContext) []*ast.SourceFile {
	var sources []*ast.SourceFile
	if context.Program == nil || context.Program.TS == nil {
		return sources
	}
	for _, source := range context.Program.TS.SourceFiles() {
		if coresyntaxast.IsSourceInput(source.FileName()) && !source.IsDeclarationFile && !passwordHashModulePath.Test(source.FileName()) &&
			!perfrequest.IsTestSource(context.FS(), system.NormalizeSlashes(source.FileName())) {
			sources = append(sources, source)
		}
	}
	return sources
}

func isSameDeclaration(candidate, helper *ast.Node) bool {
	return candidate != nil && candidate.Pos() == helper.Pos() &&
		ast.GetSourceFileOfNode(candidate).FileName() == ast.GetSourceFileOfNode(helper).FileName()
}

// The first project call to helper that itself runs on a request path: one hop up the call graph.
func findRequestPathCaller(helper *ast.Node, context *model.PerformanceRuleContext) *ast.Node {
	name := declarationName(helper)
	if name == "" {
		return nil
	}
	for _, source := range projectSources(context) {
		if !strings.Contains(source.Text(), name) {
			continue
		}
		var caller *ast.Node
		var visit func(*ast.Node)
		visit = func(node *ast.Node) {
			if caller != nil {
				return
			}
			if ast.IsCallExpression(node) {
				called := passwordHashingCalledName(tsx.Unreparse(node.Expression()))
				if called != nil && called.Text() == name && runsOnRequestPath(node, context) {
					signature := context.Checker.GetResolvedSignature(node)
					if signature != nil && isSameDeclaration(signature.Declaration(), helper) {
						caller = node
						return
					}
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(source.AsNode())
		if caller != nil {
			return caller
		}
	}
	return nil
}

// The caller comes from every project file, so the answer belongs to one program: a watch refresh
// reuses the helper's node when only another file changed.
var requestPathCallers = rule.NewKey[map[*ast.Node]*ast.Node]("R-perf-query-loops-guard.requestPathCallers")

func requestPathCaller(helper *ast.Node, context *model.PerformanceRuleContext) *ast.Node {
	if context.Program == nil {
		return nil
	}
	callers := requestPathCallers.InProgram(context.Program, func() map[*ast.Node]*ast.Node {
		return make(map[*ast.Node]*ast.Node)
	})
	if _, found := callers[helper]; !found {
		callers[helper] = findRequestPathCaller(helper, context)
	}
	return callers[helper]
}

func callerDescription(caller *ast.Node) string {
	owner := requestPathOwner(caller)
	source := ast.GetSourceFileOfNode(caller)
	line, _ := tsx.ECMALineAndCharacter(source, tsx.Start(source, caller))
	location := path.Base(system.NormalizeSlashes(source.FileName())) + ":" + jskit.NumberToString(float64(line+1))
	if owner != nil {
		if ownerName := declarationName(owner); ownerName != "" {
			return "`" + ownerName + "` (" + location + ")"
		}
	}
	return location
}

func reportThroughHelper(call syncHashCall, ruleID string, hash syncHashAdvice, context *model.PerformanceRuleContext) {
	helper := syncHelper(call.node)
	if helper == nil {
		return
	}
	caller := requestPathCaller(helper, context)
	if caller == nil {
		return
	}
	helperName := declarationName(helper)
	// The candidate search accepts any async caller, including startup and job
	// code. Require the request graph to cover both ends of this specific call.
	var details *rule.Object
	owner := tsx.FindAncestor(caller, ast.IsFunctionLike)
	if ruleID == "node-sync-crypto-in-async" && owner != nil && owner == requestPathOwner(caller) &&
		tsx.FindAncestor(tsx.Parent(owner), ast.IsFunctionLike) == nil &&
		perfrequest.HotPathOf(context.Context, caller).Rank == "request" &&
		perfrequest.HotPathOf(context.Context, call.node).Rank == "request" {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.RequestSyncHelper)
	}
	context.Report(call.name, ruleID,
		"`"+call.name.Text()+"` runs inside the sync helper `"+helperName+"`, which "+callerDescription(caller)+" calls on a request path, so it "+blockingImpact(call.operation, hash.cost)+". Make `"+helperName+"` async with `"+hash.replacement+"` and await it at each caller.",
		"", details)
}

func reportSyncHash(call syncHashCall, label string, hash syncHashAdvice, context *model.PerformanceRuleContext) {
	if !runsOnRequestPath(call.node, context) {
		reportThroughHelper(call, passwordHashRule, hash, context)
		return
	}
	context.Report(call.name, passwordHashRule,
		"`"+label+"."+call.name.Text()+"` "+blockingImpact(call.operation, hash.cost)+". Use `"+hash.replacement+"`.",
		harmlessHashReason(call.node, call.operation, context), nil)
}

// Why a direct sync call costs no other request anything, or nothing when it may.
func harmlessHashReason(node *ast.Node, operation string, context *model.PerformanceRuleContext) string {
	if runsInStatefulComponent(requestPathOwner(node), context.Checker) {
		return "This runs in a React component that keeps state, so it blocks only the screen of the person using it and no other request waits on the hash."
	}
	if operation == "genSaltSync" && saltsReportedHash(node, func(name *ast.Node) string { return calledOperation(name, context.Context) }) {
		return "Generating the salt is cheap; the blocking work is the `hashSync` call that uses it, reported on its own."
	}
	if asksAtTerminal(requestPathOwner(node), ast.GetSourceFileOfNode(node)) {
		return "This function asks the person at the terminal for input, so no other request waits on the hash."
	}
	return ""
}

// Whether this salt goes straight into a `hashSync` in the same function.
func saltsReportedHash(salt *ast.Node, operationOf func(name *ast.Node) string) bool {
	declaration := salt.Parent
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	owner := tsx.FindAncestor(declaration, ast.IsFunctionLike)
	if owner == nil {
		return false
	}
	var hashesIt func(*ast.Node) bool
	hashesIt = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			called := passwordHashingCalledName(tsx.Unreparse(node.Expression()))
			arguments := tsx.Arguments(node)
			if called != nil && operationOf(called) == "hashSync" && len(arguments) > 1 &&
				ast.IsIdentifier(arguments[1]) && arguments[1].Text() == declaration.Name().Text() {
				return true
			}
		}
		return node.ForEachChild(hashesIt)
	}
	return owner.ForEachChild(hashesIt)
}

var terminalPromptModules = []string{"inquirer", "prompts", "enquirer", "@clack/prompts", "readline", "node:readline", "readline/promises", "node:readline/promises", "readline-sync"}

// An interactive command line flow: its file loads a terminal prompt library and the function
// making the call prompts. A request handler never waits on a terminal.
func asksAtTerminal(owner *ast.Node, file *ast.SourceFile) bool {
	if owner == nil || isRequestHandler(owner) || !slices.ContainsFunc(file.Imports(), func(module *ast.Node) bool {
		return slices.Contains(terminalPromptModules, module.Text()) || strings.HasPrefix(module.Text(), "@inquirer/")
	}) {
		return false
	}
	var prompts func(*ast.Node) bool
	prompts = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			called := passwordHashingCalledName(tsx.Unreparse(node.Expression()))
			if called != nil && (called.Text() == "prompt" || called.Text() == "question") {
				return true
			}
		}
		return node.ForEachChild(prompts)
	}
	return owner.ForEachChild(prompts)
}

// The async twin of the same binding with the same arguments, for both property and named imports.
func sameArgumentsReplacement(node *ast.Node, operation string) string {
	source := ast.GetSourceFileOfNode(node)
	callee := strings.TrimSuffix(operation, "Sync")
	expression := tsx.Unreparse(node.Expression())
	if ast.IsPropertyAccessExpression(expression) {
		callee = tsx.Text(source, tsx.Unreparse(expression.Expression())) + "." + callee
	}
	arguments := tsx.Arguments(node)
	parts := make([]string, len(arguments))
	for index, argument := range arguments {
		parts[index] = tsx.Text(source, tsx.Unreparse(argument))
	}
	return "await " + callee + "(" + strings.Join(parts, ", ") + ")"
}

func checkBcryptCall(node, name *ast.Node, operation string, context *model.PerformanceRuleContext) {
	if !isBcryptCall(node, context.Checker) {
		return
	}
	label := passwordHashingReceiverLabel(tsx.Unreparse(node.Expression()), "bcrypt")
	template := asyncReplacements(operation)
	if template == "" {
		return
	}
	// @node-rs/bcrypt 1 takes a numeric cost and 2 takes { cost }, so its advice keeps the call's own arguments.
	var replacement string
	if isPackageCall(node, context.Checker, []string{nodeRsBcrypt}, []string{nodeRsBcrypt}) {
		replacement = sameArgumentsReplacement(node, operation)
	} else {
		// An identifier can contain $$, which JavaScript treats as a single dollar in replacement text.
		replacement = strings.Replace(template, "bcrypt.", strings.ReplaceAll(label, "$$", "$")+".", 1)
	}
	reportSyncHash(syncHashCall{node: node, name: name, operation: operation}, label, syncHashAdvice{cost: bcryptCost, replacement: replacement}, context)
}

func checkArgon2Call(node, name *ast.Node, operation string, context *model.PerformanceRuleContext) {
	label := passwordHashingReceiverLabel(tsx.Unreparse(node.Expression()), "argon2")
	replacement := sameArgumentsReplacement(node, operation)
	reportSyncHash(syncHashCall{node: node, name: name, operation: operation}, label, syncHashAdvice{cost: "tens of milliseconds at the default memory cost", replacement: replacement}, context)
}

func checkCryptoHashCall(node, name *ast.Node, operation string, context *model.PerformanceRuleContext) {
	expression := tsx.Unreparse(node.Expression())
	importedFrom, found := importedModule(expression, context.Checker)
	if runsOnRequestPath(node, context) || !found || (importedFrom != "crypto" && importedFrom != "node:crypto") {
		return
	}
	label := passwordHashingReceiverLabel(expression, "crypto")
	template := cryptoReplacements(operation)
	if template == "" {
		return
	}
	replacement := strings.Replace(template, "crypto.", strings.ReplaceAll(label, "$$", "$")+".", 1)
	hash := syncHashAdvice{cost: "often tens of milliseconds", replacement: replacement}
	reportThroughHelper(syncHashCall{node: node, name: name, operation: operation}, "node-sync-crypto-in-async", hash, context)
}

// A request-path call to a project function that reaches a sync bcrypt call through further
// helpers. A direct call inside the callee is reported at the bcrypt call itself, by reportThroughHelper. A test that
// calls such a helper serves no request, and a suite does it in every test.
func checkHashReachedThroughCallee(node, name *ast.Node, context *model.PerformanceRuleContext) {
	if context.Program == nil || !programHasSyncHash(context.Program) || !runsOnRequestPath(node, context) {
		return
	}
	if perfrequest.IsTestSource(context.FS(), system.NormalizeSlashes(context.File.FileName())) {
		return
	}
	summary := FunctionSummaries(context.Program.TS).SummaryOfCall(node)
	if summary == nil {
		return
	}
	for _, hash := range summary.Blocking {
		if hash.Fact.Kind != passwordHashKind || len(hash.Via) == 0 {
			continue
		}
		route := "`" + name.Text() + "` -> `" + strings.Join(hash.Via, "` -> `") + "`"
		operation := blockingOperation(hash, summary)
		invocation, impact, reason := blockingCallContext(node, context.Checker, operation)
		if len(hash.Via) > maxDefaultHelperHops || !summary.Complete {
			reason = "The sync hash sits several helpers below this request-path call, or the call chain was cut short, so confirm every helper runs on the request path before making them async."
		}
		replacement := asyncReplacements(operation)
		if replacement == "" {
			replacement = "undefined"
		}
		message := "`" + name.Text() + "()` " + invocation + " and reaches `" + operation + "` through " + route + ", which " + impact + ". Make the helpers async with `" + replacement + "` and await each of them."
		if other := otherBlockingHelper(hash, operation, summary); other != nil {
			otherRoute := "`" + name.Text() + "` -> `" + strings.Join(other.Via, "` -> `") + "`"
			message = "`" + name.Text() + "()` " + invocation + ". Its call graph includes `" + operation + "` through " + route +
				" and `" + other.Fact.Label + "` through " + otherRoute + ". Each synchronous operation blocks the event loop when it runs. " +
				"Check which paths run for this input. Use `" + replacement + "` or `" + asyncReplacements(other.Fact.Label) + "` as appropriate and await the helpers."
		}
		context.Report(name, passwordHashRule, message, reason, nil)
		return
	}
}

// CheckPasswordHashing is checkPasswordHashing.
func CheckPasswordHashing(node *ast.Node, context *model.PerformanceRuleContext) {
	name := passwordHashingCalledName(tsx.Unreparse(node.Expression()))
	if name == nil {
		return
	}
	operation := calledOperation(name, context.Context)
	switch {
	case argon2SyncFunctions(operation) && isPackageCall(node, context.Checker, []string{nodeRsArgon2}, []string{nodeRsArgon2}):
		checkArgon2Call(node, name, operation, context)
	case asyncReplacements(operation) != "":
		checkBcryptCall(node, name, operation, context)
	case cryptoReplacements(operation) != "":
		checkCryptoHashCall(node, name, operation, context)
	default:
		checkHashReachedThroughCallee(node, name, context)
	}
}
