package coresuspicious

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// String methods that return for every string receiver when their arguments are strings or numbers. `repeat`,
// `padEnd`, `normalize` and `localeCompare` are left out because some string or number arguments make them throw.
var infallibleStringMethods = map[string]bool{
	"at": true, "charAt": true, "charCodeAt": true, "codePointAt": true, "concat": true, "endsWith": true,
	"includes": true, "indexOf": true, "lastIndexOf": true, "replace": true, "replaceAll": true,
	"slice": true, "split": true, "startsWith": true, "substring": true, "toLowerCase": true, "toString": true,
	"toUpperCase": true, "trim": true, "trimEnd": true, "trimStart": true,
}

func hasOnlyFlags(value *checker.Type, flags checker.TypeFlags) bool {
	if !value.IsUnion() {
		return value.Flags()&flags != 0
	}
	for _, member := range value.Types() {
		if member.Flags()&flags == 0 {
			return false
		}
	}
	return true
}

// isParsedURL recognises `const url = new URL(text)` and a direct `new URL(text)`.
func isParsedURL(context *rule.Context, expression *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if value.Kind == ast.KindIdentifier {
		value = sharedmisc.ConstInitializer(value, context.Checker)
	}
	return value != nil && value.Kind == ast.KindNewExpression &&
		coresyntaxast.IsUnshadowedGlobal(expressionOf(value), "URL", context.Checker)
}

// `const { name }: Shape = JSON.parse(text)`: the declared type is a claim about the text, not a fact. Without a
// declared type the parsed value is `any` or `unknown`, and only a check in the code gives it a narrower type.
func isOnlyDeclaredText(context *rule.Context, receiver *ast.Node) bool {
	root := receiver
	for root.Kind == ast.KindPropertyAccessExpression || root.Kind == ast.KindElementAccessExpression {
		root = expressionOf(root)
	}
	if root.Kind != ast.KindIdentifier {
		return true
	}
	symbol := sharedmisc.SymbolOf(root, context.Checker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return true
	}
	declaration := tsx.FindAncestor(symbol.ValueDeclaration, ast.IsVariableDeclaration)
	if declaration == nil {
		return false
	}
	// A loop variable or one that is set later: what it holds is not visible here.
	if declaration.Initializer() == nil {
		return true
	}
	if !containsParser(tsx.Unreparse(declaration.Initializer())) {
		return false
	}
	return parsesJson(tsx.Unreparse(declaration.Initializer())) &&
		context.Checker.GetTypeAtLocation(symbol.ValueDeclaration.Name()).Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) == 0
}

func parsesJson(value *ast.Node) bool {
	found := false
	walkNodes(value, func(node *ast.Node) bool {
		found = found || node.Kind == ast.KindCallExpression && strings.Join(coreresource2.CalleeNames(node), ".") == "JSON.parse"
		return false
	})
	return found
}

// cannotFail reports a built-in string or URL method that returns whatever the parsed text was. Arguments are
// calls of their own to the caller, so only their types matter here.
func cannotFail(context *rule.Context, call *ast.Node) bool {
	if context.Checker == nil || call.Kind != ast.KindCallExpression {
		return false
	}
	callee := expressionOf(call)
	if callee.Kind != ast.KindPropertyAccessExpression {
		return false
	}
	receiver, method := expressionOf(callee), callee.Name().Text()
	if isParsedURL(context, receiver) {
		return method == "toString" || method == "toJSON"
	}
	if !infallibleStringMethods[method] || !hasOnlyFlags(context.Checker.GetTypeAtLocation(receiver), checker.TypeFlagsStringLike) || isOnlyDeclaredText(context, receiver) {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		if !hasOnlyFlags(context.Checker.GetTypeAtLocation(tsx.Unreparse(argument)), checker.TypeFlagsStringLike|checker.TypeFlagsNumberLike) {
			return false
		}
	}
	return true
}
