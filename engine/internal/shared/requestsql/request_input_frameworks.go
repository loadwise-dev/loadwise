// Port of lib/performance/request/request-input-frameworks.ts.
package requestsql

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/callsyntax"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/request"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsources"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Request inputs of handlers that do not read through an Express-style `req.query`: Koa's `ctx`,
// Hono's `c.req`, Web `Request` handlers (Next.js, SvelteKit, Remix), h3 events and AdonisJS's
// context, including destructured `({ request, url, params })` parameters.

// Reads that hand back client data. Validated reads (`c.req.valid`, `getValidatedQuery`,
// `readValidatedBody`, `request.validateUsing`) are not listed, so a value read through them is
// never raw input.
var accessorMethods = map[string]bool{
	"get": true, "getAll": true, "query": true, "queries": true, "param": true, "json": true, "formData": true,
	"parseBody": true, "input": true, "qs": true, "all": true, "only": true, "body": true,
}

// h3InputCallNames keeps the insertion order of H3_INPUT_CALLS, which H3_INPUTS is built from.
var h3InputCallNames = []string{"getQuery", "getRouterParam", "getRouterParams", "readBody", "readFormData"}
var h3InputCalls = map[string]bool{"getQuery": true, "getRouterParam": true, "getRouterParams": true, "readBody": true, "readFormData": true}

const urlConstructor = "URL"
const anyKey = "*"

// Fields of a destructured SvelteKit event, Remix arguments or Adonis context that carry client data.
var destructuredRequestFields = map[string]bool{"request": true, "url": true, "params": true}

// Where client data starts, as a path from the handler's parameter.
var koaInputs = []string{"query", "params", "request.query", "request.body"}
var honoInputs = []string{"req.query()", "req.queries()", "req.param()", "req.json()", "req.formData()", "req.parseBody()"}
var webRequestInputs = []string{"url", "nextUrl", "formData()", "json()"}
var webEventInputs = []string{"url", "params", "request.url", "request.nextUrl", "request.formData()", "request.json()"}
var nextContextInputs = []string{"params"}
var h3Inputs = func() []string {
	inputs := make([]string, 0, len(h3InputCallNames))
	for _, name := range h3InputCallNames {
		inputs = append(inputs, name+"()")
	}
	return inputs
}()
var adonisInputs = []string{"params", "request.input()", "request.qs()", "request.all()", "request.param()", "request.body()", "request.only()"}

// InputPathValue is the TS `InputPath` interface (renamed: the function InputPath takes the name in Go).
type InputPathValue struct {
	Root     *ast.Node
	Segments []string
}

func isUrlConstructor(expression *ast.Node) bool {
	callee := callsyntax.SkipOuterExpressions(expression)
	return ast.IsIdentifier(callee) && callee.Text() == urlConstructor && request.IsFrameworkGlobal(callee)
}

// accessorTarget: the receiver an input read is made on: `x` for `x.get('k')`, `event` for `getQuery(event)`.
func accessorTarget(call *ast.Node) (target *ast.Node, segment string, ok bool) {
	callee := callsyntax.SkipOuterExpressions(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && accessorMethods[callee.Name().Text()] {
		return callee.Expression(), callee.Name().Text() + "()", true
	}
	callArguments := tsx.Arguments(call)
	if len(callArguments) > 0 {
		if helper := request.H3HelperName(callee, h3InputCalls); helper != "" {
			return callArguments[0], helper + "()", true
		}
	}
	return nil, "", false
}

// InputPath is the path a read takes from its root binding: `(await c.req.json()).k` is c, ['req', 'json()', 'k']. It
// returns nil when undefined.
func InputPath(node *ast.Node) *InputPathValue {
	segments := []string{}
	unshift := func(segment string) { segments = append([]string{segment}, segments...) }
	current := callsyntax.SkipOuterExpressions(node)
	for !ast.IsIdentifier(current) {
		if ast.IsAwaitExpression(current) {
			current = current.Expression()
		} else if ast.IsPropertyAccessExpression(current) {
			unshift(current.Name().Text())
			current = current.Expression()
		} else if ast.IsElementAccessExpression(current) {
			key := current.AsElementAccessExpression().ArgumentExpression
			if ast.IsStringLiteralLike(key) {
				unshift(key.Text())
			} else {
				unshift(anyKey)
			}
			current = current.Expression()
		} else if ast.IsNewExpression(current) {
			// `new URL(request.url)` reads the same URL.
			newArguments := tsx.Arguments(current)
			if len(newArguments) == 0 || !isUrlConstructor(current.Expression()) {
				return nil
			}
			current = newArguments[0]
		} else if ast.IsCallExpression(current) {
			target, segment, ok := accessorTarget(current)
			if !ok {
				return nil
			}
			unshift(segment)
			current = target
		} else {
			return nil
		}
		current = callsyntax.SkipOuterExpressions(current)
	}
	return &InputPathValue{Root: current, Segments: segments}
}

// isInputRead: whether a call or `new URL(...)` is an input read the trace should follow to its root.
func isInputRead(node *ast.Node) bool {
	return (ast.IsCallExpression(node) || ast.IsNewExpression(node)) && InputPath(node) != nil
}

// inputKey: the field a call reads: 'limit' for `url.searchParams.get('limit')` or `getRouterParam(event, 'limit')`.
// Nil when undefined.
func inputKey(node *ast.Node) *string {
	if !ast.IsCallExpression(node) {
		return nil
	}
	callee := callsyntax.SkipOuterExpressions(node.Expression())
	callArguments := tsx.Arguments(node)
	index := 0
	if request.H3HelperName(callee, h3InputCalls) != "" {
		index = 1
	}
	if index < len(callArguments) && ast.IsStringLiteralLike(callArguments[index]) {
		text := callArguments[index].Text()
		return &text
	}
	return nil
}

// inputRootsFor returns ok=false for the TS `undefined`.
func inputRootsFor(handler model.FunctionWithBody, parameter *ast.Node) ([]string, bool) {
	index := indexOfNode(tsx.Parameters(handler), parameter)
	if index == 1 {
		if requestsources.IsNextRouteHandler(handler) {
			return nextContextInputs, true
		}
		return nil, false
	}
	if index != 0 {
		return nil, false
	}
	switch request.FrameworkHandlerKind(handler) {
	case request.FrameworkHandlerKindKoa:
		return koaInputs, true
	case request.FrameworkHandlerKindSveltekit, request.FrameworkHandlerKindRemix:
		return webEventInputs, true
	case request.FrameworkHandlerKindH3:
		return h3Inputs, true
	case request.FrameworkHandlerKindAdonis:
		return adonisInputs, true
	}
	if requestsources.IsHonoHandler(handler) {
		return honoInputs, true
	}
	if requestsources.IsNextRouteHandler(handler) {
		return webRequestInputs, true
	}
	return nil, false
}

// parameterPath: the path from the parameter to `root`: empty for the parameter itself and the keys of each nested
// binding, so `loader({ params: { id } })` connects `id` to `params`. ok=false is the TS `undefined`.
func parameterPath(name *ast.Node, root *ast.Node) ([]string, bool) {
	if ast.IsIdentifier(name) {
		if name.Text() == root.Text() {
			return []string{}, true
		}
		return nil, false
	}
	if ast.IsObjectBindingPattern(name) {
		for _, element := range name.Elements() {
			if element.AsBindingElement().DotDotDotToken != nil {
				continue
			}
			key := element.PropertyNameOrName()
			if !ast.IsIdentifier(key) {
				continue
			}
			if inner, ok := parameterPath(element.Name(), root); ok {
				return append([]string{key.Text()}, inner...), true
			}
		}
		return nil, false
	}
	if ast.IsArrayBindingPattern(name) {
		for _, element := range name.Elements() {
			elementName := bindingElementName(element)
			if elementName == nil || element.AsBindingElement().DotDotDotToken != nil {
				continue
			}
			if inner, ok := parameterPath(elementName, root); ok {
				return inner, true
			}
		}
	}
	return nil, false
}

// IsFrameworkRequestInput: whether reading `node` off `parameter` of `handler` reads raw client input.
func IsFrameworkRequestInput(handler model.FunctionWithBody, parameter *ast.Node, node *ast.Node) bool {
	roots, hasRoots := inputRootsFor(handler, parameter)
	var path *InputPathValue
	if hasRoots {
		path = InputPath(node)
	}
	var prefix []string
	hasPrefix := false
	if path != nil && securitybindings.BindingScopeOf(path.Root) == handler {
		prefix, hasPrefix = parameterPath(parameter.Name(), path.Root)
	}
	if !hasRoots || path == nil || !hasPrefix {
		return false
	}
	read := strings.Join(append(append([]string{}, prefix...), path.Segments...), ".")
	for _, root := range roots {
		if read == root || strings.HasPrefix(read, root+".") {
			return true
		}
	}
	return false
}

func boundIdentifiers(name *ast.Node) []*ast.Node {
	if ast.IsIdentifier(name) {
		return []*ast.Node{name}
	}
	identifiers := []*ast.Node{}
	for _, element := range name.Elements() {
		if elementName := bindingElementName(element); elementName != nil {
			identifiers = append(identifiers, boundIdentifiers(elementName)...)
		}
	}
	return identifiers
}

// DestructuredRequestBindings: binding identifiers for client data in a destructured first parameter: `request` in
// `({ request, locals })`.
func DestructuredRequestBindings(handler model.FunctionWithBody) []*ast.Node {
	handlerParameters := tsx.Parameters(handler)
	var pattern *ast.Node
	if len(handlerParameters) > 0 {
		pattern = handlerParameters[0].Name()
	}
	kind := request.FrameworkHandlerKind(handler)
	if pattern == nil || !ast.IsObjectBindingPattern(pattern) ||
		(kind != request.FrameworkHandlerKindSveltekit && kind != request.FrameworkHandlerKindRemix && kind != request.FrameworkHandlerKindAdonis) {
		return []*ast.Node{}
	}
	bindings := []*ast.Node{}
	for _, element := range pattern.Elements() {
		if element.AsBindingElement().DotDotDotToken != nil {
			continue
		}
		key := element.PropertyNameOrName()
		if ast.IsIdentifier(key) && destructuredRequestFields[key.Text()] {
			bindings = append(bindings, boundIdentifiers(element.Name())...)
		}
	}
	return bindings
}
