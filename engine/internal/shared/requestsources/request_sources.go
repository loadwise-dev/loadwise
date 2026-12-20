// Port of lib/performance/analysis/request-sources.ts.
package requestsources

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	requestPayloadProperties = map[string]bool{"body": true, "query": true, "params": true, "files": true}
	requestReceivers         = jsre.MustCompile(`^(?:req|request|ctx\.request|context\.request|c\.req|event)$`, "")
	requestBodyReaders       = map[string]bool{"json": true, "formData": true, "text": true}
	httpClientMethods        = map[string]bool{"get": true, "post": true, "put": true, "patch": true, "request": true}
	httpClientNames          = jsre.MustCompile(`^(?:axios|got|ky|httpService|http|client|apiClient)$`, "i")
	whitespaceOrOptional     = jsre.MustCompile(`\s|\?`, "g")
)

// nodeText is node.getText(): the source text of the node without leading trivia.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// isLocalLiteral: `const req = { body: [1, 2] }` is a local value, not request input, whatever its receiver is named.
func isLocalLiteral(receiver *ast.Node, typeChecker *checker.Checker) bool {
	root := ast.SkipOuterExpressions(receiver, ast.OEKAll)
	for root.Kind == ast.KindPropertyAccessExpression {
		root = ast.SkipOuterExpressions(root.Expression(), ast.OEKAll)
	}
	if root.Kind != ast.KindIdentifier || typeChecker == nil {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(root)
	if symbol == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || declaration.Kind != ast.KindVariableDeclaration || declaration.Initializer() == nil {
		return false
	}
	initializer := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	return initializer.Kind == ast.KindObjectLiteralExpression || initializer.Kind == ast.KindArrayLiteralExpression
}

func hasRequestReceiverText(receiver *ast.Node) bool {
	stripped := whitespaceOrOptional.Replace(nodeText(receiver), func(match *jsre.Match) string { return "" })
	return requestReceivers.Test(stripped)
}

func IsRequestPayload(access *ast.Node, typeChecker *checker.Checker) bool {
	if access.Kind != ast.KindPropertyAccessExpression || !requestPayloadProperties[access.Name().Text()] {
		return false
	}
	if isLocalLiteral(access.Expression(), typeChecker) {
		return false
	}
	return hasRequestReceiverText(access.Expression())
}

func IsRequestBodyRead(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := call.Expression()
	return callee.Kind == ast.KindPropertyAccessExpression &&
		requestBodyReaders[callee.Name().Text()] &&
		!isLocalLiteral(callee.Expression(), typeChecker) &&
		hasRequestReceiverText(callee.Expression())
}

func IsHttpCall(call *ast.Node) bool {
	callee := call.Expression()
	if callee.Kind == ast.KindIdentifier {
		text := callee.Text()
		return text == "fetch" || text == "axios" || text == "got"
	}
	if callee.Kind != ast.KindPropertyAccessExpression || !httpClientMethods[callee.Name().Text()] {
		return false
	}
	receiver := callee.Expression()
	var receiverName string
	if receiver.Kind == ast.KindPropertyAccessExpression {
		receiverName = receiver.Name().Text()
	} else {
		receiverName = nodeText(receiver)
	}
	return httpClientNames.Test(receiverName)
}
