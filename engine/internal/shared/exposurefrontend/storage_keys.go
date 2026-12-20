// Port of lib/security/exposure/storage-keys.ts.
// Which storage keys name a credential, for frontend-storage-secret-token and for postMessage payloads.
package exposurefrontend

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var sensitiveKeyWords = jsre.MustCompile(`(?:^|[^a-z0-9])(?:token|jwt|secret|password|passwd|api_?key|credentials?|bearer|private_?key)(?:$|[^a-z0-9])`, "")
var nonSecretKeyWords = jsre.MustCompile(`csrf|xsrf|cursor|page|theme|design|consent|device|analytics`, "")
var camelCaseBoundary = jsre.MustCompile(`([a-z0-9])([A-Z])`, "g")

func literalKeyText(node *ast.Node, typeChecker *checker.Checker) (string, bool) {
	value := secexposure.UnwrapAwaited(node)
	if ast.IsTemplateExpression(value) {
		template := value.AsTemplateExpression()
		parts := []string{template.Head.Text()}
		for _, span := range template.TemplateSpans.Nodes {
			parts = append(parts, span.AsTemplateSpan().Literal.Text())
		}
		return strings.Join(parts, "_"), true
	}
	valueType := typeChecker.GetTypeAtLocation(value)
	if valueType.Flags()&checker.TypeFlagsStringLiteral != 0 {
		if text, ok := valueType.AsLiteralType().Value().(string); ok {
			return text, true
		}
	}
	return "", false
}

// `authToken` -> `auth_token`, so the words of a camelCase key can be matched.
func isSensitiveKey(key string) bool {
	normalized := jskit.ToLowerCase(camelCaseBoundary.Replace(key, func(match *jsre.Match) string {
		before, _ := match.Group(1)
		after, _ := match.Group(2)
		return before + "_" + after
	}))
	return sensitiveKeyWords.Test(normalized) && !nonSecretKeyWords.Test(normalized)
}

// Only a `const` keeps its narrowed type across calls, so a mutable read or an awaited value is never trusted.
func isConstEmptyString(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(node) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	nodeType := typeChecker.GetTypeAtLocation(node)
	if nodeType.Flags()&checker.TypeFlagsStringLiteral == 0 {
		return false
	}
	text, ok := nodeType.AsLiteralType().Value().(string)
	return ok && text == ""
}

// `setItem('authToken', value)` -> 'authToken'; nil when the key is not a credential or the
// stored value is an empty string, which clears it.
func StoredCredentialKey(call *ast.Node, typeChecker *checker.Checker) *string {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	key, ok := literalKeyText(arguments[0], typeChecker)
	if !ok || key == "" || !isSensitiveKey(key) {
		return nil
	}
	var stored *ast.Node
	if len(arguments) > 1 {
		stored = secexposure.UnwrapAwaited(arguments[1])
	}
	if stored != nil && ast.IsStringLiteralLike(stored) && stored.Text() == "" {
		return nil
	}
	if stored != nil && isConstEmptyString(stored, typeChecker) {
		return nil
	}
	return &key
}
