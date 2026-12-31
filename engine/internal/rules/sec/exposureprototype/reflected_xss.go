// reflected-xss-response: request data interpolated into an HTML string that is sent back
// unescaped.
package exposureprototype

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/exposuremass"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ReflectedXssNamespace holds the reflected XSS checks. Every file of this package has its own table, so the name
// carries the file stem. Registered in register.go.
var ReflectedXssNamespace model.SecurityCheckModule

const reflectedXssRuleId = "reflected-xss-response"
const reflectedXssMessage = "`<source>` is placed into an HTML response without escaping. Escape it or return JSON."
const reflectedXssContextualReason = "Confirm the response is served as HTML and the value reaches it without HTML escaping."

var responseNames = map[string]bool{"res": true, "response": true, "reply": true}

type stringParts struct {
	values    []*ast.Node
	hasMarkup bool
}

func constStringInitializer(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	seen := map[*ast.Node]bool{}
	current := unwrap(expression)
	for ast.IsIdentifier(current) && !seen[current] {
		seen[current] = true
		next := sharedmisc.ConstInitializer(current, typeChecker)
		if next == nil {
			return nil
		}
		current = unwrap(next)
	}
	if ast.IsStringLiteralLike(current) || ast.IsTemplateExpression(current) ||
		(ast.IsBinaryExpression(current) && current.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken) {
		return current
	}
	return nil
}

// Whether any literal part of the template opens a tag.
func templateHasMarkup(template *ast.TemplateExpression) bool {
	if strings.Contains(template.Head.Text(), "<") {
		return true
	}
	for _, span := range template.TemplateSpans.Nodes {
		if strings.Contains(span.AsTemplateSpan().Literal.Text(), "<") {
			return true
		}
	}
	return false
}

// The parts of a string built by a template or `+`, and whether any literal part opens a tag. parts is nil and seen is
// nil for the first call, as the TS defaults.
func collectStringParts(expression *ast.Node, typeChecker *checker.Checker, parts *stringParts, seen map[*ast.Node]bool) *stringParts {
	collected := parts
	if collected == nil {
		collected = &stringParts{values: []*ast.Node{}}
	}
	if seen == nil {
		seen = map[*ast.Node]bool{}
	}
	node := unwrap(expression)
	if seen[node] {
		collected.values = append(collected.values, node)
		return collected
	}
	seen[node] = true
	if ast.IsTemplateExpression(node) {
		template := node.AsTemplateExpression()
		collected.hasMarkup = collected.hasMarkup || templateHasMarkup(template)
		for _, span := range template.TemplateSpans.Nodes {
			collectStringParts(span.Expression(), typeChecker, collected, seen)
		}
	} else if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		binary := node.AsBinaryExpression()
		collectStringParts(binary.Left, typeChecker, collected, seen)
		collectStringParts(binary.Right, typeChecker, collected, seen)
	} else if ast.IsStringLiteralLike(node) {
		collected.hasMarkup = collected.hasMarkup || strings.Contains(node.Text(), "<")
	} else if ast.IsIdentifier(node) {
		resolved := constStringInitializer(node, typeChecker)
		if resolved != nil {
			collectStringParts(resolved, typeChecker, collected, seen)
		} else {
			collected.values = append(collected.values, node)
		}
	} else {
		collected.values = append(collected.values, node)
	}
	return collected
}

func directRequestValue(value *ast.Node, response *ast.Node, typeChecker *checker.Checker) bool {
	responseParameters := tsx.Parameters(tsx.Parent(response))
	if len(responseParameters) == 0 || !ast.IsIdentifier(responseParameters[0].Name()) {
		return false
	}
	request := responseParameters[0]
	current := unwrap(value)
	seen := map[*ast.Node]bool{}
	for !seen[current] {
		seen[current] = true
		if ast.IsPropertyAccessExpression(current) {
			current = unwrap(current.Expression())
		} else if ast.IsElementAccessExpression(current) && ast.IsStringLiteralLike(tsx.Unreparse(current.AsElementAccessExpression().ArgumentExpression)) {
			current = unwrap(current.Expression())
		} else if ast.IsIdentifier(current) {
			if symbol := typeChecker.GetSymbolAtLocation(current); symbol != nil && symbol.ValueDeclaration == request {
				return true
			}
			initializer := sharedmisc.ConstInitializer(current, typeChecker)
			if initializer == nil {
				return false
			}
			current = unwrap(initializer)
		} else {
			return false
		}
	}
	return false
}

// Only a known HTML response supplies `isDirect`. A framework can still opt into contextual
// findings for bare text when the adapter or framework version determines its media type.
type HtmlResponse struct {
	IsDirect       func(value *ast.Node, traced *model.Trace) bool
	MarkupOptional bool
	ParameterModel *model.TaintParameterModel
}

// CheckBody takes a nil html when there is no known HTML response. Go has no default arguments, so callers pass
// allowContextual true explicitly.
func CheckBody(body *ast.Node, context *model.SecurityRuleContext, html *HtmlResponse, allowContextual bool) {
	parts := collectStringParts(body, context.Checker, nil, nil)
	if !parts.hasMarkup && !(html != nil && html.MarkupOptional) {
		return
	}
	var parameterModel *model.TaintParameterModel
	if html != nil {
		parameterModel = html.ParameterModel
	}
	var contextualValue *ast.Node
	var contextualTrace *model.Trace
	for _, value := range parts.values {
		traced := context.Taint.Trace(value, model.SinkKindHTML, parameterModel)
		if traced == nil {
			continue
		}
		if html != nil && html.IsDirect != nil && html.IsDirect(value, traced) {
			exposuremass.ReportTraced(context, model.TracedReport{Node: value, RuleID: reflectedXssRuleId, Message: strings.Replace(reflectedXssMessage, "<source>", traced.Label, 1), Trace: traced})
			return
		}
		if allowContextual && contextualTrace == nil {
			contextualValue, contextualTrace = value, traced
		}
	}
	if contextualTrace != nil {
		reason := reflectedXssContextualReason
		exposuremass.ReportTraced(context, model.TracedReport{Node: contextualValue, RuleID: reflectedXssRuleId, Message: strings.Replace(reflectedXssMessage, "<source>", contextualTrace.Label, 1), Trace: contextualTrace, ContextualReason: &reason})
	}
}

func reflectedXssCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	method, _ := secexposure.MethodName(call)
	body := astkit.Argument(call, 0)
	if body == nil || (method != "send" && method != "end") {
		return
	}
	response := expressResponseType(call, context)
	if response != nil && (response.NoBody || response.Type == mediaTypeNonHtml) {
		return
	}
	if method == "end" && (response == nil || response.Type != mediaTypeHtml) {
		// `response?.type !== 'html'` holds when there is no response, too.
		return
	}
	if response == nil {
		if root, _ := secexposure.ChainRootName(tsx.Unreparse(call.Expression())); !responseNames[root] {
			return
		}
	}
	var html *HtmlResponse
	if response != nil && response.Type == mediaTypeHtml {
		htmlResponse := response.Parameter
		html = &HtmlResponse{
			IsDirect: func(value *ast.Node, traced *model.Trace) bool {
				return traced.Hops == 0 && directRequestValue(value, htmlResponse, context.Checker)
			},
		}
	}
	CheckBody(body, context, html, method == "send")
}

// `ctx.body = '<p>' + ctx.query.name`
func reflectedXssCheckAssignment(node *ast.Node, context *model.SecurityRuleContext) {
	binary := node.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsToken {
		return
	}
	if isKoaResponseBody(unwrap(binary.Left), context.Checker) {
		CheckBody(tsx.Unreparse(binary.Right), context, nil, true)
	}
}

// isKoaResponseBody: `ctx.body` or `ctx.response.body`, unless ctx is proven to be something other than a Koa context.
func isKoaResponseBody(target *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(target) || target.Name().Text() != "body" {
		return false
	}
	receiver := unwrap(target.Expression())
	if ast.IsPropertyAccessExpression(receiver) && receiver.Name().Text() == "response" {
		receiver = unwrap(receiver.Expression())
	}
	return ast.IsIdentifier(receiver) && receiver.Text() == "ctx" && mayHoldKoaContext(receiver, typeChecker)
}

// mayHoldKoaContext follows aliases (`const ctx = context`) to a parameter or an initializer. Only a local object
// literal or the request model of another framework rules the context out: controllers read it from `this`
// (`const { ctx } = this`) and helpers receive it from a caller, so nothing at the declaration identifies it.
func mayHoldKoaContext(reference *ast.Node, typeChecker *checker.Checker) bool {
	seen := map[*ast.Node]bool{}
	for value := reference; ; {
		if ast.IsObjectLiteralExpression(value) {
			return false
		}
		if !ast.IsIdentifier(value) {
			return true
		}
		symbol := typeChecker.GetSymbolAtLocation(value)
		if symbol == nil || symbol.ValueDeclaration == nil || seen[symbol.ValueDeclaration] {
			return true
		}
		declaration := symbol.ValueDeclaration
		seen[declaration] = true
		if ast.IsParameterDeclaration(declaration) {
			source, decided := taintpath.ParameterSource(declaration, typeChecker, model.SinkKindHTML)
			return !decided || source != nil && source.Container == taintpath.KoaContext()
		}
		if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
			return true
		}
		value = unwrap(declaration.Initializer())
	}
}
