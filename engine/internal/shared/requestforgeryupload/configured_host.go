// Port of lib/security/request-forgery/configured-host.ts.
//
// `https://${CONFIGURED_HOST}${requestPath}`: the scheme and host come from untainted values, and a
// request-derived value follows the host directly. Only a leading slash on that value keeps it out of
// the host, which this check does not prove, so the finding stays visible with a reason.
package requestforgeryupload

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
)

// isSchemePrefix is `/^https?:\/\/$/i.test(text)`. Spelled out because the `$` of the regular expression engine also
// accepts a final line feed, which JavaScript's does not.
func isSchemePrefix(text string) bool {
	lowered := jskit.ToLowerCase(text)
	return lowered == "http://" || lowered == "https://"
}

const ConfiguredHostReason = "The host comes from configuration and the request-derived value directly follows it. Confirm that value always starts with `/`."

func FollowsConfiguredHost(expression *ast.Node, context *model.SecurityRuleContext) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(value) {
		var initializer *ast.Node
		if symbol := context.Checker.GetSymbolAtLocation(value); symbol != nil {
			initializer = symbol.ValueDeclaration
		}
		if initializer == nil || !ast.IsVariableDeclaration(initializer) || initializer.Initializer() == nil {
			return false
		}
		if !coresyntaxast.HasBitFlag(initializer.Parent.Flags, ast.NodeFlagsConst) {
			return false
		}
		value = sharedmisc.UnwrapExpression(initializer.Initializer())
	}
	if !ast.IsTemplateExpression(value) || !isSchemePrefix(value.AsTemplateExpression().Head.Text()) {
		return false
	}
	hostConfigured := false
	for _, span := range value.AsTemplateExpression().TemplateSpans.Nodes {
		if context.Taint.Trace(span.Expression(), model.SinkKindURL, nil) != nil {
			return hostConfigured
		}
		hostConfigured = true
		// Literal text between the host and the request value could end the host.
		if span.AsTemplateSpan().Literal.Text() != "" {
			return false
		}
	}
	return false
}
