package requestnode

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	requesthelpers "github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A built-in module whose synchronous methods block the event loop, with the rule that reports them.
type blockingModule struct {
	rule    string
	advice  string
	methods []string
}

// Where a name comes from: a built-in module, and the method when the name is one of its exports.
type builtinBindingInfo = BlockingBindingInfo

// BlockingBindingInfo is the TS interface BlockingBinding: a call that resolves to a blocking method of a
// built-in module. Renamed because the function BlockingBinding owns that name in Go.
type BlockingBindingInfo struct {
	ModuleName string
	Method     string
}

var blockingModules = map[string]blockingModule{
	"fs": {rule: "node-sync-fs-in-async", advice: "Await the `node:fs/promises` equivalent, for example `await readFile(path)`.", methods: []string{
		"accessSync",
		"appendFileSync",
		"chmodSync",
		"chownSync",
		"closeSync",
		"copyFileSync",
		"cpSync",
		"existsSync",
		"fchmodSync",
		"fchownSync",
		"fdatasyncSync",
		"fstatSync",
		"fsyncSync",
		"ftruncateSync",
		"futimesSync",
		"globSync",
		"lchmodSync",
		"lchownSync",
		"linkSync",
		"lstatSync",
		"lutimesSync",
		"mkdirSync",
		"mkdtempDisposableSync",
		"mkdtempSync",
		"opendirSync",
		"openSync",
		"readdirSync",
		"readFileSync",
		"readlinkSync",
		"readSync",
		"readvSync",
		"realpathSync",
		"renameSync",
		"rmdirSync",
		"rmSync",
		"statfsSync",
		"statSync",
		"symlinkSync",
		"truncateSync",
		"unlinkSync",
		"utimesSync",
		"writeFileSync",
		"writeSync",
		"writevSync",
	}},
	"zlib": {rule: "node-sync-compression-in-async", advice: "Use the callback form through `util.promisify`, for example `await promisify(zlib.gzip)(buffer)`.", methods: []string{
		"brotliCompressSync",
		"brotliDecompressSync",
		"deflateRawSync",
		"deflateSync",
		"gunzipSync",
		"gzipSync",
		"inflateRawSync",
		"inflateSync",
		"unzipSync",
		"zstdCompressSync",
		"zstdDecompressSync",
	}},
	"crypto": {rule: "node-sync-crypto-in-async", advice: "Use the callback form through `util.promisify`, for example `await promisify(crypto.scrypt)(password, salt, keyLength)`.", methods: []string{
		"argon2Sync",
		"generateKeyPairSync",
		"pbkdf2Sync",
		"scryptSync",
	}},
	"child_process": {rule: "node-sync-process-in-async", advice: "Use `await promisify(execFile)(file, args)` or `spawn` with event handlers.", methods: []string{
		"execFileSync",
		"execSync",
		"spawnSync",
	}},
}
var syncHandlerModules = map[string]bool{"fs": true, "crypto": true}
var moduleForMethod = func() map[string]string {
	methods := make(map[string]string)
	for _, moduleName := range []string{"fs", "zlib", "crypto", "child_process"} {
		for _, method := range blockingModules[moduleName].methods {
			methods[method] = moduleName
		}
	}
	return methods
}()

// Every blocking method ends in Sync, so an identifier can only be one in a file that contains the word.
var namesSyncMethod = rule.NewKey[bool]("request-node.names-sync-method")

func builtinName(node *ast.Node) (string, bool) {
	if node == nil || !ast.IsStringLiteralLike(node) {
		return "", false
	}
	name := strings.TrimPrefix(node.Text(), "node:")
	if _, known := blockingModules[name]; known {
		return name, true
	}
	return "", false
}

func requiredBuiltin(node *ast.Node, typeChecker *checker.Checker) string {
	name, _ := requesthelpers.RequiredModule(node, typeChecker, builtinName)
	return name
}

func blockingModuleOf(moduleName string) blockingModule {
	found, ok := blockingModules[moduleName]
	if !ok {
		panic("Unknown blocking module: " + moduleName)
	}
	return found
}

func builtinBinding(symbol *ast.Symbol, typeChecker *checker.Checker) *builtinBindingInfo {
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if ast.IsImportClause(declaration) || ast.IsImportSpecifier(declaration) || ast.IsNamespaceImport(declaration) {
		statement := tsx.FindAncestor(declaration, ast.IsImportDeclaration)
		if statement == nil {
			return nil
		}
		imported := statement.AsImportDeclaration()
		moduleName, ok := builtinName(imported.ModuleSpecifier)
		if !ok || (imported.ImportClause != nil && imported.ImportClause.IsTypeOnly()) || declaration.IsTypeOnly() {
			return nil
		}
		binding := &builtinBindingInfo{ModuleName: moduleName}
		if ast.IsImportSpecifier(declaration) {
			if name := declaration.PropertyNameOrName().Text(); name != "default" {
				binding.Method = name
			}
		}
		return binding
	}
	if ast.IsImportEqualsDeclaration(declaration) && !declaration.IsTypeOnly() {
		reference := declaration.AsImportEqualsDeclaration().ModuleReference
		if ast.IsExternalModuleReference(reference) {
			if moduleName, ok := builtinName(reference.Expression()); ok {
				return &builtinBindingInfo{ModuleName: moduleName}
			}
		}
	}
	destructured := ast.IsBindingElement(declaration) && ast.IsObjectBindingPattern(tsx.Parent(declaration))
	variable := declaration
	if destructured {
		variable = tsx.Parent(tsx.Parent(declaration))
	}
	if !ast.IsVariableDeclaration(variable) || !requesthelpers.KeepsInitialValue(variable, declaration, typeChecker) {
		return nil
	}
	moduleName := requiredBuiltin(tsx.Unreparse(variable.Initializer()), typeChecker)
	if moduleName == "" {
		return nil
	}
	if !destructured {
		return &builtinBindingInfo{ModuleName: moduleName}
	}
	key := declaration.PropertyNameOrName()
	if ast.IsIdentifier(key) || ast.IsStringLiteralLike(key) {
		return &builtinBindingInfo{ModuleName: moduleName, Method: key.Text()}
	}
	return nil
}
func isImmediatelyInvoked(node *ast.Node) bool {
	if !ast.IsArrowFunction(node) && (!ast.IsFunctionExpression(node) || node.AsFunctionExpression().AsteriskToken != nil) {
		return false
	}
	expression := node
	for ast.IsParenthesizedExpression(tsx.Parent(expression)) {
		expression = tsx.Parent(expression)
	}
	parent := tsx.Parent(expression)
	return ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == expression
}

func asyncOwner(call *ast.Node) *ast.Node {
	for child, parent := call, tsx.Parent(call); parent != nil; child, parent = parent, tsx.Parent(parent) {
		// An instance field runs when the instance is constructed, possibly much later.
		if ast.IsPropertyDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == child && !ast.HasSyntacticModifier(parent, ast.ModifierFlagsStatic) {
			return nil
		}
		if !coresyntaxast.HasFunctionBody(parent) || (tsx.Unreparse(parent.Body()) != child && !slices.Contains(tsx.Parameters(parent), child)) {
			continue
		}
		if ast.HasSyntacticModifier(parent, ast.ModifierFlagsAsync) {
			return parent
		}
		if !isImmediatelyInvoked(parent) {
			return nil
		}
	}
	return nil
}

// A plain (req, res) handler or route method runs a sync file call on every request, just like an async one.
func syncRequestHandler(call *ast.Node) *ast.Node {
	for child, parent := call, tsx.Parent(call); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if !ast.IsFunctionLike(parent) {
			continue
		}
		if !coresyntaxast.HasFunctionBody(parent) || tsx.Unreparse(parent.Body()) != child {
			return nil
		}
		if requestsources.IsRequestHandler(parent) && !ast.HasSyntacticModifier(parent, ast.ModifierFlagsAsync) {
			return parent
		}
		return nil
	}
	return nil
}

func blockingOwner(call *ast.Node) *ast.Node {
	if owner := asyncOwner(call); owner != nil {
		return owner
	}
	return syncRequestHandler(call)
}

const maxPendingCalls = 256

// Lifecycle methods a server calls once while it boots.
var startupMethodNames = map[string]bool{"onModuleInit": true, "onApplicationBootstrap": true, "init": true, "initialize": true, "bootstrap": true, "start": true}
var applicationFactories = map[string]bool{"create": true, "createApplicationContext": true, "createMicroservice": true}

func isMemoizingAssignment(kind ast.Kind) bool {
	return kind == ast.KindQuestionQuestionEqualsToken || kind == ast.KindBarBarEqualsToken
}

// `await NestFactory.create(AppModule)`: the function builds the application, so it runs once per boot.
func createsApplication(owner *ast.Node) bool {
	creates := false
	forEachDirectCall(tsx.Unreparse(owner.Body()), func(call *ast.Node) {
		callee := tsx.Unreparse(call.Expression())
		if creates || !ast.IsPropertyAccessExpression(callee) {
			return
		}
		receiver := tsx.Unreparse(callee.Expression())
		creates = ast.IsIdentifier(receiver) && receiver.Text() == "NestFactory" && applicationFactories[callee.Name().Text()]
	})
	return creates
}

// Registering both routes and a plugin on the Fastify parameter distinguishes
// server setup from an ordinary helper that also takes the server as input.
func registersFastifyPlugin(owner *ast.Node, typeChecker *checker.Checker) bool {
	parameters := tsx.Parameters(owner)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
		return false
	}
	typeNode := tsx.DeclaredType(parameters[0])
	if typeNode == nil || !strings.HasPrefix(tsx.Text(ast.GetSourceFileOfNode(owner), typeNode), "Fastify") {
		return false
	}
	server := parameters[0].Name()
	var route, register bool
	forEachDirectCall(tsx.Unreparse(owner.Body()), func(call *ast.Node) {
		callee := tsx.Unreparse(call.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			return
		}
		method := callee.Name().Text()
		if (method == "route" || method == "register") && collections.SameBinding(tsx.Unreparse(callee.Expression()), server, typeChecker) {
			route = route || method == "route"
			register = register || method == "register"
		}
	})
	return route && register
}

func methodName(method *ast.Node) string {
	name := method.Name()
	if ast.IsIdentifier(name) || ast.IsPrivateIdentifier(name) {
		return name.Text()
	}
	return ""
}

func isPrivateMethod(method *ast.Node) bool {
	return ast.IsPrivateIdentifier(method.Name()) || tsx.HasModifier(method, ast.KindPrivateKeyword)
}

// `this.method(...)` calls of a private method, which can only come from its own class.
func ownClassCalls(method *ast.Node) []*ast.Node {
	name := methodName(method)
	var calls []*ast.Node
	tsx.ForEachDescendant(tsx.Parent(method), func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		callee := tsx.Unreparse(node.Expression())
		if ast.IsPropertyAccessExpression(callee) && tsx.Unreparse(callee.Expression()).Kind == ast.KindThisKeyword && callee.Name().Text() == name {
			calls = append(calls, node)
		}
	})
	return calls
}

// `this.cache ??= this.load()` runs the call once and reuses its promise afterwards.
func isMemoized(call *ast.Node) bool {
	assignment := tsx.Parent(ast.SkipOuterExpressions(call, ast.OEKAll))
	return ast.IsBinaryExpression(assignment) && isMemoizingAssignment(assignment.AsBinaryExpression().OperatorToken.Kind) && ast.SkipOuterExpressions(assignment.AsBinaryExpression().Right, ast.OEKAll) == call
}

// Verdicts are cached per method so a second call from the same caller reuses it; a method still
// being decided counts as false, so a call cycle never proves startup-only.
func runsOnceAtStartup(method *ast.Node, verdicts map[*ast.Node]bool) bool {
	if !ast.IsMethodDeclaration(method) {
		return false
	}
	if known, ok := verdicts[method]; ok {
		return known
	}
	verdicts[method] = false
	verdict := startupMethodNames[methodName(method)] || calledOnlyAtStartup(method, verdicts)
	verdicts[method] = verdict
	return verdict
}

func calledOnlyAtStartup(method *ast.Node, verdicts map[*ast.Node]bool) bool {
	if !isPrivateMethod(method) {
		return false
	}
	calls := ownClassCalls(method)
	for _, call := range calls {
		if isMemoized(call) {
			continue
		}
		caller := tsx.FindAncestor(tsx.Parent(call), ast.IsFunctionLike)
		if caller == nil || !runsOnceAtStartup(caller, verdicts) {
			return false
		}
	}
	return len(calls) > 0
}

func startupOnlyReason(owner *ast.Node) string {
	if createsApplication(owner) {
		return "Runs in the function that creates the application, which happens once per boot rather than per request."
	}
	if runsOnceAtStartup(owner, make(map[*ast.Node]bool)) {
		return "Runs from a boot lifecycle method or a call cached after its first run, so it blocks once rather than per request; assess startup time."
	}
	return ""
}
func blockingContext(call *ast.Node, context *rule.Context, moduleName string) string {
	owner := asyncOwner(call)
	performance := &model.PerformanceRuleContext{Context: context, IsRepeated: func(node *ast.Node) bool {
		return collections.IsRepeated(node, context.Checker)
	}}
	if reason, ok := requesthelpers.ContextualReason(call, performance, moduleName, owner); ok {
		return reason
	}
	if owner != nil {
		if moduleName == "fs" && registersFastifyPlugin(owner, context.Checker) && !performance.IsRepeated(call) {
			return "Synchronous file access during Fastify route and plugin registration. Assess startup time."
		}
		return startupOnlyReason(owner)
	}
	return ""
}

const syncFsRule = "node-sync-fs-in-async"

// File calls whose blocking time grows with the data moved. A stat or existence probe takes microseconds.
var contentSyncMethods = map[string]bool{"appendFileSync": true, "copyFileSync": true, "cpSync": true,
	"readFileSync": true, "readSync": true, "readvSync": true,
	"writeFileSync": true, "writeSync": true, "writevSync": true}

// Confirmed only for a sync file call that moves contents and that the call graph puts in a request handler or one call
// below it. A remaining contextual reason is combined with this evidence in the settings.
func perRequestDetails(call *ast.Node, ruleID, method string, context *rule.Context) *rule.Object {
	if ruleID != syncFsRule || !contentSyncMethods[method] {
		return nil
	}
	hotPath := HotPathOf(context, call)
	if hotPath.Rank != "request" || hotPath != requestHotPath(1) && hotPath.Reason != "inside a request handler" {
		return nil
	}
	return rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.PerRequestFileContent)
}

func reportBlockingCall(call *ast.Node, binding *builtinBindingInfo, context *rule.Context) {
	if binding == nil || binding.Method == "" || binding.ModuleName == "" || moduleForMethod[binding.Method] != binding.ModuleName {
		return
	}
	moduleName := binding.ModuleName
	module := blockingModuleOf(moduleName)
	subject := moduleName + "." + binding.Method
	message := subject + " blocks the event loop inside this async function. " + module.advice
	if asyncOwner(call) == nil {
		// Only file reads and crypto are reported in plain request handlers. The password rule leaves
		// a crypto hash on a request path to this rule.
		if !syncHandlerModules[moduleName] {
			return
		}
		// A file can be read once and reused; a hash depends on each request's input.
		remedy := "Make the handler async."
		if moduleName == "fs" {
			remedy = "Do it once at startup and reuse the result, or make the handler async."
		}
		message = subject + " blocks the event loop on every request to this handler. " + remedy + " " + module.advice
	}
	details := perRequestDetails(call, module.rule, binding.Method, context)
	if details == nil && context.Scan.ProofOnly(module.rule) {
		return
	}
	context.Report(call, module.rule, message, blockingContext(call, context, moduleName), details)
}

func blockingCallee(call *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
}

func FlushBlockingCalls(context *rule.Context, calls []*ast.Node) {
	// Resolve direct calls that may be aliased imports before reporting, in source order.
	symbols := make([]*ast.Symbol, len(calls))
	for index, call := range calls {
		symbols[index] = context.Checker.GetSymbolAtLocation(blockingCallee(call))
	}
	for index, call := range calls {
		reportBlockingCall(call, builtinBinding(symbols[index], context.Checker), context)
	}
	// A Go slice's length belongs to its caller; the caller reslices the queue after flushing.
}

// BlockingBinding returns the blocking built-in a call resolves to, whatever function it sits in.
func BlockingBinding(call *ast.Node, typeChecker *checker.Checker) *BlockingBindingInfo {
	target := blockingCallee(call)
	if ast.IsIdentifier(target) {
		binding := builtinBinding(typeChecker.GetSymbolAtLocation(target), typeChecker)
		if binding != nil && binding.ModuleName != "" && binding.Method != "" && moduleForMethod[binding.Method] == binding.ModuleName {
			return binding
		}
		return nil
	}
	method, _ := coresyntaxast.StaticMemberName(target)
	if moduleForMethod[method] == "" {
		return nil
	}
	origin := blockingReceiver(tsx.Unreparse(target.Expression()), typeChecker)
	if origin != nil && origin.ModuleName != "" && origin.Method == "" && moduleForMethod[method] == origin.ModuleName {
		return &BlockingBindingInfo{ModuleName: origin.ModuleName, Method: method}
	}
	return nil
}

func blockingReceiver(receiver *ast.Node, typeChecker *checker.Checker) *builtinBindingInfo {
	receiver = ast.SkipOuterExpressions(receiver, ast.OEKAll)
	if ast.IsIdentifier(receiver) {
		return builtinBinding(typeChecker.GetSymbolAtLocation(receiver), typeChecker)
	}
	return &builtinBindingInfo{ModuleName: requiredBuiltin(receiver, typeChecker)}
}

var multerPackage = jsre.MustCompile(`\/node_modules\/(?:@types\/)?multer\/`, "")

func isMulterDiskStorage(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		callee = callee.Name()
	} else if !ast.IsIdentifier(callee) {
		return false
	}
	if callee.Text() != "diskStorage" {
		return false
	}
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return false
	}
	filename := system.NormalizeSlashes(ast.GetSourceFileOfNode(signature.Declaration()).FileName())
	return filename != "" && multerPackage.Test(filename)
}

func forEachDirectCall(body *ast.Node, visit func(*ast.Node)) {
	var walk func(*ast.Node)
	walk = func(node *ast.Node) {
		if node != body && ast.IsFunctionLike(node) {
			return
		}
		if ast.IsCallExpression(node) {
			visit(node)
		}
		tsx.ForEachChild(node, walk)
	}
	walk(body)
}

func bodyOf(declaration *ast.Node) *ast.Node {
	return tsx.Unreparse(declaration.Body())
}

func projectFunctionBody(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	declaration := signature.Declaration()
	if declaration == nil || ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return nil
	}
	if ast.IsFunctionLike(declaration) {
		return bodyOf(declaration)
	}
	if ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil {
		value := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
		if ast.IsFunctionLike(value) {
			return bodyOf(value)
		}
	}
	return nil
}

// Multer calls diskStorage's destination and filename once per uploaded file, on the request path,
// so blocking work there (or in a helper they call) stalls every concurrent request.
func firstBlockingBinding(body *ast.Node, typeChecker *checker.Checker) *BlockingBindingInfo {
	var found *BlockingBindingInfo
	forEachDirectCall(body, func(nested *ast.Node) {
		if found == nil {
			found = BlockingBinding(nested, typeChecker)
		}
	})
	return found
}

func checkUploadCallbacks(call *ast.Node, context *rule.Context) {
	typeChecker := context.Checker
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return
	}
	options := ast.SkipOuterExpressions(arguments[0], ast.OEKAll)
	if !ast.IsObjectLiteralExpression(options) || !isMulterDiskStorage(call, typeChecker) {
		return
	}
	for _, property := range options.Properties() {
		callback := property
		if ast.IsPropertyAssignment(property) {
			callback = ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll)
		}
		if !ast.IsFunctionLike(callback) {
			continue
		}
		callbackBody := bodyOf(callback)
		if callbackBody == nil {
			continue
		}
		name := "undefined"
		if property.Name() != nil {
			name = context.NodeText(property.Name())
		}
		where := "inside the multer `" + name + "` callback, once per uploaded file,"
		forEachDirectCall(callbackBody, func(inner *ast.Node) {
			if direct := BlockingBinding(inner, typeChecker); direct != nil {
				if coresyntaxast.IsAsyncFunction(callback) {
					return
				}
				reportUploadCall(inner, direct.ModuleName+"."+direct.Method+" runs "+where, direct, context)
				return
			}
			body := projectFunctionBody(inner, typeChecker)
			if body == nil || coresyntaxast.IsAsyncFunction(tsx.Parent(body)) {
				return
			}
			reached := firstBlockingBinding(body, typeChecker)
			if reached == nil {
				return
			}
			helper := "`" + context.NodeText(tsx.Unreparse(inner.Expression())) + "()`"
			reportUploadCall(inner, helper+" runs "+reached.ModuleName+"."+reached.Method+" "+where, reached, context)
		})
	}
}

func reportUploadCall(call *ast.Node, subject string, binding *BlockingBindingInfo, context *rule.Context) {
	context.Report(call, blockingModuleOf(binding.ModuleName).rule, subject+" and blocks the event loop each time. Move one-time setup, such as creating the upload directory, to startup. Otherwise use the asynchronous API and invoke the multer callback when it completes.", "", nil)
}

// CheckNodeBlockingCall: pending is nil when the TS omits the optional array.
func CheckNodeBlockingCall(context *rule.Context, call *ast.Node, pending *[]*ast.Node) {
	typeChecker := context.Checker
	checkUploadCallbacks(call, context)
	target := blockingCallee(call)
	if ast.IsIdentifier(target) {
		if !namesSyncMethod.InFile(context, func() bool { return strings.Contains(context.Text, "Sync") }) || blockingOwner(call) == nil {
			return
		}
		if pending != nil {
			*pending = append(*pending, call)
			if len(*pending) == maxPendingCalls {
				FlushBlockingCalls(context, *pending)
				*pending = (*pending)[:0]
			}
		} else {
			reportBlockingCall(call, builtinBinding(typeChecker.GetSymbolAtLocation(target), typeChecker), context)
		}
		return
	}
	method, _ := coresyntaxast.StaticMemberName(target)
	if moduleForMethod[method] == "" || blockingOwner(call) == nil {
		return
	}
	origin := blockingReceiver(tsx.Unreparse(target.Expression()), typeChecker)
	if origin != nil && origin.Method == "" {
		reportBlockingCall(call, &builtinBindingInfo{ModuleName: origin.ModuleName, Method: method}, context)
	}
}

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "request/node-fs#checkNodeBlockingCall", Unit: unitID,
		Rules: []string{syncFsRule, "node-sync-compression-in-async", "node-sync-crypto-in-async", "node-sync-process-in-async"},
		// The Go checker resolves individual symbols in process, like the unbatched TS checker.
		Node: func(context *rule.Context, call *ast.Node) { CheckNodeBlockingCall(context, call, nil) },
	})
}
