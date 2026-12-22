// Port of lib/security/exposure/reflected-xss-frameworks.ts.
// reflected-xss-response for Hono, the Web `Response`, h3 and NestJS: request data placed into markup
// that these frameworks send back as HTML.
package secexposureunit

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/exposureprototype"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// mediaType is `'html' | 'other'`; "" is undefined. combineContentTypes also yields mediaTypeAmbiguous.
type mediaType string

const (
	mediaTypeHtml      mediaType = "html"
	mediaTypeOther     mediaType = "other"
	mediaTypeAmbiguous mediaType = "ambiguous"
)

// h3 1.x sends a returned string as `text/html`; 2.x sends it as `text/plain`, so a plain `h3` import
// stays contextual. Nitro 2 (and Nuxt) bundle h3 1.x.
// h3Modules of reflected-xss-frameworks.ts.
var reflectedXssFrameworksH3Modules = []string{"h3", "nitropack", "nitropack/runtime", "#imports"}

// h3HandlerFactories of reflected-xss-frameworks.ts.
var reflectedXssFrameworksH3HandlerFactories = []string{"defineEventHandler", "eventHandler"}

var h3SingleHeaderSetters = []string{"setHeader", "setResponseHeader"}
var h3HeaderChanges = []string{
	"setHeader", "setResponseHeader",
	"setHeaders",
	"setResponseHeaders",
	"appendHeader",
	"appendHeaders",
	"appendResponseHeader",
	"appendResponseHeaders",
	"defaultContentType",
	"clearResponseHeaders",
	"removeResponseHeader",
}
var nestRouteDecorators = []string{"Get", "Post", "Put", "Patch", "Delete", "All", "Head", "Options", "Search"}

// These send something other than the returned value, or hand the response to the method.
var nestOtherResponses = []string{"Render", "Redirect", "Sse"}
var nestResponseParameters = []string{"Res", "Response"}

// HTTP media types use the RFC 9110 token grammar for both names. The class holds a backtick, so the pattern is
// spelled in pieces.
var mediaTypeToken = jsre.MustCompile(`^[a-z0-9!#$%&'*+.^_`+"`"+`|~-]+\/[a-z0-9!#$%&'*+.^_`+"`"+`|~-]+$`, "")

func mediaTypeOf(value *ast.Node) mediaType {
	if value == nil {
		return ""
	}
	literal := unwrap(value)
	if literal == nil || !ast.IsStringLiteralLike(literal) {
		return ""
	}
	essence, _, _ := strings.Cut(literal.Text(), ";")
	media := jskit.ToLowerCase(jskit.Trim(essence))
	if !mediaTypeToken.Test(media) {
		return ""
	}
	if media == "text/html" {
		return mediaTypeHtml
	}
	return mediaTypeOther
}

// The value is the traced request read itself, a field of it, or an immutable alias, with no call in
// between that could escape it.
func isDirectSource(value *ast.Node, traced *model.Trace, typeChecker *checker.Checker) bool {
	if traced.Hops != 0 || traced.Whole {
		return false
	}
	current := unwrap(value)
	seen := map[*ast.Node]bool{}
	for !seen[current] {
		seen[current] = true
		if current == traced.SourceNode {
			return true
		}
		if ast.IsPropertyAccessExpression(current) {
			current = unwrap(current.Expression())
		} else if ast.IsElementAccessExpression(current) && ast.IsStringLiteralLike(tsx.Unreparse(current.AsElementAccessExpression().ArgumentExpression)) {
			current = unwrap(current.Expression())
		} else if ast.IsIdentifier(current) {
			if symbol := typeChecker.GetSymbolAtLocation(current); symbol != nil && symbol.ValueDeclaration == traced.SourceNode {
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

// Hono's `html` tagged template and JSX escape what they interpolate.
func isEscapingMarkup(node *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsTaggedTemplateExpression(node) {
		tag := coresyntaxast.ImportedMember(node.AsTaggedTemplateExpression().Tag, typeChecker)
		return tag != nil && tag.Module == "hono/html" && tag.Exported != nil && *tag.Exported == "html"
	}
	return ast.IsJsxElement(node) || ast.IsJsxSelfClosingElement(node) || ast.IsJsxFragment(node)
}

// A sink that always sends HTML: request data in it needs no literal markup around it. The parameterModel is nil
// when TypeScript omits it.
func checkHtmlBody(body *ast.Node, context *model.SecurityRuleContext, parameterModel *model.TaintParameterModel) {
	if body == nil {
		return
	}
	value := unwrap(body)
	if isEscapingMarkup(value, context.Checker) {
		return
	}
	if ast.IsTaggedTemplateExpression(value) {
		exposureprototype.CheckBody(value.AsTaggedTemplateExpression().Template, context, &exposureprototype.HtmlResponse{
			MarkupOptional: true,
			ParameterModel: parameterModel,
		}, true)
		return
	}
	exposureprototype.CheckBody(value, context, &exposureprototype.HtmlResponse{
		IsDirect: func(value *ast.Node, traced *model.Trace) bool {
			return isDirectSource(value, traced, context.Checker)
		},
		MarkupOptional: true,
		ParameterModel: parameterModel,
	}, true)
}

// `c` in `app.get('/', (c) => …)` or a parameter typed as Hono's `Context`. isHonoContext of
// reflected-xss-frameworks.ts.
func reflectedXssFrameworksIsHonoContext(receiver *ast.Node, typeChecker *checker.Checker) bool {
	node := unwrap(receiver)
	if !ast.IsIdentifier(node) {
		return false
	}
	typed := securitybindings.DeclaredTypeImport(node, typeChecker)
	if typed != nil && typed.Module == "hono" && typed.Exported != nil && *typed.Exported == "Context" {
		return true
	}
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsParameterDeclaration(declaration) {
		return false
	}
	parameters := tsx.Parameters(tsx.Parent(declaration))
	return len(parameters) > 0 && parameters[0] == declaration && requestsources.IsHonoHandler(tsx.Parent(declaration))
}

// h3Export is the export name a callee resolves to; ok is false for undefined.
func h3Export(callee *ast.Node, typeChecker *checker.Checker) (exported string, ok bool) {
	node := unwrap(callee)
	if ast.IsIdentifier(node) {
		binding := securitybindings.ImportedFrom(node, typeChecker)
		if binding != nil && slices.Contains(reflectedXssFrameworksH3Modules, binding.Module) && binding.Exported != nil {
			return *binding.Exported, true
		}
		return "", false
	}
	member, hasMember := coresyntaxast.StaticMemberName(node)
	if !hasMember || member == "" ||
		(member != "send" && !slices.Contains(reflectedXssFrameworksH3HandlerFactories, member) && !slices.Contains(h3HeaderChanges, member)) {
		return "", false
	}
	binding := coresyntaxast.ImportedMember(node, typeChecker)
	if binding != nil && slices.Contains(reflectedXssFrameworksH3Modules, binding.Module) && binding.Exported != nil {
		return *binding.Exported, true
	}
	return "", false
}

func h3ContentTypeChanges(handler *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	var changes []*ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node != handler && ast.IsFunctionLike(node) {
			return
		}
		if ast.IsCallExpression(node) {
			exported, ok := h3Export(node.Expression(), typeChecker)
			if ok && exported != "" && slices.Contains(h3HeaderChanges, exported) {
				name := unwrap(astkit.Argument(node, 1))
				unrelatedHeader := (slices.Contains(h3SingleHeaderSetters, exported) || exported == "appendHeader" || exported == "appendResponseHeader") &&
					name != nil &&
					ast.IsStringLiteralLike(name) &&
					jskit.ToLowerCase(name.Text()) != "content-type"
				if !unrelatedHeader {
					changes = append(changes, node)
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(handler)
	return changes
}

func h3ReturnMediaType(handler *ast.Node, returned *ast.Node, changes []*ast.Node, typeChecker *checker.Checker) mediaType {
	body := tsx.Unreparse(handler.Body())
	if len(changes) != 1 || body == nil || !ast.IsBlock(body) {
		return ""
	}
	change := changes[0]
	statement := tsx.Parent(change)
	returnStatement := tsx.Parent(returned)
	if !ast.IsExpressionStatement(statement) ||
		tsx.Parent(statement) != body ||
		tsx.Parent(returnStatement) != body ||
		!ast.IsReturnStatement(returnStatement) ||
		tsx.Start(ast.GetSourceFileOfNode(statement), statement) >= tsx.Start(ast.GetSourceFileOfNode(returnStatement), returnStatement) {
		return ""
	}
	header, hasHeader := h3Export(change.Expression(), typeChecker)
	event := astkit.Argument(change, 0)
	name := astkit.Argument(change, 1)
	value := astkit.Argument(change, 2)
	parameters := tsx.Parameters(handler)
	if !hasHeader || header == "" || !slices.Contains(h3SingleHeaderSetters, header) || event == nil || len(parameters) == 0 {
		return ""
	}
	symbol := typeChecker.GetSymbolAtLocation(unwrap(event))
	if symbol == nil || symbol.ValueDeclaration != parameters[0] ||
		name == nil || !ast.IsStringLiteralLike(name) || jskit.ToLowerCase(name.Text()) != "content-type" {
		return ""
	}
	return mediaTypeOf(value)
}

func checkContextualReturn(returned *ast.Node, context *model.SecurityRuleContext) {
	valueType := context.Checker.GetTypeAtLocation(unwrap(returned))
	knownText := valueType.Flags()&checker.TypeFlagsStringLike != 0
	exposureprototype.CheckBody(returned, context, &exposureprototype.HtmlResponse{MarkupOptional: knownText}, true)
}

// h3HandlerFunction returns nil when TypeScript returns undefined.
func h3HandlerFunction(argument *ast.Node, typeChecker *checker.Checker) *ast.Node {
	handler := unwrap(argument)
	if handler != nil && ast.IsIdentifier(handler) {
		if symbol := typeChecker.GetSymbolAtLocation(handler); symbol != nil && symbol.ValueDeclaration != nil && ast.IsFunctionDeclaration(symbol.ValueDeclaration) {
			return symbol.ValueDeclaration
		}
		handler = unwrap(sharedmisc.ConstInitializer(handler, typeChecker))
	}
	if handler != nil && (ast.IsArrowFunction(handler) || ast.IsFunctionExpression(handler)) {
		return handler
	}
	return nil
}

func checkH3Handler(call *ast.Node, context *model.SecurityRuleContext) {
	handler := h3HandlerFunction(astkit.Argument(call, 0), context.Checker)
	if handler == nil {
		return
	}
	changes := h3ContentTypeChanges(handler, context.Checker)
	for _, returned := range queryloopsguard.ReturnedExpressions(handler) {
		media := h3ReturnMediaType(handler, returned, changes, context.Checker)
		if media == mediaTypeHtml {
			checkHtmlBody(returned, context, nil)
		} else if media != mediaTypeOther {
			checkContextualReturn(returned, context)
		}
	}
}

// ReflectedXssFrameworksCheckCall is checkCall of reflected-xss-frameworks.ts.
func ReflectedXssFrameworksCheckCall(call *ast.Node, context *model.SecurityRuleContext) {
	callee := unwrap(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "html" {
		if reflectedXssFrameworksIsHonoContext(callee.Expression(), context.Checker) {
			checkHtmlBody(astkit.Argument(call, 0), context, nil)
		} else if parameterModel := NamedHonoParameterModel(callee.Expression(), context.Checker); parameterModel != nil {
			checkHtmlBody(astkit.Argument(call, 0), context, parameterModel)
		}
		return
	}
	exported, ok := h3Export(callee, context.Checker)
	if ok && exported == "send" && mediaTypeOf(astkit.Argument(call, 2)) == mediaTypeHtml {
		checkHtmlBody(astkit.Argument(call, 1), context, nil)
	} else if ok && exported != "" && slices.Contains(reflectedXssFrameworksH3HandlerFactories, exported) {
		checkH3Handler(call, context)
	}
}

func combineContentTypes(values []mediaType) mediaType {
	if len(values) > 1 && slices.ContainsFunc(values, func(value mediaType) bool { return value != mediaTypeOther }) {
		return mediaTypeAmbiguous
	}
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func objectContentTypeKeys(headers *ast.Node) []string {
	var keys []string
	pending := []*ast.Node{headers}
	for index := 0; index < len(pending); index++ {
		for _, property := range pending[index].Properties() {
			key, hasKey := coresyntaxast.StaticPropertyName(property.Name(), nil)
			if hasKey && jskit.ToLowerCase(key) == "content-type" && !slices.Contains(keys, key) {
				keys = append(keys, key)
			}
			if !ast.IsSpreadAssignment(property) {
				continue
			}
			spread := unwrap(property.Expression())
			if ast.IsObjectLiteralExpression(spread) {
				pending = append(pending, spread)
			}
		}
	}
	return keys
}

func headerMediaType(headers *ast.Node) mediaType {
	if headers == nil {
		return ""
	}
	literal := unwrap(headers)
	if literal == nil {
		return ""
	}
	if ast.IsArrayLiteralExpression(literal) {
		return tupleHeaderMediaType(literal)
	}
	if !ast.IsObjectLiteralExpression(literal) {
		return ""
	}
	var values []mediaType
	for _, key := range objectContentTypeKeys(literal) {
		property, _ := coresyntaxast.EffectiveProperty(literal, key, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
		if property != nil && ast.IsPropertyAssignment(property) {
			values = append(values, mediaTypeOf(property.Initializer()))
		} else {
			values = append(values, "")
		}
	}
	return combineContentTypes(values)
}

// tupleContentTypeValue returns nil when TypeScript returns undefined.
func tupleContentTypeValue(entry *ast.Node) *ast.Node {
	pair := unwrap(entry)
	if !ast.IsArrayLiteralExpression(pair) || len(pair.Elements()) != 2 {
		return nil
	}
	key := unwrap(pair.Elements()[0])
	if ast.IsStringLiteralLike(key) && jskit.ToLowerCase(key.Text()) == "content-type" {
		return pair.Elements()[1]
	}
	return nil
}

func tupleHeaderMediaType(headers *ast.Node) mediaType {
	var matches []mediaType
	pending := []*ast.Node{headers}
	for index := 0; index < len(pending); index++ {
		for _, entry := range pending[index].Elements() {
			var spread *ast.Node
			if ast.IsSpreadElement(entry) {
				spread = unwrap(entry.Expression())
			}
			if spread != nil && ast.IsArrayLiteralExpression(spread) {
				pending = append(pending, spread)
				continue
			}
			if value := tupleContentTypeValue(entry); value != nil {
				matches = append(matches, mediaTypeOf(value))
			}
		}
	}
	return combineContentTypes(matches)
}

// CheckNew is checkNew of reflected-xss-frameworks.ts.
func CheckNew(node *ast.Node, context *model.SecurityRuleContext) {
	if !coresyntaxast.IsUnshadowedGlobal(unwrap(node.Expression()), "Response", context.Checker) {
		return
	}
	body := astkit.Argument(node, 0)
	init := astkit.Argument(node, 1)
	options := unwrap(init)
	if body == nil || options == nil || !ast.IsObjectLiteralExpression(options) {
		return
	}
	headers, _ := coresyntaxast.EffectiveProperty(options, "headers", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if headers == nil || !ast.IsPropertyAssignment(headers) {
		return
	}
	media := headerMediaType(headers.Initializer())
	if media == mediaTypeHtml {
		checkHtmlBody(body, context, nil)
	} else if media == mediaTypeAmbiguous {
		checkContextualReturn(body, context)
	}
}

// nestDecoratorCall is what nestDecorator returns: the decorator's name and its arguments.
type nestDecoratorCall struct {
	name      string
	arguments []*ast.Node
}

// nestDecorator returns nil when TypeScript returns undefined.
func nestDecorator(decorator *ast.Node, typeChecker *checker.Checker) *nestDecoratorCall {
	expression := tsx.Unreparse(decorator.Expression())
	if !ast.IsCallExpression(expression) || !ast.IsIdentifier(tsx.Unreparse(expression.Expression())) {
		return nil
	}
	callee := tsx.Unreparse(expression.Expression())
	binding := securitybindings.ImportedFrom(callee, typeChecker)
	if binding == nil || binding.Module != "@nestjs/common" {
		return nil
	}
	name := callee.Text()
	if binding.Exported != nil {
		name = *binding.Exported
	}
	return &nestDecoratorCall{name: name, arguments: tsx.Arguments(expression)}
}

// `@Res({ passthrough: true })` still lets NestJS send the returned value. defined is false for undefined.
func isPassthrough(options *ast.Node, typeChecker *checker.Checker) (passthrough bool, defined bool) {
	if options == nil {
		return false, true
	}
	value := unwrap(options)
	if ast.IsIdentifier(value) {
		symbol := typeChecker.GetSymbolAtLocation(value)
		if symbol == nil || symbol.ValueDeclaration == nil {
			return false, false
		}
		declaration := symbol.ValueDeclaration
		if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
			return false, false
		}
		references := coresyntaxast.ReferencesOf(declaration.Name(), ast.GetSourceFileOfNode(declaration).AsNode(), typeChecker)
		if slices.ContainsFunc(references, func(reference *ast.Node) bool { return reference != value }) {
			return false, false
		}
	}
	literal := value
	if ast.IsIdentifier(value) {
		literal = sharedmisc.ConstInitializer(value, typeChecker)
	}
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return false, false
	}
	property, unknown := coresyntaxast.EffectiveProperty(literal, "passthrough", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil && !unknown {
		return false, true
	}
	if unknown || !ast.IsPropertyAssignment(property) {
		return false, false
	}
	enabled := unwrap(property.Initializer())
	switch enabled.Kind {
	case ast.KindTrueKeyword:
		return true, true
	case ast.KindFalseKeyword:
		return false, true
	}
	return false, false
}

// nestContentType is the content type a NestJS route method declares: `html` or `other` from a literal `@Header`,
// "" (undefined) with no `@Header` or a computed value, and sendsReturn false (TypeScript `false`) when the method is
// not a route that sends its return value.
func nestContentType(method *ast.Node, typeChecker *checker.Checker) (contentType mediaType, sendsReturn bool) {
	var decorators []*nestDecoratorCall
	for _, decorator := range method.Decorators() {
		decorators = append(decorators, nestDecorator(decorator, typeChecker))
	}
	if !slices.ContainsFunc(decorators, func(decorator *nestDecoratorCall) bool {
		return decorator != nil && slices.Contains(nestRouteDecorators, decorator.name)
	}) {
		return "", false
	}
	if slices.ContainsFunc(decorators, func(decorator *nestDecoratorCall) bool {
		return decorator != nil && slices.Contains(nestOtherResponses, decorator.name)
	}) {
		return "", false
	}
	unknownPassthrough := false
	for _, parameter := range tsx.Parameters(method) {
		for _, decorator := range parameter.Decorators() {
			nest := nestDecorator(decorator, typeChecker)
			if nest == nil {
				continue
			}
			methodBody := method.Body()
			if nest.name == "Next" && methodBody != nil && ast.IsIdentifier(parameter.Name()) &&
				len(coresyntaxast.ReferencesOf(parameter.Name(), methodBody, typeChecker)) > 0 {
				return "", false
			}
			if !slices.Contains(nestResponseParameters, nest.name) {
				continue
			}
			var firstArgument *ast.Node
			if len(nest.arguments) > 0 {
				firstArgument = tsx.Unreparse(nest.arguments[0])
			}
			passthrough, defined := isPassthrough(firstArgument, typeChecker)
			if defined && !passthrough {
				return "", false
			}
			if !defined {
				unknownPassthrough = true
			}
		}
	}
	var declared mediaType
	for _, decorator := range decorators {
		if decorator == nil || decorator.name != "Header" || len(decorator.arguments) == 0 {
			continue
		}
		name := unwrap(decorator.arguments[0])
		if name != nil && ast.IsStringLiteralLike(name) && jskit.ToLowerCase(name.Text()) == "content-type" {
			var value *ast.Node
			if len(decorator.arguments) > 1 {
				value = decorator.arguments[1]
			}
			declared = mediaTypeOf(value)
		}
	}
	if declared == mediaTypeHtml && unknownPassthrough {
		return "", true
	}
	return declared, true
}

// A NestJS route that returns a string: Express sends it as HTML unless `@Header` says otherwise, and
// the Fastify adapter sends it as plain text, so only an explicit HTML header is reported by default.
// ReflectedXssFrameworksCheckReturn is checkReturn of reflected-xss-frameworks.ts. The statement is a
// ReturnStatement.
func ReflectedXssFrameworksCheckReturn(statement *ast.Node, context *model.SecurityRuleContext) {
	returned := tsx.Unreparse(statement.Expression())
	if returned == nil {
		return
	}
	method := tsx.FindAncestor(tsx.Parent(statement), ast.IsFunctionLike)
	if method == nil || !ast.IsMethodDeclaration(method) {
		return
	}
	contentType, sendsReturn := nestContentType(method, context.Checker)
	if !sendsReturn {
		return
	}
	if contentType == mediaTypeHtml {
		checkHtmlBody(returned, context, nil)
	} else if contentType == "" {
		checkContextualReturn(returned, context)
	}
}
