package requestnode2

import (
	"net/netip"
	"net/url"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/queryloopsrequest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Restrict the proof to a complete list read, a fresh accumulator, a loop
// and its return. Extra statements could truncate the list or pace the GETs.
func readsExternalList(call, loop *ast.Node, context *rule.Context) bool {
	if !ast.IsForOfStatement(loop) || !ast.IsBlock(loop.Parent) || !ast.IsFunctionLike(loop.Parent.Parent) ||
		!ast.IsBlock(loop.Statement()) || !ast.IsIdentifier(loop.AsForInOrOfStatement().Expression) {
		return false
	}
	outer, body := tsx.Statements(loop.Parent), tsx.Statements(loop.Statement())
	if len(outer) != 4 || outer[2] != loop || !ast.IsReturnStatement(outer[3]) || len(body) != 2 || !ast.IsExpressionStatement(body[1]) {
		return false
	}
	list, output, result := singleHTTPConst(outer[0]), singleHTTPConst(outer[1]), singleHTTPConst(body[0])
	item := singleHTTPConst(loop.Initializer())
	if list == nil || output == nil || item == nil || result == nil || !ast.IsIdentifier(item.Name()) ||
		!ast.IsIdentifier(output.Name()) || !ast.IsArrayLiteralExpression(output.Initializer()) || len(output.Initializer().Elements()) != 0 ||
		!sameHTTPBinding(output.Name(), outer[3].Expression(), context) || !sameHTTPBinding(responseName(list), loop.AsForInOrOfStatement().Expression, context) {
		return false
	}
	source := jsonGET(list.Initializer(), context)
	if source == nil || jsonGET(result.Initializer(), context) != call || !externalListURL(source.Arguments()[0], call.Arguments()[0], item.Name(), context) {
		return false
	}
	appendCall := body[1].Expression()
	if !ast.IsCallExpression(appendCall) || len(appendCall.Arguments()) != 1 || !ast.IsPropertyAccessExpression(appendCall.Expression()) {
		return false
	}
	method, argument := appendCall.Expression(), appendCall.Arguments()[0]
	if ast.IsSpreadElement(argument) {
		argument = argument.Expression()
	}
	return method.Name().Text() == "push" && sameHTTPBinding(output.Name(), method.Expression(), context) &&
		sameHTTPBinding(responseName(result), argument, context)
}

func singleHTTPConst(statement *ast.Node) *ast.Node {
	list := statement
	if ast.IsVariableStatement(statement) {
		list = statement.AsVariableStatement().DeclarationList
	}
	if !ast.IsVariableDeclarationList(list) || list.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	declarations := list.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 || (list != statement && declarations[0].Initializer() == nil) {
		return nil
	}
	return declarations[0]
}

// Only plain destructuring paths. A default or rest binding can supply a
// different list or run arbitrary work during each iteration.
func responseName(declaration *ast.Node) *ast.Node {
	name := declaration.Name()
	for ast.IsObjectBindingPattern(name) && len(name.Elements()) == 1 {
		element := name.Elements()[0]
		if !ast.IsBindingElement(element) || element.Initializer() != nil || element.AsBindingElement().DotDotDotToken != nil ||
			element.PropertyName() != nil && ast.IsComputedPropertyName(element.PropertyName()) {
			return nil
		}
		name = element.Name()
	}
	return name
}

func sameHTTPBinding(name, use *ast.Node, context *rule.Context) bool {
	if name == nil || use == nil || !ast.IsIdentifier(name) || !ast.IsIdentifier(use) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(name)
	return symbol != nil && symbol == context.Checker.GetSymbolAtLocation(use)
}

func jsonGET(value *ast.Node, context *rule.Context) *ast.Node {
	if !ast.IsAwaitExpression(value) {
		return nil
	}
	parse := value.Expression()
	if !ast.IsCallExpression(parse) || len(parse.Arguments()) != 0 || !ast.IsPropertyAccessExpression(parse.Expression()) ||
		parse.Expression().Name().Text() != "json" {
		return nil
	}
	response := ast.SkipOuterExpressions(parse.Expression().Expression(), ast.OEKAll)
	if !ast.IsAwaitExpression(response) {
		return nil
	}
	request := response.Expression()
	if !ast.IsCallExpression(request) || !queryloopsrequest.IsGlobalFetch(request.Expression(), context) {
		return nil
	}
	args := request.Arguments()
	if len(args) == 1 || len(args) == 2 && readOnlyOptions(args[1], context) {
		return request
	}
	return nil
}

func readOnlyOptions(options *ast.Node, context *rule.Context) bool {
	if !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, option := range options.Properties() {
		if !ast.IsPropertyAssignment(option) || ast.IsComputedPropertyName(option.Name()) {
			return false
		}
		value := option.Initializer()
		switch option.Name().Text() {
		case "method":
			if !ast.IsStringLiteralLike(value) || value.Text() != "GET" {
				return false
			}
		case "headers":
			if !ast.IsObjectLiteralExpression(value) {
				return false
			}
			for _, header := range value.Properties() {
				if !ast.IsPropertyAssignment(header) || ast.IsComputedPropertyName(header.Name()) {
					return false
				}
				// Arbitrary headers may impose a size cap, such as Range.
				switch strings.ToLower(header.Name().Text()) {
				case "accept", "authorization", "content-type", "api-key", "x-api-key", "x-key":
				default:
					return false
				}
				field := header.Initializer()
				if ast.IsStringLiteralLike(field) {
					continue
				}
				if !ast.IsIdentifier(field) {
					return false
				}
				symbol := context.Checker.GetSymbolAtLocation(field)
				if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsParameterDeclaration(symbol.ValueDeclaration) ||
					symbol.ValueDeclaration.Parent != tsx.FindAncestor(options, ast.IsFunctionLike) || context.Checker.GetTypeAtLocation(field).Flags()&checker.TypeFlagsString == 0 {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func externalListURL(source, target, item *ast.Node, context *rule.Context) bool {
	if !ast.IsStringLiteralLike(source) || !ast.IsTemplateExpression(target) {
		return false
	}
	endpoint, err := url.Parse(source.Text())
	if err != nil || endpoint.Scheme != "https" || endpoint.User != nil || !externalListHost(endpoint.Hostname()) {
		return false
	}
	// Permit boolean filters, but never page sizes or dynamic query values.
	query, err := url.ParseQuery(endpoint.RawQuery)
	if err != nil {
		return false
	}
	for _, values := range query {
		if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
			return false
		}
	}
	template := target.AsTemplateExpression()
	spans := template.TemplateSpans.Nodes
	if len(spans) != 1 || strings.Contains(template.Head.Text(), "#") || !strings.HasPrefix(template.Head.Text(), "https://"+endpoint.Host+"/") {
		return false
	}
	key := spans[0].AsTemplateSpan().Expression
	return ast.IsPropertyAccessExpression(key) && key.Name().Text() == "id" && sameHTTPBinding(item, key.Expression(), context)
}

func externalListHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	// Fetch also accepts noncanonical numeric hosts such as 127.1 and 0x7f000001.
	lastLabel := host[strings.LastIndexByte(host, '.')+1:]
	if !strings.Contains(host, ":") && len(lastLabel) > 0 && (lastLabel[0] < '0' || lastLabel[0] > '9') {
		return true
	}
	address, err := netip.ParseAddr(host)
	address = address.Unmap()
	return err == nil && !address.IsLoopback() && !address.IsUnspecified()
}
