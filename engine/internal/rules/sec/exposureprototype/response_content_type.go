package exposureprototype

import (
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindingsexpress"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// mediaType is the TS `MediaType | undefined`; "" is undefined.
type mediaType string

const (
	mediaTypeHtml    mediaType = "html"
	mediaTypeNonHtml mediaType = "non-html"
	mediaTypeUnknown mediaType = "unknown"
)

var responseChainMethods = map[string]bool{"status": true, "type": true, "contentType": true, "header": true, "set": true, "setHeader": true}
var routeMethods = map[string]bool{"get": true, "post": true, "put": true, "patch": true, "delete": true, "del": true, "all": true, "use": true, "head": true, "options": true}

// responseWrites caches isReassigned per symbol, per checker (a WeakMap keyed by the checker in the TS).
var responseWrites = rule.NewKey[map[*ast.Symbol]bool]("R-sec-exposure-prototype.responseWrites")

// responseStatusKind is the TS `number | 'unknown' | undefined`.
type responseStatusKind int

const (
	responseStatusUndefined responseStatusKind = iota
	responseStatusUnknown
	responseStatusNumber
)

type responseStatus struct {
	kind   responseStatusKind
	number float64
}

func mediaTypeOf(value *ast.Node, shorthand bool) mediaType {
	if value == nil || !ast.IsStringLiteralLike(value) {
		return mediaTypeUnknown
	}
	literal := jskit.ToLowerCase(value.Text())
	mime := jskit.Trim(strings.SplitN(literal, ";", 2)[0])
	if mime == "text/html" || (shorthand && literal == "html") {
		return mediaTypeHtml
	}
	if mime == "text/plain" || mime == "application/json" || (shorthand && (literal == "txt" || literal == "text" || literal == "json")) {
		return mediaTypeNonHtml
	}
	return mediaTypeUnknown
}

type responseChainResult struct {
	receiver *ast.Node
	typeOf   mediaType
	status   responseStatus
}

// statusArgument is the status `.status(first)` sets.
func statusArgument(first *ast.Node) responseStatus {
	if first == nil || !ast.IsNumericLiteral(first) {
		return responseStatus{kind: responseStatusUnknown}
	}
	number, ok := jskit.ToNumber(first.Text())
	if !ok {
		// Number(text) is NaN, which is a number that is not an integer.
		return responseStatus{kind: responseStatusNumber, number: math.NaN()}
	}
	return responseStatus{kind: responseStatusNumber, number: number}
}

// headerMediaType is the type a header setter gives the response, "" when it sets another header.
func headerMediaType(name *ast.Node, value *ast.Node) mediaType {
	if name == nil || !ast.IsStringLiteralLike(name) {
		return mediaTypeUnknown
	}
	if jskit.ToLowerCase(name.Text()) != "content-type" {
		return ""
	}
	return mediaTypeOf(value, false)
}

func responseChain(expression *ast.Node) responseChainResult {
	receiver := ast.SkipOuterExpressions(expression, ast.OEKAll)
	var typeOf mediaType
	var status responseStatus
	for ast.IsCallExpression(receiver) && ast.IsPropertyAccessExpression(tsx.Unreparse(receiver.Expression())) {
		callee := tsx.Unreparse(receiver.Expression())
		method := callee.Name().Text()
		if !responseChainMethods[method] || ast.IsOptionalChain(receiver) {
			break
		}
		arguments := astkit.Arguments(receiver)
		var first, second *ast.Node
		if len(arguments) > 0 {
			first = arguments[0]
		}
		if len(arguments) > 1 {
			second = arguments[1]
		}
		hasOther := false
		for _, argument := range arguments {
			if !ast.IsStringLiteralLike(argument) && !ast.IsNumericLiteral(argument) {
				hasOther = true
				break
			}
		}
		if hasOther {
			if typeOf == "" {
				typeOf = mediaTypeUnknown
			}
			if status.kind == responseStatusUndefined {
				status = responseStatus{kind: responseStatusUnknown}
			}
		} else if method == "status" {
			if status.kind == responseStatusUndefined {
				status = statusArgument(first)
			}
		} else if method == "type" || method == "contentType" {
			if typeOf == "" {
				typeOf = mediaTypeOf(first, true)
			}
		} else if typeOf == "" {
			typeOf = headerMediaType(first, second)
		}
		receiver = ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	}
	return responseChainResult{receiver: receiver, typeOf: typeOf, status: status}
}

func expressParameter(receiver *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	var parameter *ast.Node
	if symbol != nil {
		parameter = symbol.ValueDeclaration
	}
	if parameter == nil || !ast.IsParameterDeclaration(parameter) {
		return nil
	}
	handler := tsx.Parent(parameter)
	if !ast.IsFunctionLike(handler) {
		return nil
	}
	handlerParameters := tsx.Parameters(handler)
	if len(handlerParameters) < 2 || handlerParameters[1] != parameter {
		return nil
	}
	declared := securitybindings.DeclaredTypeImport(receiver, context.Checker)
	registration := tsx.Parent(handler)
	typeNode := tsx.DeclaredType(parameter)
	typed := typeNode != nil && ast.IsTypeReferenceNode(typeNode) &&
		declared != nil && declared.Module == "express" && declared.Exported != nil && *declared.Exported == "Response"
	if !typed {
		registered := ast.IsCallExpression(registration) && argumentsInclude(registration, handler)
		if registered {
			registrationCallee := tsx.Unreparse(registration.Expression())
			registered = ast.IsPropertyAccessExpression(registrationCallee) && routeMethods[registrationCallee.Name().Text()] &&
				securitybindingsexpress.IsExpressRegistration(registration, context)
		}
		if !registered {
			return nil
		}
	}
	bySymbol := responseWrites.InChecker(context.Checker, func() map[*ast.Symbol]bool { return map[*ast.Symbol]bool{} })
	written, known := bySymbol[symbol]
	if !known {
		written = taintpath.IsReassigned(handler, symbol, context.Checker, true, nil)
		bySymbol[symbol] = written
	}
	if written {
		return nil
	}
	return parameter
}

// Only inherit an unconditional header immediately before the sink. An intervening
// call or branch can replace the content type, including through an alias.
func precedingResponse(call *ast.Node, receiver *ast.Node, context *model.SecurityRuleContext) *responseChainResult {
	statement := tsx.Parent(call)
	if (!ast.IsExpressionStatement(statement) && !ast.IsReturnStatement(statement)) || !ast.IsBlock(tsx.Parent(statement)) {
		return nil
	}
	siblings := tsx.Statements(tsx.Parent(statement))
	position := -1
	for index, sibling := range siblings {
		if sibling == statement {
			position = index
			break
		}
	}
	if position < 1 {
		return nil
	}
	previous := siblings[position-1]
	if !ast.IsExpressionStatement(previous) {
		return nil
	}
	prior := responseChain(tsx.Unreparse(previous.Expression()))
	if ast.IsIdentifier(prior.receiver) && context.Checker.GetSymbolAtLocation(prior.receiver) == context.Checker.GetSymbolAtLocation(receiver) {
		return &prior
	}
	return nil
}

func refersToResponse(identifier *ast.Node, response *ast.Symbol, typeChecker *checker.Checker) bool {
	seen := map[*ast.Node]bool{}
	current := identifier
	for current != nil && ast.IsIdentifier(current) && !seen[current] {
		if typeChecker.GetSymbolAtLocation(current) == response {
			return true
		}
		seen[current] = true
		current = sharedmisc.ConstInitializer(current, typeChecker)
	}
	return false
}

func readsStatusCode(identifier *ast.Node) bool {
	receiver := sharedmisc.OutermostExpression(identifier)
	access := tsx.Parent(receiver)
	if (!ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access)) || tsx.Unreparse(access.Expression()) != receiver {
		return false
	}
	if name, ok := coresyntaxast.StaticMemberName(access); !ok || name != "statusCode" {
		return false
	}
	target := sharedmisc.OutermostExpression(access)
	return !ast.IsAssignmentTarget(target) && tsx.Parent(target).Kind != ast.KindDeleteExpression
}

func directHelperBody(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	if !ast.IsIdentifier(callee) {
		return nil
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(callee); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration != nil && ast.IsFunctionDeclaration(declaration) && declaration.AsFunctionDeclaration().AsteriskToken == nil {
		return declaration.Body()
	}
	initializer := sharedmisc.ConstInitializer(callee, typeChecker)
	if initializer != nil &&
		(ast.IsArrowFunction(initializer) || (ast.IsFunctionExpression(initializer) && initializer.AsFunctionExpression().AsteriskToken == nil)) {
		return initializer.Body()
	}
	return nil
}

func mayUseResponse(root *ast.Node, response *ast.Symbol, typeChecker *checker.Checker, checkHelpers bool) bool {
	changed := false
	relmisc.WalkNodes(root, func(node *ast.Node) bool {
		if ast.IsIdentifier(node) {
			changed = refersToResponse(node, response, typeChecker) && !readsStatusCode(node)
		} else if checkHelpers && ast.IsCallExpression(node) {
			// One directly invoked same-file helper can close over the response without passing it as an argument.
			body := directHelperBody(node, typeChecker)
			changed = body != nil && ast.GetSourceFileOfNode(body) == ast.GetSourceFileOfNode(root) &&
				mayUseResponse(body, response, typeChecker, false)
		}
		return changed
	}, nil)
	return changed
}

func sinkArgumentsMayChangeResponse(call *ast.Node, receiver *ast.Node, typeChecker *checker.Checker) bool {
	response := typeChecker.GetSymbolAtLocation(receiver)
	if response == nil {
		return true
	}
	for _, argument := range astkit.Arguments(call) {
		if mayUseResponse(argument, response, typeChecker, true) {
			return true
		}
	}
	return false
}

func hasNoBody(call *ast.Node, status responseStatus, method string) bool {
	if status.kind != responseStatusNumber || math.IsNaN(status.number) || math.IsInf(status.number, 0) || status.number != math.Trunc(status.number) {
		return false
	}
	// Express 4's two-argument send overload may supply its own status code.
	arguments := astkit.Arguments(call)
	if method == "send" && (len(arguments) != 1 || ast.IsSpreadElement(arguments[0])) {
		return false
	}
	// Node's end skips the body for these statuses. Express send also clears a 205 body.
	number := status.number
	return number == 204 || number == 304 || (number >= 100 && number < 200) || (number == 205 && method == "send")
}

// expressResponse is what expressResponseType returns: the parameter, and the media type (Type "" is undefined) and
// whether the response has no body.
type expressResponse struct {
	Parameter *ast.Node
	Type      mediaType
	NoBody    bool
}

// expressResponseType returns nil where the TS returns undefined.
func expressResponseType(call *ast.Node, context *model.SecurityRuleContext) *expressResponse {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || ast.IsOptionalChain(call) {
		return nil
	}
	chain := responseChain(tsx.Unreparse(callee.Expression()))
	if !ast.IsIdentifier(chain.receiver) {
		return nil
	}
	parameter := expressParameter(chain.receiver, context)
	if parameter == nil {
		return nil
	}
	var prior *responseChainResult
	if chain.typeOf == "" || chain.status.kind == responseStatusUndefined {
		prior = precedingResponse(call, chain.receiver, context)
	}
	media := chain.typeOf
	if media == "" && prior != nil {
		media = prior.typeOf
	}
	status := chain.status
	if status.kind == responseStatusUndefined && prior != nil {
		status = prior.status
	}
	// Arguments run after the chain and before send/end. A response reference can replace either setting.
	hasEvidence := media == mediaTypeHtml || media == mediaTypeNonHtml || status.kind == responseStatusNumber
	if hasEvidence && sinkArgumentsMayChangeResponse(call, chain.receiver, context.Checker) {
		return &expressResponse{Parameter: parameter}
	}
	return &expressResponse{Parameter: parameter, Type: media, NoBody: hasNoBody(call, status, callee.Name().Text())}
}
