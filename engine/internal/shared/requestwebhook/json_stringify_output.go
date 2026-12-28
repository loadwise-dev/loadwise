package requestwebhook

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var mappingMethods = map[string]bool{"map": true, "flatMap": true}
var outputMethods = map[string]bool{"push": true, "write": true}

// `redis.set(key, line)`, `queue.add(name, line)` or `storage.setItem(key, line)`: a store or queue keeps
// each item's own string.
var storeMethods = map[string]bool{
	"set":     true,
	"setItem": true,
	"hset":    true,
	"add":     true,
	"publish": true,
	"send":    true,
	"emit":    true,
	"lpush":   true,
	"rpush":   true,
	"xadd":    true,
	"put":     true,
}

// What a project `write()` or `push()` helper may hand its line to: a stream, array, file or response.
var helperOutputCalls = map[string]bool{
	"push":           true,
	"write":          true,
	"appendFile":     true,
	"appendFileSync": true,
	"end":            true,
	"enqueue":        true,
	"send":           true,
	"writeFile":      true,
	"writeFileSync":  true,
	"writeSync":      true,
}

// The whole string expression that `node` is concatenated or interpolated into.
func EnclosingText(node *ast.Node) *ast.Node {
	value := node
	for parent := tsx.Parent(value); ; value, parent = parent, tsx.Parent(parent) {
		if ast.IsParenthesizedExpression(parent) || ast.IsTemplateSpan(parent) || ast.IsTemplateExpression(parent) {
			continue
		}
		if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
			continue
		}
		return value
	}
}

var consoleOutputMethods = map[string]bool{"debug": true, "error": true, "info": true, "log": true, "warn": true}
var loggerOutputMethods = map[string]bool{"debug": true, "error": true, "info": true, "log": true, "warn": true, "fatal": true, "trace": true}
var loggerReceiverPattern = jsre.MustCompile(`^(?:logger|log)$`, "i")

func isConsoleOutput(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	return ast.IsPropertyAccessExpression(callee) &&
		consoleOutputMethods[callee.Name().Text()] &&
		requestsql.IsGlobalMethodCall(call, "console", callee.Name().Text(), typeChecker)
}

func isLoggerOutput(callee *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(callee) || !loggerOutputMethods[callee.Name().Text()] {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(callee.Expression())
	name := ""
	hasName := false
	if ast.IsIdentifier(receiver) {
		name, hasName = receiver.Text(), true
	} else if ast.IsPropertyAccessExpression(receiver) {
		name, hasName = receiver.Name().Text(), true
	}
	return hasName && (loggerReceiverPattern.Test(name) || strings.HasSuffix(name, "Logger"))
}

// isArgumentOf is `call.arguments.some((argument) => argument === value)` through the JSDoc casts typescript-go adds.
func isArgumentOf(call *ast.Node, value *ast.Node) bool {
	for _, argument := range tsx.Arguments(call) {
		if tsx.Unreparse(argument) == value {
			return true
		}
	}
	return false
}

// The call that receives `value` as an argument, and its callee; ok is false where the TypeScript returns undefined.
func receivingCall(value *ast.Node, allowWrappedCallee bool) (call *ast.Node, callee *ast.Node, ok bool) {
	call = tsx.Parent(value)
	if !ast.IsCallExpression(call) || !isArgumentOf(call, value) {
		return nil, nil, false
	}
	if allowWrappedCallee {
		return call, sharedmisc.UnwrapExpression(call.Expression()), true
	}
	return call, tsx.Unreparse(call.Expression()), true
}

// `stream.write(line)`, `chunks.push(line)`, `redis.set(key, line)` or `console.log(line)`.
func isMethodOutput(call *ast.Node, callee *ast.Node, typeChecker *checker.Checker) bool {
	return ast.IsPropertyAccessExpression(callee) &&
		(outputMethods[callee.Name().Text()] || storeMethods[callee.Name().Text()] || isConsoleOutput(call, typeChecker))
}

// A function this file or project declares, such as `function write(line) {}` or `const push = (row) => {}`. Returns nil
// where the TypeScript returns undefined.
func projectHelper(callee *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(callee)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	// An overloaded function lists its body-less signatures before the implementation.
	var declaration *ast.Node
	if symbol != nil {
		for _, candidate := range symbol.Declarations {
			if !ast.IsFunctionDeclaration(candidate) || candidate.Body() != nil {
				declaration = candidate
				break
			}
		}
	}
	if declaration == nil || ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return nil
	}
	if ast.IsFunctionDeclaration(declaration) {
		return declaration
	}
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
	if ast.IsArrowFunction(initializer) || ast.IsFunctionExpression(initializer) {
		return initializer
	}
	return nil
}

// `fs.appendFileSync(file, line)`, `appendFileSync(file, line)` or `console.log(line)` inside a helper.
func isHelperOutput(call *ast.Node, callee *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(callee) {
		return helperOutputCalls[callee.Text()]
	}
	return ast.IsPropertyAccessExpression(callee) &&
		(helperOutputCalls[callee.Name().Text()] || isConsoleOutput(call, typeChecker))
}

// isRealParameter is the negation of the `!ts.isIdentifier(name) || name.text !== 'this'` filters.
func isRealParameter(parameter *ast.Node) bool {
	name := parameter.Name()
	return !ast.IsIdentifier(name) || name.Text() != "this"
}

// The helper hands its first parameter straight to a stream, array, file, response or console call.
func forwardsToOutput(helper *ast.Node, typeChecker *checker.Checker) bool {
	// A `this: Type` parameter only types the receiver; the line is the first real parameter.
	var parameter *ast.Node
	for _, candidate := range tsx.Parameters(helper) {
		if isRealParameter(candidate) {
			parameter = candidate.Name()
			break
		}
	}
	if parameter == nil || !ast.IsIdentifier(parameter) || helper.Body() == nil {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(parameter)
	// An explicit stack keeps operator chains thousands deep off the call stack.
	pending := []*ast.Node{helper.Body()}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if ast.IsIdentifier(node) && node.Text() == parameter.Text() && requestsql.ValueSymbol(node, typeChecker) == symbol {
			if call, callee, ok := receivingCall(outermostTypeWrapper(EnclosingText(outermostTypeWrapper(node))), true); ok &&
				isHelperOutput(call, callee, typeChecker) {
				return true
			}
			continue
		}
		tsx.ForEachChild(node, func(child *ast.Node) {
			pending = append(pending, child)
		})
	}
	return false
}

// A bare `write(line)` is a sink when it is injected, such as a stream writer passed in by the caller, or
// comes from a library. A project helper counts only when it forwards the line to a real output method,
// because one that collects or compares its argument leaves the repeated serialization in the loop.
func isBareOutput(callee *ast.Node, typeChecker *checker.Checker) bool {
	if !outputMethods[callee.Text()] {
		return false
	}
	helper := projectHelper(callee, typeChecker)
	return helper == nil || forwardsToOutput(helper, typeChecker)
}

// isOutputArgument: allowWrappedCallee defaults to false in the TypeScript.
func isOutputArgument(value *ast.Node, typeChecker *checker.Checker, allowWrappedCallee bool) bool {
	call, callee, ok := receivingCall(value, allowWrappedCallee)
	if !ok {
		return false
	}
	if ast.IsIdentifier(callee) {
		return isBareOutput(callee, typeChecker)
	}
	return isMethodOutput(call, callee, typeChecker)
}

var queryParameterMethods = map[string]bool{"query": true, "execute": true}
var graphqlClientPackages = []string{"@urql/core", "urql"}
var graphqlClientTypes = []string{"Client"}

const maxGraphqlWrapperHops = 2
const maxGraphqlWrapperSpan = 4096

// `manager.query(sql, [row.line, JSON.stringify(outcome)])`: the value is one bound parameter of this
// row's statement, so it cannot be serialized once for the whole loop.
func outermostTypeWrapper(node *ast.Node) *ast.Node {
	outer := node
	for {
		parent := tsx.Parent(outer)
		if !(ast.IsParenthesizedExpression(parent) ||
			ast.IsAsExpression(parent) ||
			ast.IsSatisfiesExpression(parent) ||
			ast.IsTypeAssertion(parent) ||
			ast.IsNonNullExpression(parent)) {
			return outer
		}
		outer = parent
	}
}

func isQueryParameter(value *ast.Node) bool {
	parameters := tsx.Parent(outermostTypeWrapper(value))
	if !ast.IsArrayLiteralExpression(parameters) {
		return false
	}
	argument := outermostTypeWrapper(parameters)
	query := tsx.Parent(argument)
	return ast.IsCallExpression(query) &&
		isArgumentOf(query, argument) &&
		ast.IsPropertyAccessExpression(tsx.Unreparse(query.Expression())) &&
		queryParameterMethods[tsx.Unreparse(query.Expression()).Name().Text()]
}

// A `const` whose only use is being pushed or written. Any other use makes the string reusable.
// allowWrappedCallee defaults to false in the TypeScript.
func isSavedForOutput(declaration *ast.Node, typeChecker *checker.Checker, allowWrappedCallee bool) bool {
	name, list := declaration.Name(), tsx.Parent(declaration)
	if !ast.IsIdentifier(name) || !coresyntaxast.HasBitMask(list.Flags, ast.NodeFlagsBlockScoped, ast.NodeFlagsConst) {
		return false
	}
	statement := tsx.Parent(list)
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil {
		return false
	}
	// The name alone also matches shadowing bindings, so each candidate is resolved.
	candidates, _ := sharedmisc.IdentifiersByName(tsx.Parent(statement)).Get(name.Text())
	references := []*ast.Node{}
	for _, candidate := range candidates {
		if candidate != name && requestsql.ValueSymbol(candidate, typeChecker) == symbol {
			references = append(references, candidate)
		}
	}
	return len(references) == 1 && isOutputArgument(EnclosingText(references[0]), typeChecker, allowWrappedCallee)
}

// Follow a serialized field through its enclosing value, such as a record built for each item.
func enclosingOutputValue(node *ast.Node) *ast.Node {
	value := EnclosingText(node)
	for parent := tsx.Parent(value); parent != nil; value, parent = parent, tsx.Parent(parent) {
		if ast.IsParenthesizedExpression(parent) ||
			ast.IsPropertyAssignment(parent) ||
			ast.IsObjectLiteralExpression(parent) ||
			ast.IsArrayLiteralExpression(parent) ||
			ast.IsAsExpression(parent) ||
			ast.IsSatisfiesExpression(parent) ||
			ast.IsTypeAssertion(parent) ||
			ast.IsNonNullExpression(parent) ||
			(ast.IsConditionalExpression(parent) &&
				(tsx.Unreparse(parent.AsConditionalExpression().WhenTrue) == value ||
					tsx.Unreparse(parent.AsConditionalExpression().WhenFalse) == value)) {
			continue
		}
		return value
	}
	return value
}

func isFetchBody(value *ast.Node, typeChecker *checker.Checker) bool {
	body := outermostTypeWrapper(value)
	property := tsx.Parent(body)
	if !ast.IsPropertyAssignment(property) ||
		tsx.Unreparse(property.Initializer()) != body ||
		!ast.IsObjectLiteralExpression(tsx.Parent(property)) {
		return false
	}
	options := outermostTypeWrapper(tsx.Parent(property))
	send := tsx.Parent(options)
	if !ast.IsCallExpression(send) {
		return false
	}
	arguments := tsx.Arguments(send)
	if len(arguments) < 2 || tsx.Unreparse(arguments[1]) != options {
		return false
	}
	if !coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(send.Expression()), "fetch", typeChecker) {
		return false
	}
	effective, _ := coresyntaxast.EffectiveProperty(tsx.Parent(property), "body", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	return effective == property
}

func isGraphqlClient(receiver *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(receiver)
	valueType := typeChecker.GetTypeAtLocation(value)
	if perfanalysis.TypeFromPackage(valueType, graphqlClientPackages, graphqlClientTypes) {
		return true
	}
	// A source-only workspace can still resolve both imports when the package types are absent.
	if valueType.Flags()&checker.TypeFlagsAny == 0 || !ast.IsPropertyAccessExpression(value) || value.Name().Text() != "value" {
		return false
	}
	ref := sharedmisc.UnwrapExpression(value.Expression())
	if !ast.IsIdentifier(ref) {
		return false
	}
	var declaration *ast.Node
	if symbol := requestsql.ValueSymbol(ref, typeChecker); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return false
	}
	factory := coresyntaxast.ResolveImportedBinding(sharedmisc.UnwrapExpression(initializer.Expression()), typeChecker, nil)
	var clientType *ast.Node
	if typeArguments := initializer.TypeArguments(); len(typeArguments) > 0 {
		clientType = typeArguments[0]
	}
	if factory == nil || factory.Module != "vue" || factory.Exported == nil || *factory.Exported != "ref" ||
		clientType == nil || !ast.IsTypeReferenceNode(clientType) {
		return false
	}
	client := coresyntaxast.ResolveImportedBinding(clientType.AsTypeReferenceNode().TypeName, typeChecker, nil)
	if client == nil || client.Exported == nil || *client.Exported != "Client" {
		return false
	}
	for _, packageName := range graphqlClientPackages {
		if packageName == client.Module {
			return true
		}
	}
	return false
}

// Only follow properties that survive in the output object. A later duplicate or spread can replace a field.
func enclosingGraphqlValue(node *ast.Node) *ast.Node {
	value := outermostTypeWrapper(node)
	for {
		property := tsx.Parent(value)
		isField := (ast.IsPropertyAssignment(property) && tsx.Unreparse(property.Initializer()) == value) ||
			(ast.IsShorthandPropertyAssignment(property) && property.Name() == value)
		if !isField || !ast.IsObjectLiteralExpression(tsx.Parent(property)) {
			return value
		}
		name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !ok {
			return value
		}
		if effective, _ := coresyntaxast.EffectiveProperty(tsx.Parent(property), name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0); effective != property {
			return value
		}
		value = outermostTypeWrapper(tsx.Parent(property))
	}
}

type graphqlOutputPath struct {
	hops        int
	inField     bool
	invokedTask bool
	helper      *ast.Node
}

var initialGraphqlOutputPath = graphqlOutputPath{hops: 0, inField: false, invokedTask: false}

func returnedFrom(value *ast.Node, helper *ast.Node) bool {
	if helper == nil {
		return false
	}
	if helper.Body() == value {
		return true
	}
	parent := tsx.Parent(value)
	return ast.IsReturnStatement(parent) &&
		tsx.Unreparse(parent.Expression()) == value &&
		tsx.FindAncestor(parent, ast.IsFunctionLike) == helper
}

func taskStage(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	binding := coresyntaxast.ImportedMember(node.Expression(), typeChecker)
	return binding != nil && binding.Module == "fp-ts/TaskEither" && binding.Exported != nil &&
		(*binding.Exported == "chainEitherK" || *binding.Exported == "match")
}

func taskIsInvoked(value *ast.Node, state graphqlOutputPath, typeChecker *checker.Checker) bool {
	result := outermostTypeWrapper(value)
	pipe := tsx.Parent(result)
	if pipesTaskStages(pipe, result, typeChecker) {
		result = outermostTypeWrapper(pipe)
	}
	resultParent := tsx.Parent(result)
	return (ast.IsCallExpression(resultParent) && tsx.Unreparse(resultParent.Expression()) == result) ||
		(state.invokedTask && returnedFrom(result, state.helper))
}

// pipesTaskStages reports whether pipe is an fp-ts `pipe` of the task through task stages only, so it is still a task.
func pipesTaskStages(pipe *ast.Node, task *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(pipe) {
		return false
	}
	arguments := tsx.Arguments(pipe)
	if len(arguments) == 0 || tsx.Unreparse(arguments[0]) != task {
		return false
	}
	binding := coresyntaxast.ImportedMember(pipe.Expression(), typeChecker)
	if binding == nil || binding.Module != "fp-ts/function" || binding.Exported == nil || *binding.Exported != "pipe" {
		return false
	}
	for _, stage := range arguments[1:] {
		if !taskStage(stage, typeChecker) {
			return false
		}
	}
	return true
}

func helperReferenceRuns(reference *ast.Node, state graphqlOutputPath, typeChecker *checker.Checker) bool {
	callback := tsx.FindAncestor(reference, ast.IsFunctionLike)
	if callback == state.helper {
		return true
	}
	if callback == nil || (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) {
		return false
	}
	value := outermostTypeWrapper(callback)
	if tsx.FindAncestor(tsx.Parent(value), ast.IsFunctionLike) != state.helper {
		return false
	}
	if taskIsInvoked(value, state, typeChecker) {
		return true
	}
	wrapper := tsx.Parent(value)
	if !ast.IsCallExpression(wrapper) {
		return false
	}
	wrapperArguments := tsx.Arguments(wrapper)
	if len(wrapperArguments) == 0 || tsx.Unreparse(wrapperArguments[0]) != value {
		return false
	}
	binding := coresyntaxast.ImportedMember(wrapper.Expression(), typeChecker)
	return binding != nil && binding.Module == "fp-ts/TaskEither" && binding.Exported != nil &&
		*binding.Exported == "tryCatch" && taskIsInvoked(wrapper, state, typeChecker)
}

func isConsumedGraphqlResult(call *ast.Node) bool {
	result := outermostTypeWrapper(call)
	method := tsx.Parent(result)
	if !ast.IsPropertyAccessExpression(method) || tsx.Unreparse(method.Expression()) != result {
		return false
	}
	methodName := method.Name().Text()
	if methodName != "toPromise" && methodName != "subscribe" {
		return false
	}
	methodParent := tsx.Parent(method)
	return ast.IsCallExpression(methodParent) && tsx.Unreparse(methodParent.Expression()) == method
}

func isGraphqlVariablesOutput(value *ast.Node, typeChecker *checker.Checker, state graphqlOutputPath) bool {
	field := outermostTypeWrapper(value)
	input := enclosingGraphqlValue(value)
	inField := state.inField || input != field
	call, callee, ok := receivingCall(input, true)
	if !ok {
		return false
	}
	arguments := tsx.Arguments(call)
	argumentIndex := -1
	for index, argument := range arguments {
		if tsx.Unreparse(argument) == input {
			argumentIndex = index
			break
		}
	}
	for _, argument := range arguments[:argumentIndex] {
		if ast.IsSpreadElement(argument) {
			return false
		}
	}
	if ast.IsPropertyAccessExpression(callee) {
		methodName := callee.Name().Text()
		return argumentIndex == 1 &&
			inField &&
			(methodName == "mutation" || methodName == "query") &&
			isGraphqlClient(callee.Expression(), typeChecker) &&
			isConsumedGraphqlResult(call)
	}
	if state.hops == maxGraphqlWrapperHops || !ast.IsIdentifier(callee) {
		return false
	}
	helper := projectHelper(callee, typeChecker)
	if helper == nil || helper.Body() == nil || bodySpan(helper.Body()) > maxGraphqlWrapperSpan {
		return false
	}
	realParameters := []*ast.Node{}
	for _, candidate := range tsx.Parameters(helper) {
		if isRealParameter(candidate) {
			realParameters = append(realParameters, candidate)
		}
	}
	if argumentIndex < 0 || argumentIndex >= len(realParameters) {
		return false
	}
	parameter := realParameters[argumentIndex]
	if parameter.AsParameterDeclaration().DotDotDotToken != nil || !ast.IsIdentifier(parameter.Name()) {
		return false
	}
	binding := requestsql.ValueSymbol(parameter.Name(), typeChecker)
	if binding == nil {
		return false
	}
	candidates, _ := sharedmisc.IdentifiersByName(helper.Body()).Get(parameter.Name().Text())
	references := []*ast.Node{}
	for _, reference := range candidates {
		if requestsql.ValueSymbol(reference, typeChecker) == binding {
			references = append(references, reference)
		}
	}
	if len(references) != 1 {
		return false
	}
	next := graphqlOutputPath{hops: state.hops + 1, inField: inField, helper: helper, invokedTask: taskIsInvoked(call, state, typeChecker)}
	return helperReferenceRuns(references[0], next, typeChecker) && isGraphqlVariablesOutput(references[0], typeChecker, next)
}

// bodySpan is `body.end - body.pos` in UTF-16 units.
func bodySpan(body *ast.Node) int {
	text := ast.GetSourceFileOfNode(body).Text()
	return tsx.UTF16Offset(text, body.End()) - tsx.UTF16Offset(text, body.Pos())
}

// ConsoleDiagnosticCall returns nil where the TypeScript returns undefined.
func ConsoleDiagnosticCall(call *ast.Node, checkerAdapter *checker.Checker) *ast.Node {
	argument := enclosingOutputValue(call)
	diagnostic := tsx.Parent(argument)
	if !ast.IsCallExpression(diagnostic) || !isArgumentOf(diagnostic, argument) {
		return nil
	}
	if isConsoleOutput(diagnostic, checkerAdapter) || isLoggerOutput(sharedmisc.UnwrapExpression(diagnostic.Expression())) {
		return diagnostic
	}
	return nil
}

func isRecordOutputRead(reference *ast.Node, typeChecker *checker.Checker) bool {
	output := enclosingOutputValue(reference)
	if isOutputArgument(output, typeChecker, true) {
		return true
	}
	parent := tsx.Parent(output)
	if !ast.IsBinaryExpression(parent) {
		return false
	}
	binary := parent.AsBinaryExpression()
	return binary.OperatorToken.Kind == ast.KindEqualsToken &&
		tsx.Unreparse(binary.Right) == output &&
		ast.IsElementAccessExpression(binary.Left)
}

func isSavedForRecordOutput(call *ast.Node, loop *ast.Node, typeChecker *checker.Checker) bool {
	assigned := EnclosingText(call)
	for {
		parent := tsx.Parent(assigned)
		if ast.IsParenthesizedExpression(parent) ||
			(ast.IsConditionalExpression(parent) &&
				(tsx.Unreparse(parent.AsConditionalExpression().WhenTrue) == assigned ||
					tsx.Unreparse(parent.AsConditionalExpression().WhenFalse) == assigned)) {
			assigned = parent
			continue
		}
		break
	}
	assignment := tsx.Parent(assigned)
	if !ast.IsBinaryExpression(assignment) {
		return false
	}
	assignmentExpression := assignment.AsBinaryExpression()
	if assignmentExpression.OperatorToken.Kind != ast.KindEqualsToken ||
		tsx.Unreparse(assignmentExpression.Right) != assigned ||
		!ast.IsIdentifier(assignmentExpression.Left) {
		return false
	}
	symbol := requestsql.ValueSymbol(assignmentExpression.Left, typeChecker)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if symbol == nil ||
		declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(loop) ||
		declaration.Pos() < loop.Pos() ||
		declaration.End() > loop.End() {
		return false
	}
	var scope *ast.Node
	if ast.IsBlock(loop) {
		scope = loop
	} else {
		scope = tsx.FindAncestor(declaration, func(node *ast.Node) bool { return ast.IsBlock(node) || ast.IsSourceFile(node) })
		if scope == nil {
			scope = ast.GetSourceFileOfNode(loop).AsNode()
		}
	}
	candidates, _ := sharedmisc.IdentifiersByName(scope).Get(assignmentExpression.Left.Text())
	hasRead := false
	for _, candidate := range candidates {
		if candidate == declaration.Name() || requestsql.ValueSymbol(candidate, typeChecker) != symbol {
			continue
		}
		parent := tsx.Parent(candidate)
		if ast.IsBinaryExpression(parent) &&
			parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
			parent.AsBinaryExpression().Left == candidate {
			continue
		}
		if !isRecordOutputRead(candidate, typeChecker) {
			return false
		}
		hasRead = true
	}
	return hasRead
}

// Serialization that forms each item's output cannot move out of the loop.
func IsPerItemOutput(call *ast.Node, loop *ast.Node, checkerAdapter *checker.Checker, isDirectItemValue func() bool) bool {
	value := EnclosingText(call)
	if isQueryParameter(value) || isOutputArgument(value, checkerAdapter, false) || isSavedForRecordOutput(call, loop, checkerAdapter) {
		return true
	}
	direct := tsx.Parent(value)
	if ast.IsVariableDeclaration(direct) && tsx.Unreparse(direct.Initializer()) == value && isSavedForOutput(direct, checkerAdapter, false) {
		return true
	}
	output := enclosingOutputValue(call)
	parent := tsx.Parent(output)
	isAdditionalOutput := isFetchBody(value, checkerAdapter) ||
		isOutputArgument(output, checkerAdapter, true) ||
		(ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == output && isSavedForOutput(parent, checkerAdapter, true))
	if isDirectItemValue() && (isAdditionalOutput || isGraphqlVariablesOutput(value, checkerAdapter, initialGraphqlOutputPath)) {
		return true
	}
	if !ast.IsCallExpression(loop) || !ast.IsPropertyAccessExpression(tsx.Unreparse(loop.Expression())) {
		return false
	}
	if !mappingMethods[tsx.Unreparse(loop.Expression()).Name().Text()] {
		return false
	}
	// An absent callback makes the TypeScript throw here; indexing panics the same way.
	callback := tsx.Unreparse(tsx.Arguments(loop)[0])
	if ast.IsArrowFunction(callback) &&
		!ast.IsBlock(callback.Body()) &&
		ast.IsExpression(output) &&
		sharedmisc.UnwrapExpression(callback.Body()) == sharedmisc.UnwrapExpression(output) {
		return true
	}
	return ast.IsReturnStatement(parent) && tsx.FindAncestor(parent, ast.IsFunctionLike) == callback
}
