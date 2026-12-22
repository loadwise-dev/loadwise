// Port of lib/performance/collections/client-downloads.ts.
// whole-payload-in-memory for downloads through HTTP clients whose bodies are not typed as a fetch
// `Response`: axios and got with a buffer `responseType`, got's `.buffer()`, undici `request` bodies and ky.
package collectionslist

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/queryloopsrequest"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type ClientDownload struct {
	// Values is every expression that holds the whole body; each must only be written out.
	Values []*ast.Node
	Anchor *ast.Node
	// TextOnly: a text body counts only when it goes to a file or stream, as for fetch.
	TextOnly bool
	Message  string
}

var bodyReads = jskit.SetOf("arrayBuffer", "blob", "bytes", "text")

// Response fields that carry no payload; any other field (got's `rawBody`, for one) may hold it again.
var metadataFields = jskit.SetOf("status", "statusText", "statusCode", "statusMessage", "headers", "url")

const webStreamAdvice = "`await pipeline(Readable.fromWeb(response.body), createWriteStream(path))` (`node:stream`, `node:stream/promises`)."

func bufferedMessage(read string, advice string) string {
	return "`" + read + "` buffers the whole download in memory only to write it out again. Stream it: " + advice
}

// awaitedCall is the call an expression awaits, directly or through a `const`: `await got(url)` or `res` from
// `const res = await got(url)`. nil when undefined.
func awaitedCall(expression *ast.Node, context *rule.Context) *ast.Node {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(value) {
		if initializer := sharedmisc.ConstInitializer(value, context.Checker); initializer != nil {
			value = initializer
		}
	}
	if ast.IsAwaitExpression(value) {
		value = sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression()))
	}
	if ast.IsCallExpression(value) {
		return value
	}
	return nil
}

func resolver(context *rule.Context) queryloopsrequest.BindingResolver {
	return func(identifier *ast.Node) *model.ModuleBinding {
		return coresyntaxast.ResolveImportedBinding(identifier, context.Checker, nil)
	}
}

func isUndiciRequest(call *ast.Node, context *rule.Context) bool {
	described := queryloopsrequest.DescribeTimeoutCall(call, resolver(context))
	if described == nil || described.Library != model.HttpLibraryUndici {
		return false
	}
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if !ast.IsIdentifier(callee) {
		name, ok := coresyntaxast.StaticMemberName(callee)
		return ok && name == "request"
	}
	binding := coresyntaxast.ResolveImportedBinding(callee, context.Checker, nil)
	return binding != nil && binding.Exported != nil && *binding.Exported == "request"
}

// isUndiciBody: undici `request` bodies: `(await request(url)).body.text()`, `res.body` or a destructured `body`.
func isUndiciBody(receiver *ast.Node, context *rule.Context) bool {
	value := sharedmisc.UnwrapExpression(receiver)
	if ast.IsPropertyAccessExpression(value) {
		if value.Name().Text() != "body" {
			return false
		}
		response := awaitedCall(tsx.Unreparse(value.Expression()), context)
		return response != nil && isUndiciRequest(response, context)
	}
	if !ast.IsIdentifier(value) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(value)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if !ast.IsBindingElement(declaration) || declaration.Initializer() != nil {
		return false
	}
	boundName := declaration.PropertyName()
	if boundName == nil {
		boundName = declaration.Name()
	}
	if context.NodeText(boundName) != "body" {
		return false
	}
	variable := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsVariableDeclaration(variable) || tsx.Parent(variable).Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	if variable.Initializer() == nil {
		return false
	}
	response := awaitedCall(variable.Initializer(), context)
	return response != nil && isUndiciRequest(response, context)
}

// bodyReadDownload: `ky(url).arrayBuffer()`, `ky(url)['arrayBuffer']()`, `got(url).buffer()` and undici
// `body.arrayBuffer()`.
func bodyReadDownload(call *ast.Node, access *ast.Node, context *rule.Context) *ClientDownload {
	read, ok := coresyntaxast.StaticMemberName(access)
	if !ok || len(tsx.Arguments(call)) != 0 {
		return nil
	}
	download := func(advice string) *ClientDownload {
		var anchor *ast.Node
		if ast.IsPropertyAccessExpression(access) {
			anchor = access.Name()
		} else {
			anchor = access.AsElementAccessExpression().ArgumentExpression
		}
		return &ClientDownload{
			Values:   []*ast.Node{call},
			Anchor:   anchor,
			TextOnly: read == "text",
			Message:  bufferedMessage(read+"()", advice),
		}
	}
	if read == "buffer" || read == "text" {
		request := sharedmisc.UnwrapExpression(tsx.Unreparse(access.Expression()))
		if ast.IsCallExpression(request) {
			if described := queryloopsrequest.DescribeTimeoutCall(request, resolver(context)); described != nil && described.Library == model.HttpLibraryGot {
				return download("`await pipeline(got.stream(url), createWriteStream(path))` (`node:stream/promises`).")
			}
		}
	}
	if !bodyReads[read] {
		return nil
	}
	response := awaitedCall(tsx.Unreparse(access.Expression()), context)
	if response != nil && requestsql.IsKyCall(response, context.Checker) {
		return download(webStreamAdvice)
	}
	if isUndiciBody(tsx.Unreparse(access.Expression()), context) {
		return download("`await pipeline(body, createWriteStream(path))` (`node:stream/promises`); the body is already a Node stream.")
	}
	return nil
}

// bodyFieldReads are the expressions that read the body field of an awaited response: `(await call).data`,
// `res.data` or a destructured `data`. nil when the response is used in a way the rule cannot follow.
func bodyFieldReads(response *ast.Node, field string, context *rule.Context) []*ast.Node {
	for ast.IsParenthesizedExpression(tsx.Parent(response)) {
		response = tsx.Parent(response)
	}
	holder := tsx.Parent(response)
	if ast.IsPropertyAccessExpression(holder) && holder.Name().Text() == field {
		return []*ast.Node{holder}
	}
	if !ast.IsVariableDeclaration(holder) || tsx.Parent(holder).Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	scope := ast.GetSourceFileOfNode(holder).AsNode()
	if ast.IsIdentifier(holder.Name()) {
		reads := []*ast.Node{}
		for _, use := range coresyntaxast.ReferencesOf(holder.Name(), scope, context.Checker) {
			useParent := tsx.Parent(use)
			if !ast.IsPropertyAccessExpression(useParent) || tsx.Unreparse(useParent.Expression()) != use {
				return nil
			}
			name := useParent.Name().Text()
			if name == field {
				reads = append(reads, useParent)
			} else if !metadataFields[name] {
				return nil
			}
		}
		return reads
	}
	if !ast.IsObjectBindingPattern(holder.Name()) {
		return nil
	}
	// fieldName is undefined (false) for a rest element.
	fieldName := func(candidate *ast.Node) (string, bool) {
		if candidate.AsBindingElement().DotDotDotToken != nil {
			return "", false
		}
		boundName := candidate.PropertyName()
		if boundName == nil {
			boundName = candidate.Name()
		}
		return context.NodeText(boundName), true
	}
	elements := holder.Name().Elements()
	for _, candidate := range elements {
		name, named := fieldName(candidate)
		if named && name == field {
			continue
		}
		if !metadataFields[name] {
			return nil
		}
	}
	var element *ast.Node
	for _, candidate := range elements {
		if name, named := fieldName(candidate); named && name == field {
			element = candidate
			break
		}
	}
	if element == nil || !ast.IsIdentifier(element.Name()) {
		return nil
	}
	return coresyntaxast.ReferencesOf(element.Name(), scope, context.Checker)
}

// bufferResponseType: `responseType: 'arraybuffer'` (axios) or `'buffer'` (got), in options written inline or held
// in a `const` whose `responseType` the file never writes. nil when undefined.
func bufferResponseType(options *ast.Node, expected string, context *rule.Context) *ast.Node {
	var value *ast.Node
	if options != nil {
		value = sharedmisc.UnwrapExpression(options)
	}
	if value != nil && ast.IsIdentifier(value) {
		value = queryloopsrequest.UnchangedOptionsLiteral(value, []string{"responseType"}, context.Checker)
	}
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return nil
	}
	property, unknown := coresyntaxast.EffectiveProperty(value, "responseType", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown || !ast.IsPropertyAssignment(property) {
		return nil
	}
	typeValue := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
	if ast.IsStringLiteralLike(typeValue) && typeValue.Text() == expected {
		return property
	}
	return nil
}

// responseTypeDownload: `await axios.get(url, { responseType: 'arraybuffer' })` and
// `await got(url, { responseType: 'buffer' })`.
func responseTypeDownload(call *ast.Node, context *rule.Context) *ClientDownload {
	// Only awaited responses can reach bodyFieldReads. Avoid resolving imports for unrelated calls.
	awaited := call
	for ast.IsParenthesizedExpression(tsx.Parent(awaited)) {
		awaited = tsx.Parent(awaited)
	}
	if !ast.IsAwaitExpression(tsx.Parent(awaited)) {
		return nil
	}
	described := queryloopsrequest.DescribeCall(call, func(receiver *ast.Node) bool { return requestsql.IsDefaultAxios(receiver, context) }, nil)
	isAxios := described != nil && described.Library == model.HttpLibraryAxios
	var client *model.HttpCallDescription
	if isAxios {
		client = described
	} else if got := queryloopsrequest.DescribeTimeoutCall(call, resolver(context)); got != nil && got.Library == model.HttpLibraryGot {
		client = got
	}
	if client == nil {
		return nil
	}
	expected, field, advice := "buffer", "body", "`await pipeline(got.stream(url), createWriteStream(path))` (`node:stream/promises`)."
	if isAxios {
		expected, field, advice = "arraybuffer", "data", "request `responseType: 'stream'` and `await pipeline(response.data, createWriteStream(path))`."
	}
	var optionsArgument *ast.Node
	arguments := tsx.Arguments(call)
	if client.OptionsIndex >= 0 && client.OptionsIndex < len(arguments) {
		optionsArgument = arguments[client.OptionsIndex]
	}
	property := bufferResponseType(optionsArgument, expected, context)
	if property == nil {
		return nil
	}
	values := bodyFieldReads(tsx.Parent(awaited), field, context)
	if len(values) == 0 {
		return nil
	}
	return &ClientDownload{Values: values, Anchor: property, TextOnly: false, Message: bufferedMessage(context.NodeText(property), advice)}
}

// ClientDownloadsClientDownload is `clientDownload` of client-downloads.ts; nil when the call is no download.
func ClientDownloadsClientDownload(call *ast.Node, context *rule.Context) *ClientDownload {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if ast.IsPropertyAccessExpression(callee) || ast.IsElementAccessExpression(callee) {
		if download := bodyReadDownload(call, callee, context); download != nil {
			return download
		}
	}
	return responseTypeDownload(call, context)
}
