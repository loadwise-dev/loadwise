// Port of lib/security/request-forgery/ssrf-client.ts.
package requestforgeryrootcookie

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// clientStyle is how a client's calls take a URL: see `clients`.
type clientStyle string

const (
	clientStyleURL       clientStyle = "url"
	clientStyleMethodURL clientStyle = "method-url"
	clientStyleOptions   clientStyle = "options"
)

// clientCallRecord is ClientCall of ssrf-client.ts: a call to a known HTTP client. method is "" when the client
// itself is called (undefined in TypeScript); defaults is nil when undefined.
type clientCallRecord struct {
	module   string
	method   string
	defaults *ast.Node
}

var verbMethods = map[string]bool{
	"get": true, "post": true, "put": true, "patch": true, "delete": true,
	"head": true, "options": true, "request": true, "stream": true,
}
var clientPropertyMethods = map[string]bool{
	"get": true, "post": true, "put": true, "patch": true, "delete": true,
	"head": true, "options": true, "request": true, "stream": true, "fetch": true, "default": true,
}

// clients maps a module to how its calls take a URL: 'url' (first argument, a URL or a config object),
// 'method-url' (the method name first, as `needle('get', url)`), or 'options' (a URL or an
// http.request options object).
var clients = map[string]clientStyle{
	"axios":                  clientStyleURL,
	"got":                    clientStyleURL,
	"ky":                     clientStyleURL,
	"node-fetch":             clientStyleURL,
	"cross-fetch":            clientStyleURL,
	"isomorphic-fetch":       clientStyleURL,
	"undici":                 clientStyleURL,
	"superagent":             clientStyleURL,
	"needle":                 clientStyleMethodURL,
	"http":                   clientStyleOptions,
	"https":                  clientStyleOptions,
	"@nestjs/axios":          clientStyleURL,
	"request":                clientStyleURL,
	"request-promise":        clientStyleURL,
	"request-promise-native": clientStyleURL,
	"postman-request":        clientStyleURL,
}

// createdClient: `const api = axios.create(...)`, so `api.get(url)` is recognised without installed types.
func createdClient(receiver *ast.Node, method string, context *model.SecurityRuleContext) *clientCallRecord {
	node := strip(receiver)
	var declaration *ast.Node
	if ast.IsIdentifier(node) {
		declaration = astkit.ValueDeclaration(node, context.Checker)
	}
	initializer := node
	if declaration != nil && ast.IsVariableDeclaration(declaration) {
		initializer = strip(declaration.Initializer())
	}
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return nil
	}
	callee := strip(expressionOf(initializer))
	if !ast.IsPropertyAccessExpression(callee) || (callee.Name().Text() != "create" && callee.Name().Text() != "extend") {
		return nil
	}
	root := strip(expressionOf(callee))
	var binding *model.ModuleBinding
	if ast.IsIdentifier(root) {
		binding = securitybindings.ImportedFrom(root, context.Checker)
	}
	if binding != nil && clients[binding.Module] == clientStyleURL {
		return &clientCallRecord{module: binding.Module, method: method, defaults: argumentAt(initializer, 0)}
	}
	return nil
}

// clientCall is { module, method } for a call to a known HTTP client, or nil.
func clientCall(call *ast.Node, context *model.SecurityRuleContext) *clientCallRecord {
	if len(astkit.Arguments(call)) == 0 {
		return nil
	}
	callee := strip(expressionOf(call))
	if ast.IsIdentifier(callee) && callee.Text() == "fetch" && coresyntaxast.IsGlobalIdentifier(callee, context.Checker) {
		return &clientCallRecord{module: "fetch"}
	}
	if ast.IsPropertyAccessExpression(callee) {
		if !clientPropertyMethods[callee.Name().Text()] {
			return nil
		}
		if created := createdClient(expressionOf(callee), callee.Name().Text(), context); created != nil {
			return created
		}
	} else if ast.IsIdentifier(callee) || ast.IsCallExpression(callee) {
		if created := createdClient(callee, "", context); created != nil {
			return created
		}
	}
	library := context.LibraryCall(call)
	if library == nil || library.Module == nil {
		return nil
	}
	if _, known := clients[*library.Module]; !known {
		return nil
	}
	// A namespace call (`https.get`) names the export; a default or instance call names the method. A
	// whole required module (`const got = require('got'); got(url)`) is the client itself.
	calledItself := library.Exported != nil && (*library.Exported == "default" || *library.Exported == "*")
	method := ""
	if library.Method != nil {
		method = *library.Method
	} else if !calledItself && library.Exported != nil {
		method = *library.Exported
	}
	return &clientCallRecord{module: *library.Module, method: method}
}
