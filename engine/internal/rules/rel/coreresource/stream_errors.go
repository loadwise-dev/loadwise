// Three correctness rules about outside data and streams that fail at runtime: `.pipe()` without
// error handling,
// `JSON.parse` of outside input outside a try block, and request numbers used with no NaN or range
// check.
package coreresource

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/asyncasync"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	ruleproof "github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const unitID = "R-rel-core-resource"

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "datastores/pg-integrity#checkPgIntegrity", Unit: unitID,
		Rules: []string{"pg-transaction-on-pool", "pg-advisory-lock-session", "pg-listen-session", "mysql-session-on-pool"},
		Node:  func(context *rule.Context, call *ast.Node) { CheckPgIntegrity(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "async/stream-errors#check", Unit: unitID,
		// check() also calls checkRequestNumber, whose rule belongs to R-rel-async-async.
		Rules: []string{"stream-pipe-unhandled-error", "json-parse-unguarded", "request-number-unvalidated"},
		Node:  func(context *rule.Context, node *ast.Node) { Check(node, context) },
	}, rule.Entry{
		Hook: perf.HookPrefixUnary, Name: "async/stream-errors#check", Unit: unitID,
		Rules: []string{"request-number-unvalidated"},
		Node:  func(context *rule.Context, node *ast.Node) { Check(node, context) },
	})
}

const pipeRule = "stream-pipe-unhandled-error"
const parseRule = "json-parse-unguarded"

const pipeMessage = "`.pipe()` does not forward errors: if the source or destination stream errors and nothing listens for `error`, the process crashes or the file descriptor and socket leak. Use `await pipeline(source, ...destinations)` from `node:stream/promises`, or attach an `error` handler to every stream."
const parseMessage = "`JSON.parse` throws on malformed input, and this value comes from outside the process with no try/catch around the parse. Wrap the parse in try/catch and answer or skip the bad input, or validate it with a schema parser that returns an error instead of throwing."

var streamFactory = jsre.MustCompile(`^(?:create\w*Stream|createGzip|createGunzip|createDeflate|createInflate|createDeflateRaw|createInflateRaw|createUnzip|createBrotliCompress|createBrotliDecompress|createCipheriv|createDecipheriv|createHash|createHmac)$`, "")
var streamName = jsre.MustCompile(`stream$|^(?:readable|writable|duplex|transform|gzip|gunzip|upstream)$`, "i")
var requestStreamName = jsre.MustCompile(`^(?:req|request|res|response|reply)$`, "")
var errorListenerMethods = map[string]bool{"on": true, "once": true, "addListener": true, "prependListener": true, "prependOnceListener": true}

// Other stream methods that return the stream itself.
var chainedStreamMethods = map[string]bool{"setEncoding": true, "setMaxListeners": true, "pause": true, "resume": true}
var completionHelpers = map[string]bool{"pipeline": true, "finished": true, "eos": true, "pump": true, "endOfStream": true}
var observableTypes = jsre.MustCompile(`^(?:Observable|Subscribable|Subject|BehaviorSubject|ReplaySubject|AsyncSubject|ConnectableObservable)$`, "")
var nodeTypesPackages = []string{"@types/node"}

// pipeMethod stands for the string form of isMethodCall's `names` argument.
var pipeMethod = map[string]bool{"pipe": true}

func isMethodCall(node *ast.Node, names map[string]bool) bool {
	if node == nil || !ast.IsCallExpression(node) {
		return false
	}
	method, ok := coresyntaxast.StaticMemberName(sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression())))
	return ok && names[method]
}

func streamMethodReceiver(call *ast.Node) *ast.Node {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	return tsx.Unreparse(callee.Expression())
}

func chainedMethodCall(receiver *ast.Node, methods map[string]bool) *ast.Node {
	receiver = sharedmisc.OutermostExpression(receiver)
	access := tsx.Parent(receiver)
	if !ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access) {
		return nil
	}
	call := tsx.Parent(sharedmisc.OutermostExpression(access))
	if !isMethodCall(call, methods) || streamMethodReceiver(call) != receiver {
		return nil
	}
	return call
}

// isPackageTypeChecks holds the per-file isPackageType of the performance context (createPackageTypeChecker).
var isPackageTypeChecks = rule.NewKey[func(node *ast.Node, packages []string, typeNames []string) bool](unitID + ".isPackageType")

// isPackageType is `context.isPackageType` of the performance rule context. A nil typeNames is the omitted argument.
func isPackageType(context *rule.Context, node *ast.Node, packages []string, typeNames []string) bool {
	check := isPackageTypeChecks.InFile(context, func() func(node *ast.Node, packages []string, typeNames []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return check(tsx.Unreparse(node), packages, typeNames)
}

// typeSymbolName returns "" where the TS returns undefined.
func typeSymbolName(node *ast.Node, context *rule.Context) string {
	nodeType := context.Checker.GetTypeAtLocation(node)
	if nodeType == nil || nodeType.Symbol() == nil {
		return ""
	}
	return nodeType.Symbol().Name
}

func isNodeType(node *ast.Node, context *rule.Context) bool {
	return isPackageType(context, node, nodeTypesPackages, nil)
}

// The value a local `const` was initialised with, so `const file = fs.createReadStream(p);
// file.pipe(res)` resolves. Nil where the TS returns undefined.
func localInitializer(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	declaration := localDeclaration(identifier, typeChecker)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	return sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
}

// ---- stream-pipe-unhandled-error ----

// pipeStages returns the source and the stages; a stage is nil where `.pipe()` was called without an argument.
func pipeStages(call *ast.Node) (source *ast.Node, stages []*ast.Node) {
	current := call
	for isMethodCall(current, pipeMethod) {
		var stage *ast.Node
		if arguments := tsx.Arguments(current); len(arguments) > 0 {
			stage = tsx.Unreparse(arguments[0])
		}
		stages = append(stages, stage)
		current = sharedmisc.UnwrapExpression(streamMethodReceiver(current))
	}
	slices.Reverse(stages)
	return current, stages
}

func isStreamFactoryCall(node *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(node)
	if !ast.IsCallExpression(value) {
		return false
	}
	name, _ := coresyntaxast.CalleeName(value, nil)
	return streamFactory.Test(name)
}

func isRequestStream(node *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(node)
	if !ast.IsIdentifier(value) || !requestStreamName.Test(value.Text()) {
		return false
	}
	owner := coresyntaxast.EnclosingFunction(value)
	if owner == nil {
		return false
	}
	return anyNode(tsx.Parameters(owner), func(parameter *ast.Node) bool {
		name, ok := requestsources.ParameterName(parameter)
		return ok && name == value.Text()
	})
}

type streamEvidenceKind string

const (
	streamEvidenceClear streamEvidenceKind = "clear"
	streamEvidenceName  streamEvidenceKind = "name"
)

// 'clear' when the code shows a Node stream, 'name' when only its name suggests one, "" for undefined.
func streamEvidence(node *ast.Node, context *rule.Context) streamEvidenceKind {
	value := sharedmisc.UnwrapExpression(node)
	if isStreamFactoryCall(value) || isRequestStream(value) || isNodeType(value, context) || opensNodeStream(value, context) {
		return streamEvidenceClear
	}
	if ast.IsIdentifier(value) {
		initializer := localInitializer(value, context.Checker)
		if initializer != nil && (isStreamFactoryCall(initializer) || isMethodCall(initializer, pipeMethod)) {
			return streamEvidenceClear
		}
		if holdsAssignedStream(value, context) || isListenerStream(value) {
			return streamEvidenceClear
		}
		if streamName.Test(value.Text()) {
			return streamEvidenceName
		}
	}
	if ast.IsPropertyAccessExpression(value) && streamName.Test(value.Name().Text()) {
		return streamEvidenceName
	}
	return ""
}

// Node's `readable.pipe(destination, { end })` takes an options object as its second argument; any
// other second argument is another operator.
func hasStreamPipeArguments(call *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 || len(arguments) > 2 {
		return false
	}
	if len(arguments) == 1 {
		return true
	}
	return ast.IsObjectLiteralExpression(sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[1])))
}

// The shape of the call is read first: it settles nearly every RxJS pipe without resolving the receiver's type.
func looksLikeOperatorPipe(call *ast.Node, context *rule.Context) bool {
	if !hasStreamPipeArguments(call) {
		return true
	}
	argument := tsx.Arguments(call)[0]
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(argument))
	if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) {
		return true
	}
	// A qualified operator such as Effect.provide(...) composes values even when the receiver is called request.
	if ast.IsCallExpression(value) && !isStreamFactoryCall(value) {
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression()))
		if ast.IsIdentifier(callee) {
			return true
		}
		if origin := importedReference(callee, context.Checker); origin != nil {
			module := origin.moduleName
			if module == "effect" || strings.HasPrefix(module, "effect/") || module == "rxjs" || module == "rxjs/operators" {
				return true
			}
		}
	}
	receiver := streamMethodReceiver(call)
	return observableTypes.Test(typeSymbolName(receiver, context))
}

// Listener registration returns the emitter, but pipe returns the destination.
func streamValue(expression *ast.Node) *ast.Node {
	current := sharedmisc.UnwrapExpression(expression)
	for ast.IsCallExpression(current) {
		if isMethodCall(current, errorListenerMethods) || isMethodCall(current, chainedStreamMethods) {
			current = sharedmisc.UnwrapExpression(streamMethodReceiver(current))
		} else if arguments := tsx.Arguments(current); isMethodCall(current, pipeMethod) && len(arguments) > 0 {
			current = sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
		} else {
			break
		}
	}
	return current
}

// streamKey is equal for two expressions that read the same stream: `this.output` twice, or one variable twice.
type streamKey struct {
	members string
	root    string
	symbol  *ast.Symbol
	// other is a root that is no name, such as the call in `open().on("error", stop).pipe(output)`.
	other *ast.Node
}

func streamKeyOf(stream *ast.Node, typeChecker *checker.Checker) streamKey {
	key := streamKey{}
	for {
		if access, ok := coresyntaxast.MemberAccess(stream); ok {
			key.members += "\x00" + access.Name
			stream = sharedmisc.UnwrapExpression(access.Receiver)
			continue
		}
		switch {
		case ast.IsIdentifier(stream):
			key.root, key.symbol = stream.Text(), typeChecker.GetSymbolAtLocation(stream)
		case stream.Kind == ast.KindThisKeyword:
			key.root = "this"
		default:
			key.other = stream
		}
		return key
	}
}

func isErrorListener(call *ast.Node) bool {
	if !isMethodCall(call, errorListenerMethods) {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 {
		return false
	}
	event := tsx.Unreparse(arguments[0])
	return ast.IsStringLiteralLike(event) && event.Text() == "error"
}

var handledStreamsKey = rule.NewKey[map[*ast.Node]map[streamKey]bool](unitID + ".handledStreams")

func streamHelperName(call *ast.Node, typeChecker *checker.Checker) string {
	name, _ := coresyntaxast.CalleeName(call, nil)
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if !ast.IsIdentifier(callee) && !ast.IsElementAccessExpression(callee) {
		return name
	}
	binding := coresyntaxast.ImportedMember(callee, typeChecker)
	if binding != nil && binding.Exported != nil {
		switch strings.TrimPrefix(binding.Module, "node:") {
		case "stream", "stream/promises":
			return *binding.Exported
		}
	}
	return name
}

// A project function named finished may just check a status. Only count calls
// that run in the wrapper and use its actual stream parameter.
func forwardsStreamCompletion(function *ast.Node, typeChecker *checker.Checker) bool {
	parameters := tsx.Parameters(function)
	if function.BodyData().AsteriskToken != nil || len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
		return false
	}
	stream := typeChecker.GetSymbolAtLocation(parameters[0].Name())
	if stream == nil {
		return false
	}
	forwards := func(node *ast.Node) bool {
		var first *ast.Node
		if isErrorListener(node) {
			first = streamValue(streamMethodReceiver(node))
		} else {
			arguments := tsx.Arguments(node)
			name := streamHelperName(node, typeChecker)
			if len(arguments) == 0 || (!completionHelpers[name] && !waitsForEvent(name, arguments)) {
				return false
			}
			first = sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
		}
		seen := map[*ast.Node]bool{}
		for first != nil && ast.IsIdentifier(first) && !seen[first] {
			if typeChecker.GetSymbolAtLocation(first) == stream {
				return true
			}
			seen[first] = true
			first = sharedmisc.ConstInitializer(first, typeChecker)
		}
		return false
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) && ((!isPromiseExecutor(node) && coresyntaxast.ImmediateInvocation(node) == nil) ||
			node.BodyData().AsteriskToken != nil) {
			return false
		}
		if ast.IsCallExpression(node) {
			if forwards(node) {
				return true
			}
			// Follow one direct call to a local closure, never its call graph.
			if ast.IsIdentifier(node.Expression()) && coresyntaxast.EnclosingFunction(node) == function {
				local := calledFunction(node, typeChecker)
				if local != nil && local.Body() != nil && local.BodyData().AsteriskToken == nil &&
					coresyntaxast.EnclosingFunction(local) == function && visit(local.Body()) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(function.Body())
}

// handledStreams holds the streams that the calls of a function body listen to for errors, apart from the calls in the
// functions inside it. Every pipe of the body asks for the same set, so it is collected once.
func handledStreams(body *ast.Node, typeChecker *checker.Checker) map[streamKey]bool {
	bodies := handledStreamsKey.InChecker(typeChecker, func() map[*ast.Node]map[streamKey]bool {
		return map[*ast.Node]map[streamKey]bool{}
	})
	if known := bodies[body]; known != nil {
		return known
	}
	streams := map[streamKey]bool{}
	bodies[body] = streams
	handled := func(expression *ast.Node) { streams[streamKeyOf(streamValue(expression), typeChecker)] = true }
	checkHandler := func(node *ast.Node) {
		arguments := tsx.Arguments(node)
		if len(arguments) == 0 {
			return
		}
		helper := streamHelperName(node, typeChecker)
		if helper == "finished" {
			function := calledFunction(node, typeChecker)
			if function != nil && function.Body() != nil && ast.GetSourceFileOfNode(function) == ast.GetSourceFileOfNode(node) &&
				!forwardsStreamCompletion(function, typeChecker) {
				return
			}
		}
		if !completionHelpers[helper] {
			if waitsForEvent(helper, arguments) {
				handled(tsx.Unreparse(arguments[0]))
			}
			for _, index := range listenedParameters(node, typeChecker) {
				handled(tsx.Unreparse(arguments[index]))
			}
			if isErrorListener(node) {
				handled(streamMethodReceiver(node))
				if holder := listenerHolder(node); holder != nil {
					handled(holder)
				}
			}
			return
		}
		if helper != "pipeline" && helper != "pump" {
			handled(tsx.Unreparse(arguments[0]))
			return
		}
		for _, argument := range arguments {
			argument = tsx.Unreparse(argument)
			if ast.IsArrayLiteralExpression(argument) {
				for _, element := range argument.Elements() {
					handled(element)
				}
			} else {
				handled(argument)
			}
		}
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) && !isPromiseExecutor(node) {
			return
		}
		if ast.IsCallExpression(node) {
			checkHandler(node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return streams
}

// unheardStreams lists the streams of a pipe chain that nothing listens to for errors, in chain order.
func unheardStreams(call *ast.Node, streams []*ast.Node, typeChecker *checker.Checker) []*ast.Node {
	var alias *ast.Node
	if parent := tsx.Parent(sharedmisc.OutermostExpression(call)); ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()) {
		alias = parent.Name()
	}
	last := streams[len(streams)-1]
	withoutHandled := func(streams []*ast.Node, body *ast.Node) []*ast.Node {
		handled := handledStreams(body, typeChecker)
		aliasHandled := alias != nil && handled[streamKeyOf(alias, typeChecker)]
		var unheard []*ast.Node
		for _, stream := range streams {
			if !handled[streamKeyOf(stream, typeChecker)] && (stream != last || !aliasHandled) {
				unheard = append(unheard, stream)
			}
		}
		return unheard
	}
	unheard := withoutHandled(streams, perfmisc.FunctionBody(call))
	// The pipe may run in a callback of the function that opened the streams and put the listeners on them. A stream
	// reached through this can be another object there.
	for owner := coresyntaxast.EnclosingFunction(call); owner != nil && len(unheard) > 0; owner = coresyntaxast.EnclosingFunction(owner) {
		if slices.ContainsFunc(unheard, readsThis) {
			return unheard
		}
		unheard = withoutHandled(unheard, perfmisc.FunctionBody(owner))
	}
	return unheard
}

// completionReason returns "" where the TS returns undefined.
func completionReason(source *ast.Node, typeChecker *checker.Checker) string {
	if surfacesErrorsThroughCompletion(source, typeChecker) {
		return "The source stream hands back an awaited completion function inside try/catch, so its failures are caught there; destination errors still need a listener."
	}
	return ""
}

var completionPromiseName = jsre.MustCompile(`^(?:complete|completed|completion|done|finished|finalize)$`, "")

// `const { archive, complete } = await build()`: the producer hands back its stream together with a
// completion function, and the code awaits that function inside try/catch right after piping, so
// stream failures surface there.
func surfacesErrorsThroughCompletion(source *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(source)
	if !ast.IsIdentifier(value) {
		return false
	}
	binding := localDeclaration(value, typeChecker)
	if binding == nil || !ast.IsBindingElement(binding) {
		return false
	}
	declaration := tsx.FindAncestor(binding, ast.IsVariableDeclaration)
	if declaration == nil || !ast.IsObjectBindingPattern(declaration.Name()) {
		return false
	}
	var completions []*ast.Node
	for _, element := range declaration.Name().Elements() {
		if ast.IsIdentifier(element.Name()) && completionPromiseName.Test(element.Name().Text()) {
			completions = append(completions, element)
		}
	}
	if len(completions) == 0 {
		return false
	}
	awaitedInTry := false
	perfmisc.ForEachInScope(perfmisc.FunctionBody(value), func(node *ast.Node) {
		if !ast.IsAwaitExpression(node) {
			return
		}
		call := tsx.Unreparse(node.Expression())
		if !ast.IsCallExpression(call) || !ast.IsIdentifier(tsx.Unreparse(call.Expression())) {
			return
		}
		callee := tsx.Unreparse(call.Expression())
		if isInsideTry(node) && slices.Contains(completions, localDeclaration(callee, typeChecker)) {
			awaitedInTry = true
		}
	})
	return awaitedInTry
}

func localDeclaration(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if (!ast.IsVariableDeclaration(declaration) && !ast.IsBindingElement(declaration)) || perfmisc.FunctionBody(declaration) != perfmisc.FunctionBody(identifier) {
		return nil
	}
	return declaration
}

func checkPipe(node *ast.Node, context *rule.Context) {
	if !isMethodCall(node, pipeMethod) {
		return
	}
	// Report the whole chain once, at its outermost `.pipe()`.
	if chainedMethodCall(node, pipeMethod) != nil {
		return
	}
	if looksLikeOperatorPipe(node, context) ||
		sharedmisc.ClassifyExecutionContextOf(context, context.File, context.Program.TS).Runtime == sharedmisc.RuntimeTestFixture {
		return
	}
	source, stages := pipeStages(node)
	if anyNode(stages, func(stage *ast.Node) bool { return stage == nil }) {
		return
	}
	streams := make([]*ast.Node, 1, len(stages)+1)
	streams[0] = streamValue(source)
	for _, stream := range stages {
		streams = append(streams, streamValue(stream))
	}
	evidence := make([]streamEvidenceKind, len(streams))
	hasEvidence := false
	hasClearEvidence := false
	for index, stream := range streams {
		evidence[index] = streamEvidence(stream, context)
		hasEvidence = hasEvidence || evidence[index] != ""
		hasClearEvidence = hasClearEvidence || evidence[index] == streamEvidenceClear
	}
	if !hasEvidence {
		return
	}
	unheard := unheardStreams(node, streams, context.Checker)
	if len(unheard) == 0 {
		return
	}
	reason := "Only the names suggest these are Node streams; skip this if `.pipe()` belongs to another library."
	if hasClearEvidence {
		reason = completionReason(source, context.Checker)
	}
	if reason == "" {
		reason = unreferencedExportReason(node, context)
	}
	var details *rule.Object
	if reason == "" {
		if proof := serverCrashReason(node, streams[len(streams)-1], unheard, context); proof != "" {
			details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", proof)
		}
	}
	context.Report(node, pipeRule, pipeMessage, reason, details)
}

// ---- json-parse-unguarded ----

func isInsideTry(node *ast.Node) bool {
	for child, parent := node, tsx.Parent(node); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) {
			return false
		}
		if ast.IsTryStatement(parent) && parent.AsTryStatement().CatchClause != nil && child == parent.AsTryStatement().TryBlock {
			return true
		}
	}
	return false
}

func isExported(declaration *ast.Node) bool {
	return tsx.HasModifier(declaration, ast.KindExportKeyword)
}

var advanceIterator = jskit.SetOf("next")

func invokesInsideTry(call, helper *ast.Node) bool {
	if !isInsideTry(call) {
		return false
	}
	if helper.AsFunctionDeclaration().AsteriskToken != nil {
		// Creating an iterator doesn't execute the generator. The try must
		// cover the operation that advances it.
		iterator := sharedmisc.OutermostExpression(call)
		parent := tsx.Parent(iterator)
		if ast.IsForOfStatement(parent) && tsx.Unreparse(parent.Expression()) == iterator {
			return true
		}
		call = chainedMethodCall(iterator, advanceIterator)
		if call == nil {
			return false
		}
	}
	// An async helper's rejection reaches the catch only when awaited.
	return !isAsync(helper) || ast.IsAwaitExpression(tsx.Parent(sharedmisc.OutermostExpression(call)))
}

// A private helper whose every call sits inside try/catch in the same file: the parse cannot escape
// unhandled, and the helper is usually the one place that opens the file. A shorthand export or any
// other reference counts as an unguarded caller.
func isGuardedByEveryCaller(node *ast.Node, typeChecker *checker.Checker) bool {
	helper := coresyntaxast.EnclosingFunction(node)
	if helper == nil || !ast.IsFunctionDeclaration(helper) || helper.Name() == nil || isExported(helper) || typeChecker == nil {
		return false
	}
	references := coresyntaxast.ReferencesOf(helper.Name(), ast.GetSourceFileOfNode(node).AsNode(), typeChecker)
	for _, candidate := range references {
		callee := sharedmisc.OutermostExpression(candidate)
		call := tsx.Parent(callee)
		if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != callee || !invokesInsideTry(call, helper) {
			return false
		}
	}
	return len(references) > 0
}

func usesExpress5(context *rule.Context, sourceFile *ast.SourceFile) bool {
	major := asyncasync.ExpressMajor(context.FS(), context.Program.TS, sourceFile.FileName())
	return major != nil && *major >= asyncasync.FIRST_EXPRESS_MAJOR_FORWARDING_REJECTIONS
}

func isAsync(function *ast.Node) bool {
	return tsx.HasModifier(function, ast.KindAsyncKeyword)
}

type jsonParseLookups struct {
	outsideInput perfmisc.OutsideInput
	jsonParseContext
}

var jsonLookups = rule.NewKey[jsonParseLookups](unitID + ".jsonLookups")

func newJSONParseLookups(typeChecker *checker.Checker) jsonParseLookups {
	initializer := func(identifier *ast.Node) *ast.Node { return localInitializer(identifier, typeChecker) }
	return jsonParseLookups{
		outsideInput: perfmisc.CreateJsonInputOrigin(perfmisc.JsonInputScopeLookups{
			LocalInitializer:  initializer,
			EnclosingFunction: coresyntaxast.EnclosingFunction,
		}),
		jsonParseContext: createJsonParseContext(jsonParseHelpers{
			READ_FILE:          perfmisc.READ_FILE,
			STRING_CONVERSIONS: perfmisc.STRING_CONVERSIONS,
			MAX_ALIAS_DEPTH:    perfmisc.MAX_ALIAS_DEPTH,
			PATH_BUILDERS:      perfmisc.PATH_BUILDERS,
			localInitializer:   initializer,
			enclosingFunction:  coresyntaxast.EnclosingFunction,
			isMethodCall:       isMethodCall,
		}),
	}
}

// Array methods call an async callback without awaiting it: `await list.forEach(async ...)` awaits `undefined`
// and `await list.map(async ...)` an array of promises, so the callback's rejection escapes the catch.
var arrayCallbackMethods = map[string]bool{
	"forEach": true, "map": true, "flatMap": true, "filter": true, "some": true, "every": true, "find": true,
	"findIndex": true, "findLast": true, "findLastIndex": true, "reduce": true, "reduceRight": true, "sort": true,
}

func returnsThenable(call *ast.Node, typeChecker *checker.Checker) bool {
	return typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(call), "then") != nil
}

// `items.forEach(cb)` discards the callback's promise; `Bluebird.map(items, cb)` returns one that rejects.
func discardsCallbackPromise(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	return ast.IsPropertyAccessExpression(callee) &&
		arrayCallbackMethods[callee.Name().Text()] &&
		!returnsThenable(call, typeChecker)
}

// `await run(async () => JSON.parse(text))` inside try/catch: the awaited call normally passes the callback's
// rejection on to the catch, though only the callee decides that.
func isCallbackAwaitedInTry(node *ast.Node, typeChecker *checker.Checker) bool {
	callback := coresyntaxast.EnclosingFunction(node)
	if callback == nil {
		return false
	}
	callback = sharedmisc.OutermostExpression(callback)
	call := tsx.Parent(callback)
	if call == nil || !ast.IsCallExpression(call) ||
		!anyNode(tsx.Arguments(call), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == callback }) {
		return false
	}
	if discardsCallbackPromise(call, typeChecker) {
		return false
	}
	awaited := tsx.Parent(sharedmisc.OutermostExpression(call))
	if !ast.IsAwaitExpression(awaited) {
		return false
	}
	return isInsideTry(awaited)
}

func isThrowingSchemaParse(call *ast.Node, argument *ast.Node) bool {
	if !ast.IsCallExpression(call) ||
		!anyNode(tsx.Arguments(call), func(item *ast.Node) bool { return tsx.Unreparse(item) == argument }) {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	name := callee.Name().Text()
	receiver := tsx.Unreparse(callee.Expression())
	return (name == "parse" || name == "parseAsync") &&
		!(ast.IsIdentifier(receiver) && receiver.Text() == "JSON")
}

// `Schema.parse(JSON.parse(text))`, or `const raw = JSON.parse(text); Schema.parse(raw)`: a bad file fails the same
// way whether it is malformed or only invalid, so the parse adds no new failure mode.
func feedsThrowingSchemaParse(node *ast.Node, typeChecker *checker.Checker) bool {
	outer := sharedmisc.OutermostExpression(node)
	if isThrowingSchemaParse(tsx.Parent(outer), outer) {
		return true
	}
	declaration := tsx.Parent(outer)
	if !ast.IsVariableDeclaration(declaration) || tsx.Unreparse(declaration.Initializer()) != outer || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	name := declaration.Name().Text()
	fed := false
	perfmisc.ForEachInScope(perfmisc.FunctionBody(node), func(candidate *ast.Node) {
		if fed || !ast.IsIdentifier(candidate) || candidate.Text() != name || candidate == declaration.Name() {
			return
		}
		argument := sharedmisc.OutermostExpression(candidate)
		fed = isThrowingSchemaParse(tsx.Parent(argument), argument) && localDeclaration(candidate, typeChecker) == declaration
	})
	return fed
}

// parseContext returns "" where the TS returns undefined.
func parseContext(node *ast.Node, kind perfmisc.OutsideInputKind, context *rule.Context, lookups jsonParseContext) string {
	if kind == perfmisc.OutsideInputLocalFile {
		return "This parse reads a file from the project's own folder, not request data, so a malformed file is a deployment fault rather than bad input."
	}
	if lookups.isResponseJsonWrapper(node) {
		return "This `json()` method mirrors `Response.json()`, which throws on malformed bodies by contract; callers are expected to handle it."
	}
	if manifestReason := lookups.localManifestReason(node); manifestReason != "" {
		return manifestReason
	}
	if lookups.isCommandCallback(node) {
		return "This parse runs in a command-line command callback, where failing on a malformed file may be intended."
	}
	if isCallbackAwaitedInTry(node, context.Checker) {
		return "This parse runs in a callback of a call that is awaited inside try/catch, which usually reports its failure there; confirm the callee passes callback errors on."
	}
	if isSignatureCheckedBefore(node, context.Checker) {
		return "The text is checked against a signature or HMAC earlier in this function, so a malformed body can only come from the signer rather than from an arbitrary caller."
	}
	if kind == perfmisc.OutsideInputFile && feedsThrowingSchemaParse(node, context.Checker) {
		return "The parsed file is passed straight to a throwing schema `parse`, so a malformed file fails the same way as an invalid one; check that failing fast is intended."
	}
	if handler := requestsources.EnclosingRequestHandler(node); handler != nil {
		if ast.IsMethodDeclaration(handler) || requestsources.IsFastifyHandler(handler) {
			return "The framework turns this throw into a 500 response, so the process survives; a 400 for bad input is still clearer."
		}
		if usesExpress5(context, context.File) {
			return "Express 5 turns this throw into a 500 response, so the process survives; a 400 for bad input is still clearer."
		}
		if !isAsync(handler) {
			return "Express catches a synchronous throw in a handler and answers 500; a 400 for bad input is still clearer."
		}
		return ""
	}
	owner := coresyntaxast.EnclosingFunction(node)
	if kind == perfmisc.OutsideInputFile && checksModuleEntry(context) {
		return "This module checks whether it is running as a command. Check whether malformed files should stop that command before adding a fallback."
	}
	if kind == perfmisc.OutsideInputFile &&
		owner != nil &&
		ast.IsFunctionDeclaration(owner) &&
		isExported(owner) &&
		sharedmisc.ClassifyExecutionContextOf(context, context.File, context.Program.TS).Runtime == sharedmisc.RuntimeCLITooling {
		return "This exported CLI helper reads a file. Check whether its command callers already translate parse errors before changing its error contract."
	}
	if owner == nil && (kind == perfmisc.OutsideInputFile || kind == perfmisc.OutsideInputEnv) {
		return "This parse runs once at startup, where failing fast on a malformed file or variable may be intended."
	}
	if requestnode.IsToolingSource(context, context.File) {
		return "This parse runs in operator tooling, where failing fast on a malformed file may be intended."
	}
	return ""
}

const envParseReason = "The text comes from an environment variable that the deployment sets, not from a request; failing on a malformed value may be intended."

// Any caller chooses request data, so a malformed body needs no other fault to reach this parse.
func requestParseConfidence() *rule.Object {
	return rule.NewObject().
		Set("confidence", "confirmed").
		Set("confidenceReason", "The parsed text is request data, which any caller chooses, and nothing in this handler catches a malformed value.")
}

func isGlobalJsonParse(node *ast.Node, context *rule.Context) bool {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	member, ok := coresyntaxast.StaticMemberName(callee)
	return ok && member == "parse" &&
		coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression())), "JSON", context.Checker)
}

func checkJsonParse(node *ast.Node, context *rule.Context) {
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 || !isGlobalJsonParse(node, context) {
		return
	}
	if isInsideTry(node) || requestnode.IsTestSource(context.FS(), context.File.FileName()) {
		return
	}
	// Avoid tracing unrelated parses on the proof-only path.
	crash := socketParseCrash(node, context)
	postBody := crash == nil && parsesRawPostBody(node, context)
	if crash == nil && !postBody && context.Scan.ProofOnly(parseRule) {
		return
	}
	lookups := jsonLookups.InProgram(context.Program, func() jsonParseLookups { return newJSONParseLookups(context.Checker) })
	kind := lookups.outsideInput(tsx.Unreparse(arguments[0]), context.Checker, 0, false)
	// A proven socket message is outside input even where the input tracing does not follow it.
	if crash == nil && (kind == "" || isGuardedByEveryCaller(node, context.Checker) ||
		(kind == perfmisc.OutsideInputCall && isSWRFetcher(coresyntaxast.EnclosingFunction(node), context.Checker))) {
		return
	}
	reason := parseContext(node, kind, context, lookups.jsonParseContext)
	if reason == "" && kind == perfmisc.OutsideInputEnv {
		reason = envParseReason
	}
	// Only inside a handler is it proven that no caller wraps the parse in its own try/catch. Decided from
	// that evidence alone; the settings withdraw it while a contextual reason (a framework 500) remains.
	confirmed := kind == perfmisc.OutsideInputRequest && requestsources.EnclosingRequestHandler(node) != nil
	var details *rule.Object
	if postBody && reason == "" {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", ruleproof.RawPostBody)
	} else if confirmed {
		details = requestParseConfidence()
	}
	if crash != nil {
		reason, details = "", crash
	}
	context.Report(node, parseRule, parseMessage, reason, details)
}

func Check(node *ast.Node, context *rule.Context) {
	if ast.IsPrefixUnaryExpression(node) {
		asyncasync.CheckRequestNumber(node, context)
		return
	}
	if !ast.IsCallExpression(node) {
		return
	}
	checkPipe(node, context)
	// A default scan runs the entry for the pipe rule alone.
	if !context.Scan.SkipRules[parseRule] {
		checkJsonParse(node, context)
	}
	if !context.Scan.SkipRules["request-number-unvalidated"] {
		asyncasync.CheckRequestNumber(node, context)
	}
}
