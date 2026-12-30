package evidencefrontendseo

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A public Next.js page renders state filled from fetch inside useEffect, so the server HTML lacks that content.
const clientFetchedContentRuleID = "next-client-fetched-page-content"

var credentialWordBoundary = jsre.MustCompile(`(?=[A-Z])|[_\d]+`, "")

const CLIENT_FETCH_REASON = "Google renders JavaScript later, but other crawlers and link previews read only the server HTML; leave it when this content does not need to be indexed."

// [items, setItems]: the state and setter names when both are plain identifiers.
func stateSetterNames(pattern *ast.Node) (state, setter string, ok bool) {
	elements := pattern.Elements()
	if len(elements) < 2 || !ast.IsBindingElement(elements[0]) || !ast.IsBindingElement(elements[1]) {
		return "", "", false
	}
	stateName, setterName := elements[0].Name(), elements[1].Name()
	if stateName == nil || setterName == nil || !ast.IsIdentifier(stateName) || !ast.IsIdentifier(setterName) {
		return "", "", false
	}
	return stateName.Text(), setterName.Text(), true
}

// Words such as hmacSession or csrfToken identify per-visitor credentials, not page content.
func IsCredentialName(name string) bool {
	for _, word := range credentialWordBoundary.Split(name) {
		switch jskit.ToLowerCase(word) {
		case "auth", "credential", "credentials", "csrf", "hmac", "jwt", "nonce", "secret", "session", "signature", "token":
			return true
		}
	}
	return false
}

type pageState struct {
	name   *ast.Node
	setter *ast.Symbol
}

func stateSetters(body *ast.Node, typeChecker *checker.Checker) map[string]pageState {
	setters := make(map[string]pageState)
	for _, statement := range tsx.Statements(body) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			initializer := sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
			if initializer == nil || !ast.IsCallExpression(initializer) {
				continue
			}
			imported, _ := collections.ImportedName(tsx.Unreparse(initializer.Expression()), typeChecker, collections.REACT_MODULES)
			if imported != "useState" || !ast.IsArrayBindingPattern(declaration.Name()) {
				continue
			}
			state, setter, ok := stateSetterNames(declaration.Name())
			if !ok || IsCredentialName(state) {
				continue
			}
			bindings := declaration.Name().Elements()
			if symbol := typeChecker.GetSymbolAtLocation(bindings[1].Name()); symbol != nil {
				setters[setter] = pageState{name: bindings[0].Name(), setter: symbol}
			}
		}
	}
	return setters
}

func usesPagesDataFunction(sourceFile *ast.SourceFile) bool {
	found := false
	collections.WalkAll(sourceFile.AsNode(), func(node *ast.Node) {
		if (ast.IsFunctionDeclaration(node) || ast.IsVariableDeclaration(node)) && node.Name() != nil && ast.IsIdentifier(node.Name()) {
			switch node.Name().Text() {
			case "getServerSideProps", "getStaticProps", "getInitialProps":
				found = true
			}
		} else if ast.IsPropertyAccessExpression(node) && node.Name().Text() == "getInitialProps" {
			found = true
		}
	})
	return found
}

// Use the file's reference index. A property or callback parameter with the
// same spelling does not render the state populated by a request.
func renderedPageStates(body *ast.Node, setters map[string]pageState, typeChecker *checker.Checker) map[string]bool {
	rendered := make(map[string]bool)
	for _, state := range setters {
		for _, reference := range coresyntaxast.ReferencesOf(state.name, body, typeChecker) {
			if !sharedmisc.IsTypeOnlyReference(reference) && tsx.FindAncestor(reference, ast.IsJsxExpression) != nil {
				rendered[state.name.Text()] = true
				break
			}
		}
	}
	return rendered
}

// -1 is a literal, but +response.total derives its value from the response.
func IsLiteralValue(expression *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(expression))
	return ast.IsLiteralExpression(value) || ast.IsNoSubstitutionTemplateLiteral(value) ||
		ast.IsPrefixUnaryExpression(value) && IsLiteralValue(value.AsPrefixUnaryExpression().Operand) ||
		value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword || value.Kind == ast.KindNullKeyword ||
		ast.IsIdentifier(value) && value.Text() == "undefined"
}

func emptyRequestBody(property *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAssignment(property) {
		return false
	}
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
	return value.Kind == ast.KindNullKeyword || coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)
}

// A Request carries its own method even when fetch supplies unrelated options.
func inputIsRead(args []*ast.Node, typeChecker *checker.Checker) bool {
	if len(args) == 0 {
		return true
	}
	input := sharedmisc.UnwrapExpression(tsx.Unreparse(args[0]))
	for typeChecker != nil && ast.IsIdentifier(input) {
		initial := sharedmisc.ConstInitializer(input, typeChecker)
		if initial == nil || initial.End() > input.Pos() || ast.GetSourceFileOfNode(initial) != ast.GetSourceFileOfNode(input) {
			break
		}
		input = initial
	}
	if !ast.IsNewExpression(input) {
		return true
	}
	constructor := sharedmisc.UnwrapExpression(input.Expression())
	if ast.IsIdentifier(constructor) {
		if constructor.Text() == "URL" {
			return typeChecker == nil || coresyntaxast.IsUnshadowedGlobal(constructor, "URL", typeChecker)
		}
		if constructor.Text() == "Request" && typeChecker != nil && !coresyntaxast.IsUnshadowedGlobal(constructor, "Request", typeChecker) {
			return false
		}
	}
	return input.ArgumentList() == nil || IsGetRequest(tsx.Arguments(input), typeChecker)
}

// Options built elsewhere, spreads, shorthand method and computed keys may all hide a write.
func IsGetRequest(args []*ast.Node, typeChecker *checker.Checker) bool {
	var options *ast.Node
	if len(args) > 1 {
		options = sharedmisc.UnwrapExpression(tsx.Unreparse(args[1]))
	}
	if options == nil {
		return inputIsRead(args, typeChecker)
	}
	if !ast.IsObjectLiteralExpression(options) {
		return false
	}
	var body, method *ast.Node
	for _, property := range options.Properties() {
		if ast.IsSpreadAssignment(property) {
			return false
		}
		if property.Name() == nil {
			continue
		}
		name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !known || name == "method" && !ast.IsPropertyAssignment(property) {
			return false
		}
		switch name {
		case "body":
			body = property
		case "method":
			method = property
		}
	}
	if body != nil && !emptyRequestBody(body, typeChecker) {
		return false
	}
	if method == nil {
		return inputIsRead(args, typeChecker)
	}
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(method.Initializer()))
	return ast.IsStringLiteralLike(value) && jskit.ToUpperCase(value.Text()) == "GET"
}

// The value a callback hands to the next step: the last returned expression, or an expression body.
func returnedValue(callback *ast.Node) *ast.Node {
	body := tsx.Unreparse(callback.Body())
	if !ast.IsBlock(body) {
		return body
	}
	for _, statement := range slices.Backward(tsx.Statements(body)) {
		if ast.IsReturnStatement(statement) {
			return tsx.Unreparse(statement.Expression())
		}
	}
	return nil
}

// A promise-chain callback that drops the response ends the chain even when a later receiver derives from it:
// fetch(url).then((r) => r.json().then(() => cachedItems)) stores cachedItems, not the response.
func chainedCallbackPreserves(call, parameter *ast.Node, typeChecker *checker.Checker) bool {
	callback := firstCallback(call)
	if callback == nil || !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return true
	}
	if parameters := tsx.Parameters(callback); len(parameters) > 0 && ast.IsIdentifier(parameters[0].Name()) {
		return preservesResponse(callback, parameters[0], typeChecker)
	}
	returned := returnedValue(callback)
	return returned != nil && isResponseChain(returned, parameter, typeChecker, make(map[*ast.Node]bool))
}

func firstCallback(call *ast.Node) *ast.Node {
	args := tsx.Arguments(call)
	if len(args) == 0 {
		return nil
	}
	return sharedmisc.UnwrapExpression(tsx.Unreparse(args[0]))
}

func promiseChainMethod(name string) bool {
	return name == "then" || name == "catch" || name == "finally"
}

func isResponseChain(value, parameter *ast.Node, typeChecker *checker.Checker, visited map[*ast.Node]bool) bool {
	current := sharedmisc.UnwrapExpression(tsx.Unreparse(value))
	for current != nil {
		switch current.Kind {
		case ast.KindAwaitExpression, ast.KindPropertyAccessExpression, ast.KindElementAccessExpression:
			current = sharedmisc.UnwrapExpression(tsx.Unreparse(current.Expression()))
		case ast.KindCallExpression:
			callee := sharedmisc.UnwrapExpression(tsx.Unreparse(current.Expression()))
			if callee == nil || !ast.IsPropertyAccessExpression(callee) || visited[current] {
				return false
			}
			visited[current] = true
			if promiseChainMethod(callee.Name().Text()) && !chainedCallbackPreserves(current, parameter, typeChecker) {
				return false
			}
			current = sharedmisc.UnwrapExpression(tsx.Unreparse(callee.Expression()))
		case ast.KindIdentifier:
			if symbol := typeChecker.GetSymbolAtLocation(current); symbol != nil && symbol.ValueDeclaration == parameter {
				return true
			}
			if visited[current] {
				return false
			}
			visited[current] = true
			initializer := sharedmisc.ConstInitializer(current, typeChecker)
			return initializer != nil && initializer.End() <= current.Pos() && enclosingFunction(initializer) == tsx.Parent(parameter) &&
				isResponseChain(initializer, parameter, typeChecker, visited)
		default:
			return false
		}
	}
	return false
}

func preservesResponse(callback, parameter *ast.Node, typeChecker *checker.Checker) bool {
	returned := returnedValue(callback)
	return returned != nil && isResponseChain(returned, parameter, typeChecker, make(map[*ast.Node]bool))
}

type responseChain struct {
	parameters []*ast.Node
	handoff    *ast.Node
}

// A .then parameter is response-backed only while the preceding callbacks return response-backed values.
// A reference such as .then(setItems) hands that value on whole.
func chainedResponseParameters(fetchCall *ast.Node, typeChecker *checker.Checker) responseChain {
	var chain responseChain
	current := fetchCall
	for {
		access := tsx.Parent(current)
		if access == nil || !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != current {
			break
		}
		call := tsx.Parent(access)
		if !promiseChainMethod(access.Name().Text()) || call == nil || !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access {
			break
		}
		current = call
		if access.Name().Text() != "then" {
			continue
		}
		callback := firstCallback(call)
		if callback == nil {
			break
		}
		if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
			chain.handoff = call
			break
		}
		parameters := tsx.Parameters(callback)
		if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
			break
		}
		chain.parameters = append(chain.parameters, parameters[0])
		if !preservesResponse(callback, parameters[0], typeChecker) {
			break
		}
	}
	return chain
}

func preservesChainedResponse(parent *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(parent) || parent.Name().Text() != "then" {
		return true
	}
	call := tsx.Parent(parent)
	if call == nil || !ast.IsCallExpression(call) {
		return false
	}
	callback := firstCallback(call)
	if callback == nil || !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return false
	}
	parameters := tsx.Parameters(callback)
	return len(parameters) > 0 && ast.IsIdentifier(parameters[0].Name()) && preservesResponse(callback, parameters[0], typeChecker)
}

func isExpressionWrapper(node *ast.Node) bool {
	return ast.IsParenthesizedExpression(node) || ast.IsAsExpression(node) || ast.IsNonNullExpression(node) ||
		ast.IsSatisfiesExpression(node) || ast.IsTypeAssertion(node)
}

// The await this fetch is read through, such as await fetch(url) or (await fetch(url)).json().
func awaitOf(fetchCall *ast.Node, typeChecker *checker.Checker) *ast.Node {
	current := fetchCall
	for parent := tsx.Parent(current); parent != nil && !ast.IsBlock(parent) && !ast.IsFunctionLike(parent); parent = tsx.Parent(current) {
		if ast.IsAwaitExpression(parent) && tsx.Unreparse(parent.Expression()) == current {
			return parent
		}
		if isExpressionWrapper(parent) {
			current = parent
			continue
		}
		call := tsx.Parent(parent)
		if ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == current && promiseChainMethod(parent.Name().Text()) &&
			call != nil && ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == parent {
			if !preservesChainedResponse(parent, typeChecker) {
				break
			}
			current = call
			continue
		}
		break
	}
	return nil
}

func enclosingFunction(node *ast.Node) *ast.Node {
	return tsx.FindAncestor(tsx.Parent(node), ast.IsFunctionLike)
}

// A catch block or .catch(...) callback stores an error message, not the content the request returns.
func inErrorHandler(node, boundary *ast.Node) bool {
	child := node
	for current := tsx.Parent(node); current != nil && current != boundary; current = tsx.Parent(current) {
		if ast.IsCatchClause(current) {
			return true
		}
		if ast.IsCallExpression(current) && slices.ContainsFunc(tsx.Arguments(current), func(argument *ast.Node) bool {
			return tsx.Unreparse(argument) == child
		}) {
			callee := tsx.Unreparse(current.Expression())
			if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "catch" {
				return true
			}
		}
		child = current
	}
	return false
}

// Follow the stored value and preceding local const initializers back to this await. Skip deferred callbacks and
// consts belonging to other functions.
func readsResponse(value, scope, source *ast.Node, matches func(*ast.Node) bool, typeChecker *checker.Checker) bool {
	visited := make(map[*ast.Node]bool)
	pending := []*ast.Node{value}
	for len(pending) > 0 {
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if matches(node) {
			return true
		}
		if visited[node] || ast.IsFunctionLike(node) || node.End() < source.End() {
			continue
		}
		visited[node] = true
		if ast.IsIdentifier(node) {
			initializer := sharedmisc.ConstInitializer(node, typeChecker)
			if initializer != nil && initializer.End() <= node.Pos() && enclosingFunction(initializer) == scope {
				pending = append(pending, initializer)
			}
		}
		// A test can depend on the response while neither selected value contains it. A logical left operand is a
		// test too: response && cached stores cached, while response || cached can store the response itself.
		if ast.IsConditionalExpression(node) {
			conditional := node.AsConditionalExpression()
			pending = append(pending, tsx.Unreparse(conditional.WhenTrue), tsx.Unreparse(conditional.WhenFalse))
			continue
		}
		if ast.IsBinaryExpression(node) {
			binary := node.AsBinaryExpression()
			switch binary.OperatorToken.Kind {
			case ast.KindCommaToken, ast.KindAmpersandAmpersandToken:
				pending = append(pending, tsx.Unreparse(binary.Right))
				continue
			case ast.KindBarBarToken, ast.KindQuestionQuestionToken:
				pending = append(pending, tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right))
				continue
			}
		}
		tsx.ForEachChild(node, func(child *ast.Node) {
			pending = append(pending, child)
		})
	}
	return false
}

func readsResponseParameter(value, parameter *ast.Node, typeChecker *checker.Checker) bool {
	matches := func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) {
			return false
		}
		var symbol *ast.Symbol
		if parent := tsx.Parent(node); ast.IsShorthandPropertyAssignment(parent) {
			symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
		} else {
			symbol = typeChecker.GetSymbolAtLocation(node)
		}
		return symbol != nil && symbol.ValueDeclaration == parameter
	}
	return readsResponse(value, tsx.Parent(parameter), parameter, matches, typeChecker)
}

type renderedWrite struct {
	node *ast.Node
	StateWriteResult
}

// The response must reach the stored value through an await, a promise-chain parameter or a .then(setter) handoff.
func runsAfterResponse(write renderedWrite, chain responseChain, awaited *ast.Node, typeChecker *checker.Checker) bool {
	if write.node == chain.handoff {
		return true
	}
	scope := enclosingFunction(write.node)
	for _, parameter := range chain.parameters {
		if tsx.Parent(parameter) == scope && readsResponseParameter(write.Value, parameter, typeChecker) {
			return true
		}
	}
	return awaited != nil && scope == enclosingFunction(awaited) &&
		readsResponse(write.Value, scope, awaited, func(node *ast.Node) bool { return node == awaited }, typeChecker)
}

// StateWriteResult is the { state, value } object a StateWrite returns.
type StateWriteResult struct {
	State string
	Value *ast.Node
}

// StateWrite is a write that stores value into component state: a React setter call, a Svelte let assignment,
// a Vue ref's .value. It returns nil when the node is no such write.
type StateWrite func(node *ast.Node) *StateWriteResult

// ClientFetch is the fetch a mount callback reaches whose response fills rendered state.
type ClientFetch struct {
	FetchCall *ast.Node
}

type ComponentWriteResult struct {
	Target *ast.Node
	Value  *ast.Node
	Append bool
}

// Both framework reactivity checks use the receiver and added value of a single array push.
func ComponentWrite(node *ast.Node) *ComponentWriteResult {
	if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		binary := node.AsBinaryExpression()
		return &ComponentWriteResult{
			Target: sharedmisc.UnwrapExpression(tsx.Unreparse(binary.Left)),
			Value:  tsx.Unreparse(binary.Right),
		}
	}
	if !ast.IsCallExpression(node) || len(tsx.Arguments(node)) != 1 {
		return nil
	}
	method := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
	if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != "push" {
		return nil
	}
	argument := tsx.Unreparse(tsx.Arguments(node)[0])
	if ast.IsSpreadElement(argument) {
		argument = tsx.Unreparse(argument.Expression())
	}
	return &ComponentWriteResult{
		Target: sharedmisc.UnwrapExpression(tsx.Unreparse(method.Expression())),
		Value:  argument,
		Append: true,
	}
}

func localFunctionName(node *ast.Node) *ast.Node {
	if ast.IsFunctionDeclaration(node) {
		return node.Name()
	}
	if (ast.IsArrowFunction(node) || ast.IsFunctionExpression(node)) && ast.IsVariableDeclaration(tsx.Parent(node)) {
		return tsx.Parent(node).Name()
	}
	return nil
}

func insideUnreferencedFunction(node, boundary *ast.Node, references map[*ast.Symbol]bool, typeChecker *checker.Checker) bool {
	for scope := enclosingFunction(node); scope != nil && scope != boundary; scope = enclosingFunction(scope) {
		if name := localFunctionName(scope); name != nil {
			if symbol := typeChecker.GetSymbolAtLocation(name); symbol != nil && !references[symbol] {
				return true
			}
		}
	}
	return false
}

func isCallee(node *ast.Node) bool {
	current := node
	parent := tsx.Parent(current)
	for parent != nil && isExpressionWrapper(parent) {
		current = parent
		parent = tsx.Parent(current)
	}
	return parent != nil && ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == current
}

// The first GET fetch inside an effect or mount callback whose response is stored into rendered component state.
// A fetch that fills only state the component never renders, such as a config it logs, does not hide a later one.
func ContentFetch(effectBody *ast.Node, stateWrite StateWrite, isFetch func(callee *ast.Node) bool, isRendered func(state string) bool, typeChecker *checker.Checker) *ClientFetch {
	var fetchCalls []*ast.Node
	var writes []renderedWrite
	calledFunctions := make(map[*ast.Symbol]bool)
	collections.WalkAll(effectBody, func(node *ast.Node) {
		if ast.IsIdentifier(node) {
			parent := tsx.Parent(node)
			if !((ast.IsFunctionDeclaration(parent) || ast.IsVariableDeclaration(parent)) && parent.Name() == node) && isCallee(node) {
				if symbol := sharedmisc.SymbolOf(node, typeChecker); symbol != nil {
					calledFunctions[symbol] = true
				}
			}
		}
		if ast.IsCallExpression(node) && isFetch(sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))) {
			if IsGetRequest(tsx.Arguments(node), typeChecker) {
				fetchCalls = append(fetchCalls, node)
			}
			return
		}
		// setLoading(false) or setError(null) flags progress; the content is a value the request produced.
		if write := stateWrite(node); write != nil && !IsLiteralValue(write.Value) && !inErrorHandler(node, effectBody) {
			writes = append(writes, renderedWrite{node, *write})
		}
	})
	for _, fetchCall := range fetchCalls {
		if insideUnreferencedFunction(fetchCall, tsx.Parent(effectBody), calledFunctions, typeChecker) {
			continue
		}
		chain := chainedResponseParameters(fetchCall, typeChecker)
		awaited := awaitOf(fetchCall, typeChecker)
		filledStates := jskit.NewSet[string]()
		for _, write := range writes {
			if runsAfterResponse(write, chain, awaited, typeChecker) {
				filledStates.Add(write.State)
			}
		}
		if slices.ContainsFunc(filledStates.Values(), isRendered) {
			return &ClientFetch{FetchCall: fetchCall}
		}
	}
	return nil
}

func CheckClientFetchedContent(sourceFile *ast.SourceFile, context *rule.Context) {
	route := frontendlifecycle.NextRoute(context.FS(), sourceFile)
	if route == nil || frontendlifecycle.IsPrivateRoute(route) {
		return
	}
	if route.Router == "app" {
		if !sharedmisc.HasUseClientDirective(sourceFile) {
			return
		}
	} else if usesPagesDataFunction(sourceFile) {
		return
	}
	component := frontendlifecycle.DefaultExportedComponent(sourceFile)
	if component == nil || component.Body() == nil || !ast.IsBlock(tsx.Unreparse(component.Body())) {
		return
	}
	body := tsx.Unreparse(component.Body())
	setters := stateSetters(body, context.Checker)
	if len(setters) == 0 {
		return
	}
	stateName := func(identifier *ast.Node) string {
		if ast.IsIdentifier(identifier) {
			state, ok := setters[identifier.Text()]
			if ok && context.Checker.GetSymbolAtLocation(identifier) == state.setter {
				return state.name.Text()
			}
		}
		return ""
	}
	setterCall := func(node *ast.Node) *StateWriteResult {
		if !ast.IsCallExpression(node) || len(tsx.Arguments(node)) == 0 {
			return nil
		}
		callee := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
		if state := stateName(callee); state != "" {
			return &StateWriteResult{State: state, Value: tsx.Unreparse(tsx.Arguments(node)[0])}
		}
		// promise.then(setItems) stores whatever the promise resolves to.
		if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "then" {
			return nil
		}
		callback := firstCallback(node)
		if state := stateName(callback); state != "" {
			return &StateWriteResult{State: state, Value: tsx.Unreparse(callee.Expression())}
		}
		return nil
	}
	isFetch := func(callee *ast.Node) bool {
		return coresyntaxast.IsUnshadowedGlobal(callee, "fetch", context.Checker)
	}
	var rendered map[string]bool
	isRendered := func(state string) bool {
		if rendered == nil {
			rendered = renderedPageStates(body, setters, context.Checker)
		}
		return rendered[state]
	}
	collections.WalkAll(body, func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		effect := collections.EffectCallback(node, context.Checker)
		if effect == nil {
			return
		}
		found := ContentFetch(effect.Body, setterCall, isFetch, isRendered, context.Checker)
		if found == nil {
			return
		}
		context.Report(found.FetchCall, clientFetchedContentRuleID,
			"This page fetches the content it renders inside useEffect, so the server HTML that crawlers and link previews read has none of it. Fetch it on the server instead: in an async Server Component (move the interactive part into a client child), or with getStaticProps/getServerSideProps in the Pages Router.",
			CLIENT_FETCH_REASON, nil)
	})
}
