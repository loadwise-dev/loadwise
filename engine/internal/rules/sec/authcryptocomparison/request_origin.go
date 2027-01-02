// Comparisons of two values the same client sent, which reveal nothing through their timing.
package authcryptocomparison

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// origin is what an expression is known to hold. Anything a server value could reach is originUnknown.
type origin int

const (
	originUnknown origin = iota
	// originRequest is the request object, which also carries server state such as the session.
	originRequest
	originClientData
)

const maxOriginDepth = 16

var (
	nestedRequest = map[string]bool{"req": true, "request": true}
	// A signed cookie holds its value in plain text, so the client that sent it has read it.
	clientInputs = map[string]bool{"headers": true, "header": true, "cookies": true, "signedCookies": true, "query": true, "queries": true, "params": true, "param": true,
		"body": true, "json": true, "text": true, "formData": true, "parseBody": true, "nextUrl": true, "url": true}
	// Methods that return part of the data they are called on.
	dataMethods   = map[string]bool{"get": true, "getAll": true, "entries": true, "toString": true, "trim": true, "toLowerCase": true, "toUpperCase": true}
	cookieReaders = map[string]bool{"getCookie": true, "getSignedCookie": true}
	// Hono middleware that checks an input against a schema and hands it on through `c.req.valid()`.
	honoValidators = map[string]string{"zValidator": "@hono/zod-validator", "sValidator": "@hono/standard-validator"}
	schemaParsers  = map[string]bool{"parse": true, "parseAsync": true, "safeParse": true, "safeParseAsync": true}
	// Schema steps that can replace the parsed value with one the client did not send.
	schemaRewrite = jsre.MustCompile(`transform|preprocess|pipe|codec|overwrite|default|catch|env\b`, "i")
)

// requestReader follows values back to the request. bound holds the arguments of the helpers it entered.
type requestReader struct {
	context *model.SecurityRuleContext
	bound   map[*ast.Node]*ast.Node
	depth   int
}

// comesFromSameRequest reports two values that are both read from the request, so that the caller holds both.
func comesFromSameRequest(left, right *ast.Node, context *model.SecurityRuleContext) bool {
	return !slices.ContainsFunc([]*ast.Node{left, right}, func(side *ast.Node) bool {
		reader := &requestReader{context: context, bound: map[*ast.Node]*ast.Node{}}
		return reader.originOf(side) != originClientData
	})
}

func (reader *requestReader) originOf(expression *ast.Node) origin {
	node := secexposure.UnwrapAwaited(expression)
	if node == nil || reader.depth >= maxOriginDepth {
		return originUnknown
	}
	reader.depth++
	defer func() { reader.depth-- }()
	switch {
	case ast.IsIdentifier(node):
		symbol := reader.context.Checker.GetSymbolAtLocation(node)
		if symbol == nil {
			return originUnknown
		}
		return reader.declared(symbol.ValueDeclaration)
	case ast.IsPropertyAccessExpression(node):
		return reader.member(node.Expression(), node.Name().Text())
	case ast.IsElementAccessExpression(node):
		if name, ok := coresyntaxast.StaticMemberName(node); ok {
			return reader.member(node.Expression(), name)
		}
	case ast.IsBinaryExpression(node):
		binary := node.AsBinaryExpression()
		if kind := binary.OperatorToken.Kind; kind == ast.KindQuestionQuestionToken || kind == ast.KindBarBarToken {
			return reader.originOfAll([]*ast.Node{binary.Left, binary.Right})
		}
	case ast.IsConditionalExpression(node):
		conditional := node.AsConditionalExpression()
		return reader.originOfAll([]*ast.Node{conditional.WhenTrue, conditional.WhenFalse})
	case ast.IsNewExpression(node):
		if coresyntaxast.IsUnshadowedGlobal(node.Expression(), "URLSearchParams", reader.context.Checker) {
			return reader.onlyArgument(node)
		}
	case ast.IsCallExpression(node):
		return reader.called(node)
	}
	return originUnknown
}

// originOfAll is the origin of a value that is one of the alternatives. An absent one (`null`) says nothing about it.
func (reader *requestReader) originOfAll(alternatives []*ast.Node) origin {
	present := slices.DeleteFunc(slices.Clone(alternatives), func(alternative *ast.Node) bool {
		return reader.isAbsent(alternative)
	})
	if len(present) == 0 || slices.ContainsFunc(present, func(alternative *ast.Node) bool { return reader.originOf(alternative) != originClientData }) {
		return originUnknown
	}
	return originClientData
}

func (reader *requestReader) isAbsent(expression *ast.Node) bool {
	value := secexposure.UnwrapAwaited(expression)
	return value != nil && (value.Kind == ast.KindNullKeyword || value.Kind == ast.KindFalseKeyword ||
		coresyntaxast.IsUnshadowedGlobal(value, "undefined", reader.context.Checker))
}

// declared follows a parameter, a const, or a name destructured from either.
func (reader *requestReader) declared(declaration *ast.Node) origin {
	switch {
	case declaration == nil:
		return originUnknown
	case ast.IsParameterDeclaration(declaration):
		if argument, entered := reader.bound[declaration]; entered {
			return reader.originOf(argument)
		}
		if source, _ := taintpath.ParameterSource(declaration, reader.context.Checker, model.SinkKindSecretComparison); source != nil {
			return originRequest
		}
	case ast.IsVariableDeclaration(declaration):
		if tsx.Parent(declaration).Flags&ast.NodeFlagsConst != 0 && declaration.Initializer() != nil {
			return reader.originOf(declaration.Initializer())
		}
	case ast.IsBindingElement(declaration):
		element := declaration.AsBindingElement()
		if element.DotDotDotToken != nil || element.Initializer != nil || !ast.IsObjectBindingPattern(tsx.Parent(declaration)) {
			return originUnknown
		}
		key := element.PropertyName
		if key == nil {
			key = declaration.Name()
		}
		if name, named := secexposure.PropertyKeyName(key); named {
			return memberOrigin(reader.declared(tsx.Parent(tsx.Parent(declaration))), name)
		}
	}
	return originUnknown
}

func (reader *requestReader) member(receiver *ast.Node, name string) origin {
	return memberOrigin(reader.originOf(receiver), name)
}

func memberOrigin(base origin, name string) origin {
	switch {
	case base == originRequest && nestedRequest[name]:
		return originRequest
	case base == originClientData, base == originRequest && clientInputs[name]:
		return originClientData
	}
	return originUnknown
}

func (reader *requestReader) onlyArgument(call *ast.Node) origin {
	if arguments := callArguments(call); len(arguments) == 1 && reader.originOf(arguments[0]) == originClientData {
		return originClientData
	}
	return originUnknown
}

func (reader *requestReader) called(call *ast.Node) origin {
	if taintpath.NextHeadersCall(call, reader.context.Checker) != nil {
		return originClientData
	}
	callee := ast.SkipOuterExpressions(calleeOf(call), ast.OEKAll)
	if ast.IsPropertyAccessExpression(callee) {
		receiver, name := callee.Expression(), callee.Name().Text()
		isJSON := name == "parse" && coresyntaxast.IsUnshadowedGlobal(receiver, "JSON", reader.context.Checker)
		isEntries := name == "fromEntries" && coresyntaxast.IsUnshadowedGlobal(receiver, "Object", reader.context.Checker)
		if isJSON || isEntries || schemaParsers[name] && reader.isPlainSchema(receiver) {
			return reader.onlyArgument(call)
		}
		base := reader.originOf(receiver)
		if base == originClientData && dataMethods[name] || base == originRequest && clientInputs[name] {
			return originClientData
		}
		if base == originRequest && name == "valid" && reader.isValidatedInput(call) {
			return originClientData
		}
		return originUnknown
	}
	if name, _ := secexposure.LibraryFunction(call, reader.context, []string{"hono/cookie"}); cookieReaders[name] {
		return originClientData
	}
	return reader.returned(call)
}

// isValidatedInput reports `c.req.valid('query')` in a handler whose route checks that input with a plain schema.
func (reader *requestReader) isValidatedInput(call *ast.Node) bool {
	arguments := callArguments(call)
	if len(arguments) != 1 || !ast.IsStringLiteralLike(arguments[0]) {
		return false
	}
	handler := ast.FindAncestor(call, ast.IsFunctionLike)
	if handler == nil || !ast.IsCallExpression(tsx.Parent(handler)) {
		return false
	}
	return slices.ContainsFunc(callArguments(tsx.Parent(handler)), func(middleware *ast.Node) bool {
		if !ast.IsCallExpression(middleware) {
			return false
		}
		callee := ast.SkipOuterExpressions(calleeOf(middleware), ast.OEKAll)
		if !ast.IsIdentifier(callee) {
			return false
		}
		binding := securitybindings.ImportedFrom(callee, reader.context.Checker)
		// A third argument is a hook that can answer with a value of its own.
		options := callArguments(middleware)
		return binding != nil && binding.Exported != nil && honoValidators[*binding.Exported] == binding.Module && len(options) == 2 &&
			ast.IsStringLiteralLike(options[0]) && options[0].Text() == arguments[0].Text() && reader.isPlainSchema(options[1])
	})
}

// isPlainSchema reports a zod schema of this file that only checks its input. A cookie or token helper
// with a `parse` of its own may verify a signature.
func (reader *requestReader) isPlainSchema(receiver *ast.Node) bool {
	schema := secexposure.ResolveConstant(receiver, reader.context.Checker, 0)
	if !ast.IsCallExpression(schema) || schemaRewrite.Test(coreText(schema)) {
		return false
	}
	root := schema
	for ast.IsCallExpression(root) || ast.IsPropertyAccessExpression(root) {
		root = ast.SkipOuterExpressions(root.Expression(), ast.OEKAll)
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	binding := securitybindings.ImportedFrom(root, reader.context.Checker)
	return binding != nil && (binding.Module == "zod" || strings.HasPrefix(binding.Module, "zod/"))
}

// returned follows a project helper whose every result is client data.
func (reader *requestReader) returned(call *ast.Node) origin {
	signature := reader.context.Checker.GetResolvedSignature(call)
	if signature == nil {
		return originUnknown
	}
	helper := signature.Declaration()
	if helper == nil || !ast.IsFunctionLike(helper) || securitybindings.BodyOf(helper) == nil || !queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(helper)) {
		return originUnknown
	}
	arguments := callArguments(call)
	for index, parameter := range tsx.Parameters(helper) {
		if _, recursive := reader.bound[parameter]; recursive {
			return originUnknown
		}
		if index < len(arguments) && parameter.Initializer() == nil {
			reader.bound[parameter] = arguments[index]
		}
	}
	return reader.originOfAll(queryloopsguard.ReturnedExpressions(helper))
}
