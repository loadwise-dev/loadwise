// Port of lib/performance/request/http-client-timeouts.ts.
// http-call-without-timeout for the clients beside global fetch and axios. DescribeCall stays
// fetch/axios only because sequential-http-in-loop and retry-without-backoff rely on that.
package queryloopsrequest

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"

	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// BindingResolver ports the BindingResolver type: the module binding an identifier was imported or
// required from, nil when it is not one (undefined).
type BindingResolver func(identifier *ast.Node) *model.ModuleBinding

const ruleID = "http-call-without-timeout"

// Node's `timeout` option and 'timeout' event only notify; the request waits until it is destroyed.
const emitOnlyLimit = "timeout"

// Neither library takes a positional options object; the limit is chained or set on the request.
const noOptionsIndex = -1

// setGlobalDispatcher(new Agent({ headersTimeout })) limits every undici call in the process.
var globalDispatcherCall = jsre.MustCompile(`\bsetGlobalDispatcher\s*\(`, "")

const globalDispatcherSetter = "setGlobalDispatcher"

var globalDispatcherByProgram = rule.NewKey[bool]("R-rel-query-loops-request.globalDispatcherByProgram")
var dispatcherDependency = jsre.MustCompile(`[\\/]node_modules[\\/]`, "")

func clientArgument(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index < 0 || index >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[index])
}

func gotCall(call, receiver *ast.Node, isMethod bool) *model.HttpCallDescription {
	// got(options) carries the URL inside its options; got(url, options) and the methods do not.
	first := clientArgument(call, 0)
	optionsIndex := 1
	if !isMethod && clientArgument(call, 1) == nil && first != nil && ast.IsObjectLiteralExpression(sharedmisc.UnwrapExpression(first)) {
		optionsIndex = 0
	}
	return &model.HttpCallDescription{
		Library: model.HttpLibraryGot, Receiver: receiver, OptionsIndex: optionsIndex,
		LimitKeys: []string{"timeout", "signal"}, LimitProperty: "timeout",
	}
}

func undiciCall(receiver *ast.Node, name string) *model.HttpCallDescription {
	// A custom dispatcher may carry its own timeouts.
	limitKeys := []string{"signal", "dispatcher"}
	if name == "request" {
		limitKeys = append(limitKeys, "headersTimeout", "bodyTimeout")
	}
	return &model.HttpCallDescription{
		Library: model.HttpLibraryUndici, Receiver: receiver, OptionsIndex: 1,
		LimitKeys: limitKeys, LimitProperty: "signal",
	}
}

func describeFunction(call, receiver *ast.Node, binding *model.ModuleBinding) *model.HttpCallDescription {
	if binding.Exported == nil {
		return nil
	}
	exported := *binding.Exported
	switch binding.Module {
	case "got":
		// import got from 'got', import { got } from 'got' (v12+) and require('got').
		if exported == "default" || exported == "got" || exported == "*" {
			return gotCall(call, receiver, false)
		}
	case "undici":
		if exported == "fetch" || exported == "request" {
			return undiciCall(receiver, exported)
		}
	case "node-fetch":
		if exported == "default" || exported == "*" {
			// node-fetch v2 also reads its own timeout option.
			return &model.HttpCallDescription{
				Library: model.HttpLibraryNodeFetch, Receiver: receiver, OptionsIndex: 1,
				LimitKeys: []string{"signal", "timeout"}, LimitProperty: "signal",
			}
		}
	case "http", "https":
		if exported == "request" || exported == "get" {
			return nodeHttpCall(receiver)
		}
	}
	return nil
}

func describeMethod(call, receiver *ast.Node, binding *model.ModuleBinding, method string) *model.HttpCallDescription {
	if binding.Exported == nil {
		return nil
	}
	exported := *binding.Exported
	if binding.Module == "got" && (exported == "default" || exported == "got" || exported == "*") {
		switch method {
		case "get", "post", "put", "patch", "delete", "head":
			return gotCall(call, receiver, true)
		}
	}
	if exported != "default" && exported != "*" {
		return nil
	}
	switch binding.Module {
	case "undici":
		if method == "fetch" || method == "request" {
			return undiciCall(receiver, method)
		}
	case "superagent":
		switch method {
		case "get", "post", "put", "patch", "del", "delete", "head", "options":
			return &model.HttpCallDescription{
				Library: model.HttpLibrarySuperagent, Receiver: receiver, OptionsIndex: noOptionsIndex,
				LimitKeys: []string{"timeout"}, LimitProperty: "timeout",
			}
		}
	case "http", "https":
		if method == "request" || method == "get" {
			return nodeHttpCall(receiver)
		}
	}
	return nil
}

func nodeHttpCall(receiver *ast.Node) *model.HttpCallDescription {
	return &model.HttpCallDescription{
		Library: model.HttpLibraryHTTP, Receiver: receiver, OptionsIndex: noOptionsIndex,
		// An agent may set a socket timeout for every request it serves.
		LimitKeys: []string{"timeout", "signal", "agent"}, LimitProperty: "timeout",
	}
}

// ChainedCallsResult is the `{ calls, outer }` object returned by chainedCalls.
type ChainedCallsResult struct {
	Calls []*ast.Node
	Outer *ast.Node
}

// DescribeTimeoutCall identifies the client from the import its callee or receiver comes from.
func DescribeTimeoutCall(call *ast.Node, resolve BindingResolver) *model.HttpCallDescription {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if ast.IsIdentifier(callee) {
		if binding := resolve(callee); binding != nil {
			return describeFunction(call, callee, binding)
		}
		return nil
	}
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return nil
	}
	receiver := sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression()))
	method, known := coresyntaxast.StaticMemberName(callee)
	if !ast.IsIdentifier(receiver) || !known {
		return nil
	}
	if binding := resolve(receiver); binding != nil {
		return describeMethod(call, receiver, binding, method)
	}
	return nil
}

// The module of a top-level require('module') initializer.
func requiredModule(initializer *ast.Node) string {
	value := sharedmisc.UnwrapExpression(initializer)
	if value == nil || !ast.IsCallExpression(value) {
		return ""
	}
	callee := tsx.Unreparse(value.Expression())
	if !ast.IsIdentifier(callee) || callee.Text() != "require" || len(tsx.Arguments(value)) != 1 {
		return ""
	}
	specifier := clientArgument(value, 0)
	if !ast.IsStringLiteralLike(specifier) {
		return ""
	}
	return securitybindings.ModuleName(specifier.Text())
}

// const http = require('http') or const { request } = require('undici').
func requiredBinding(statement *ast.Node, name string) *model.ModuleBinding {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		module := requiredModule(tsx.Unreparse(declaration.Initializer()))
		if module == "" {
			continue
		}
		if ast.IsIdentifier(declaration.Name()) && declaration.Name().Text() == name {
			return &model.ModuleBinding{Module: module, Exported: new("*")}
		}
		if !ast.IsObjectBindingPattern(declaration.Name()) {
			continue
		}
		for _, element := range declaration.Name().Elements() {
			if !ast.IsIdentifier(element.Name()) || element.Name().Text() != name {
				continue
			}
			if exported := element.PropertyNameOrName(); ast.IsIdentifier(exported) {
				return &model.ModuleBinding{Module: module, Exported: new(exported.Text())}
			}
			break
		}
	}
	return nil
}

// The import or require an identifier names in its own file, read from syntax for fix builders that
// have no checker. The checker has already resolved the binding for the finding.
func importedBindingInFile(identifier *ast.Node) *model.ModuleBinding {
	for _, statement := range tsx.Statements(ast.GetSourceFileOfNode(identifier).AsNode()) {
		if required := requiredBinding(statement, identifier.Text()); required != nil {
			return required
		}
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.ModuleSpecifier()) {
			continue
		}
		module := securitybindings.ModuleName(statement.ModuleSpecifier().Text())
		clause := statement.ImportClause()
		if clause == nil {
			continue
		}
		if clause.Name() != nil && clause.Name().Text() == identifier.Text() {
			return &model.ModuleBinding{Module: module, Exported: new("default")}
		}
		bindings := clause.AsImportClause().NamedBindings
		if bindings == nil {
			continue
		}
		if ast.IsNamespaceImport(bindings) && bindings.Name().Text() == identifier.Text() {
			return &model.ModuleBinding{Module: module, Exported: new("*")}
		}
		if !ast.IsNamedImports(bindings) {
			continue
		}
		for _, element := range bindings.AsNamedImports().Elements.Nodes {
			if element.Name().Text() == identifier.Text() {
				return &model.ModuleBinding{Module: module, Exported: new(element.PropertyNameOrName().Text())}
			}
		}
	}
	return nil
}

func isUrlArgument(argument *ast.Node, typeChecker *checker.Checker) bool {
	if argument == nil {
		return false
	}
	if isUrlSyntax(argument) {
		return true
	}
	argumentType := typeChecker.GetTypeAtLocation(argument)
	return argumentType.Flags()&checker.TypeFlagsStringLike != 0 || argumentType.Symbol() != nil && argumentType.Symbol().Name == "URL"
}

// True when the options are known to lack every limit key.
func lacksLimit(options *ast.Node, limitKeys []string, typeChecker *checker.Checker) bool {
	literal := sharedmisc.UnwrapExpression(options)
	if ast.IsIdentifier(literal) {
		literal = UnchangedOptionsLiteral(literal, limitKeys, typeChecker)
	}
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return false
	}
	for _, key := range limitKeys {
		if set, known := coresyntaxast.IsEffectivelySet(literal, key, typeChecker); !known || set {
			return false
		}
	}
	return true
}

// A real setGlobalDispatcher(...) call, not a mention in a comment or string.
func callsGlobalDispatcher(file *ast.SourceFile) bool {
	if !globalDispatcherCall.Test(file.Text()) {
		return false
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			callee := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
			if ast.IsIdentifier(callee) && callee.Text() == globalDispatcherSetter ||
				ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == globalDispatcherSetter {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(file.AsNode())
}

func setsGlobalDispatcher(program *rule.Program, sourceFile *ast.SourceFile) bool {
	if program.TS == nil {
		return callsGlobalDispatcher(sourceFile)
	}
	return globalDispatcherByProgram.InProgram(program, func() bool {
		for _, file := range program.TS.GetSourceFiles() {
			if !file.IsDeclarationFile && !dispatcherDependency.Test(file.FileName()) && callsGlobalDispatcher(file) {
				return true
			}
		}
		return false
	})
}

func optionsLackLimit(call *ast.Node, target *model.HttpCallDescription, context *rule.Context) bool {
	if target.OptionsIndex > 0 && !isUrlArgument(clientArgument(call, 0), context.Checker) {
		return false
	}
	if target.Library == model.HttpLibraryUndici && setsGlobalDispatcher(context.Program, ast.GetSourceFileOfNode(call)) {
		return false
	}
	options := clientArgument(call, target.OptionsIndex)
	return options == nil || lacksLimit(options, target.LimitKeys, context.Checker)
}

// Outermost ports outermost.
func Outermost(node *ast.Node) *ast.Node {
	for parent := tsx.Parent(node); parent != nil && ast.IsParenthesizedExpression(parent); parent = tsx.Parent(node) {
		node = parent
	}
	return node
}

// ChainedCalls returns the calls chained on a result, such as .set(k, v) and .timeout(ms), and the outermost of them.
func ChainedCalls(call *ast.Node) ChainedCallsResult {
	var calls []*ast.Node
	outer := Outermost(call)
	for {
		access := tsx.Parent(outer)
		if access == nil || !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != outer {
			break
		}
		next := tsx.Parent(access)
		if next == nil || !ast.IsCallExpression(next) || tsx.Unreparse(next.Expression()) != access {
			break
		}
		calls = append(calls, next)
		outer = Outermost(next)
	}
	return ChainedCallsResult{Calls: calls, Outer: outer}
}

// ChainedName ports chainedName.
func ChainedName(call *ast.Node) string {
	if callee := tsx.Unreparse(call.Expression()); ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text()
	}
	return ""
}

// Only a chain that is awaited or consumed here sends without a chance to add .timeout() later.
func superagentLacksLimit(call *ast.Node) bool {
	chain := ChainedCalls(call)
	consumed := false
	for _, member := range chain.Calls {
		switch ChainedName(member) {
		case "timeout":
			return false
		case "then", "catch", "end":
			consumed = true
		}
	}
	return consumed || ast.IsAwaitExpression(tsx.Parent(chain.Outer))
}

// A timeout callback that calls destroy() or abort() ends the request. A named callback is declared
// elsewhere, so it is trusted to do so.
func abortsRequest(callback *ast.Node) bool {
	handler := sharedmisc.UnwrapExpression(callback)
	if handler == nil {
		return false
	}
	if !ast.IsArrowFunction(handler) && !ast.IsFunctionExpression(handler) {
		return true
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			if name := ChainedName(node); name == "destroy" || name == "abort" {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(tsx.Unreparse(handler.Body()))
}

func isTimeoutCall(call *ast.Node) bool {
	name := ChainedName(call)
	event, callback := clientArgument(call, 0), clientArgument(call, 1)
	if name == "setTimeout" {
		return abortsRequest(callback)
	}
	return (name == "on" || name == "once") && event != nil && ast.IsStringLiteralLike(event) &&
		event.Text() == emitOnlyLimit && abortsRequest(callback)
}

// req.setTimeout(ms, () => req.destroy()) or a 'timeout' listener that aborts the request, chained or through a const.
func requestSetsTimeout(call *ast.Node, typeChecker *checker.Checker) bool {
	chain := ChainedCalls(call)
	if slices.ContainsFunc(chain.Calls, isTimeoutCall) {
		return true
	}
	holder := tsx.Parent(chain.Outer)
	if ast.IsExpressionStatement(holder) {
		return false
	}
	if !ast.IsVariableDeclaration(holder) || tsx.Unreparse(holder.Initializer()) != chain.Outer ||
		!ast.IsIdentifier(holder.Name()) || tsx.Parent(holder).Flags&ast.NodeFlagsConst == 0 {
		return true
	}
	// A request handed elsewhere may get its timeout there.
	return slices.ContainsFunc(requestnode.BindingUses(holder, typeChecker), func(use *ast.Node) bool {
		access := tsx.Parent(use)
		if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != use {
			return true
		}
		member := tsx.Parent(access)
		if !ast.IsCallExpression(member) || tsx.Unreparse(member.Expression()) != access {
			return true
		}
		return isTimeoutCall(member) || slices.ContainsFunc(ChainedCalls(member).Calls, isTimeoutCall)
	})
}

// request(url[, options][, callback]) or request(options[, callback]).
func nodeHttpLacksLimit(call *ast.Node, target *model.HttpCallDescription, typeChecker *checker.Checker) bool {
	first, second := clientArgument(call, 0), clientArgument(call, 1)
	secondValue := sharedmisc.UnwrapExpression(second)
	isCallback := secondValue != nil && (ast.IsArrowFunction(secondValue) || ast.IsFunctionExpression(secondValue))
	options := first
	if isUrlArgument(first, typeChecker) {
		options = second
		if isCallback {
			options = nil
		}
	}
	var limitKeys []string
	for _, key := range target.LimitKeys {
		if key != emitOnlyLimit {
			limitKeys = append(limitKeys, key)
		}
	}
	if options != nil && !lacksLimit(options, limitKeys, typeChecker) {
		return false
	}
	return !requestSetsTimeout(call, typeChecker)
}

func lacksLimitFor(call *ast.Node, target *model.HttpCallDescription, context *rule.Context) bool {
	if target.Library == model.HttpLibrarySuperagent {
		return superagentLacksLimit(call)
	}
	if target.Library == model.HttpLibraryHTTP {
		return nodeHttpLacksLimit(call, target, context.Checker)
	}
	return optionsLackLimit(call, target, context)
}

func message(target *model.HttpCallDescription) string {
	const consequence = "so a slow or hung upstream holds this request (and its socket), and a few stuck calls can exhaust the server."
	switch target.Library {
	case model.HttpLibraryGot:
		return "`got` call has no timeout (got waits indefinitely by default), " + consequence + " " +
			"Pass `timeout: { request: 10_000 }` (pick a limit that fits this API) or set it once with `got.extend({ timeout })`. Skip it only for long-lived streams."
	case model.HttpLibraryUndici:
		return "`undici` call has no overall timeout (undici waits up to 5 minutes for response headers and again between body chunks), " + consequence + " " +
			"Pass `signal: AbortSignal.timeout(10_000)` (pick a limit that fits this API) and handle the resulting `TimeoutError`, or set the limits once with `setGlobalDispatcher(new Agent({ headersTimeout, bodyTimeout }))`."
	case model.HttpLibraryNodeFetch:
		return "`node-fetch` call has no timeout (node-fetch waits indefinitely by default), " + consequence + " " +
			"Pass `signal: AbortSignal.timeout(10_000)` (pick a limit that fits this API) and handle the resulting abort error. Skip it only for streams that are meant to stay open."
	case model.HttpLibrarySuperagent:
		return "`superagent` request has no `.timeout()` (superagent waits indefinitely by default), " + consequence + " " +
			"Chain `.timeout(10_000)` before sending (pick a limit that fits this API), or `.timeout({ response, deadline })` for separate limits."
	default:
		return "Node `http`/`https` request has no timeout (Node waits indefinitely by default, and the `timeout` option only emits an event), " + consequence + " " +
			"Call `req.setTimeout(10_000, () => req.destroy(new Error('Request timed out')))` (pick a limit that fits this API) so the request is aborted, not only notified."
	}
}

// Check ports check of http-client-timeouts.ts. node is a CallExpression.
func Check(node *ast.Node, context *rule.Context) {
	target := DescribeTimeoutCall(node, func(identifier *ast.Node) *model.ModuleBinding {
		return coresyntaxast.ResolveImportedBinding(identifier, context.Checker, nil)
	})
	if target == nil || len(tsx.Arguments(node)) == 0 || slices.ContainsFunc(tsx.Arguments(node), ast.IsSpreadElement) {
		return
	}
	sourceFile := ast.GetSourceFileOfNode(node)
	if isClientFile(sourceFile, context) {
		return
	}
	if sharedmisc.ClassifyExecutionContextOf(context, sourceFile, context.Program.TS).Runtime == sharedmisc.RuntimeBrowser {
		return
	}
	if !lacksLimitFor(node, target, context) {
		return
	}
	evidence := timeoutEvidence{raced: isRacedAgainstTimer(node, context.Checker)}
	context.Report(node, ruleID, message(target), contextualReason(node, evidence, context), nil)
}
