package quality

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	streamBridgeReason = "This call passes a web stream to Node's Readable.fromWeb. The web and Node declarations can describe the same stream differently."
	socketFlagReason   = "This server request only probes the TLS socket flag. The request type exposes a plain socket, which has no encrypted property."
	mockFactoryReason  = "This cast adapts a local mock factory behind an explicit environment flag. Check that the mock implements the operations its callers use."
)

// Resolve the binding at the cast so aliases work without mistaking a shadowing parameter for a Node API.
func castBinding(typeChecker *checker.Checker, identifier *ast.Node) *ast.Node {
	if typeChecker == nil || !ast.IsIdentifier(identifier) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return nil
	}
	return symbol.Declarations[0]
}

func castImport(typeChecker *checker.Checker, identifier *ast.Node, member string) string {
	binding := castBinding(typeChecker, identifier)
	if binding == nil || !ast.IsImportSpecifier(binding) || binding.PropertyNameOrName().Text() != member {
		return ""
	}
	if ast.IsTypeOnlyImportDeclaration(binding) && !ast.IsPartOfTypeNode(identifier) {
		return ""
	}
	declaration := tsx.FindAncestor(binding, ast.IsImportDeclaration)
	if declaration == nil || !ast.IsStringLiteral(declaration.ModuleSpecifier()) {
		return ""
	}
	return declaration.ModuleSpecifier().Text()
}

func interopCastReason(typeChecker func() *checker.Checker, assertion *ast.Node) string {
	outer := assertion
	for ast.IsParenthesizedExpression(outer.Parent) {
		outer = outer.Parent
	}
	parent := outer.Parent
	target := assertion.Type()
	value := doubleAssertedValue(assertion)
	if callsProperty(parent, "fromWeb") && len(parent.Arguments()) > 0 && parent.Arguments()[0] == outer &&
		ast.IsTypeReferenceNode(target) && callsProperty(value, "toReadableStream") {
		isolated := typeChecker()
		reader := castImport(isolated, parent.Expression().Expression(), "Readable")
		stream := castImport(isolated, target.AsTypeReferenceNode().TypeName, "ReadableStream")
		if strings.TrimPrefix(reader, "node:") == "stream" && strings.TrimPrefix(stream, "node:") == "stream/web" {
			return streamBridgeReason
		}
	}
	if socketFlagProbe(parent, target, value) && serverRequestSocket(typeChecker(), value.Expression()) {
		return socketFlagReason
	}
	if ast.IsReturnStatement(parent) && ast.IsArrowFunction(value) && ast.IsNewExpression(value.Body()) &&
		guardedMockFactory(parent, value.Body().Expression(), typeChecker) {
		return mockFactoryReason
	}
	return ""
}

// The switch can also be enabled outside tests. Only the direct return
// inside its positive branch gets context, never the production fallback.
func guardedMockFactory(statement, constructor *ast.Node, typeChecker func() *checker.Checker) bool {
	branch := statement
	if ast.IsBlock(statement.Parent) {
		branch = statement.Parent
	}
	guard := branch.Parent
	if !ast.IsIfStatement(guard) || guard.AsIfStatement().ThenStatement != branch || !ast.IsBinaryExpression(guard.Expression()) {
		return false
	}
	check := guard.Expression().AsBinaryExpression()
	flag := check.Left
	if check.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken || !ast.IsStringLiteral(check.Right) || check.Right.Text() != "true" ||
		!ast.IsPropertyAccessExpression(flag) || !strings.Contains("_"+flag.Name().Text()+"_", "_MOCK_") ||
		!isProcessMember(flag.Expression(), "env") || !ast.IsIdentifier(constructor) {
		return false
	}
	isolated := typeChecker()
	module := castImport(isolated, constructor, constructor.Text())
	return strings.HasPrefix(module, ".") && strings.HasSuffix(module, "/mock") &&
		coresyntaxast.IsUnshadowedGlobal(flag.Expression().Expression(), "process", isolated)
}

func socketFlagProbe(access, target, value *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != "encrypted" ||
		!ast.IsPropertyAccessExpression(value) || value.Name().Text() != "socket" ||
		!ast.IsTypeLiteralNode(target) || len(target.Members()) != 1 {
		return false
	}
	flag := target.Members()[0]
	if !ast.IsPropertySignatureDeclaration(flag) || !ast.IsIdentifier(flag.Name()) || flag.Name().Text() != "encrypted" ||
		flag.Type() == nil || flag.Type().Kind != ast.KindBooleanKeyword {
		return false
	}
	// On a plain socket the flag is absent. Only a truthiness check tolerates that.
	for ast.IsParenthesizedExpression(access.Parent) || ast.IsLogicalOrCoalescingBinaryExpression(access.Parent) {
		access = access.Parent
	}
	parent := access.Parent
	return ast.IsConditionalExpression(parent) && parent.AsConditionalExpression().Condition == access ||
		ast.IsIfStatement(parent) && parent.Expression() == access
}

func serverRequestSocket(typeChecker *checker.Checker, receiver *ast.Node) bool {
	context := ast.IsPropertyAccessExpression(receiver) && receiver.Name().Text() == "req"
	if context {
		receiver = receiver.Expression()
	}
	parameter := castBinding(typeChecker, receiver)
	if parameter == nil || !ast.IsParameterDeclaration(parameter) || parameter.Type() == nil || !ast.IsTypeReferenceNode(parameter.Type()) {
		return false
	}
	name := parameter.Type().AsTypeReferenceNode().TypeName
	if context {
		return castImport(typeChecker, name, "GetServerSidePropsContext") == "next"
	}
	return strings.TrimPrefix(castImport(typeChecker, name, "IncomingMessage"), "node:") == "http"
}
