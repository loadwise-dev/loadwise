package depsexposure

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindingsexpress"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var headerSetters = map[string]bool{"setHeader": true, "header": true, "set": true, "append": true}

const maxAliasDepth = 5

var filenameParameterPattern = jsre.MustCompile(`^\s*filename\*?\s*=(.*)$`, "is")
var openQuotePattern = jsre.MustCompile(`^"(?:[^"\\]|\\.)*$`, "")

// contentDispositionPart is one element of `(string | Expression)[]`: literal text, or the expression of a value
// (node is nil for text).
type contentDispositionPart struct {
	text string
	node *ast.Node
}

func parts(expression *ast.Node, context *rule.Context, depth int) []contentDispositionPart {
	value := securitybindings.StripExpression(expression)
	if ast.IsStringLiteralLike(value) {
		return []contentDispositionPart{{text: value.Text()}}
	}
	if ast.IsTemplateExpression(value) {
		template := value.AsTemplateExpression()
		result := []contentDispositionPart{{text: template.Head.Text()}}
		for _, span := range template.TemplateSpans.Nodes {
			result = append(result,
				contentDispositionPart{node: span.Expression()},
				contentDispositionPart{text: span.AsTemplateSpan().Literal.Text()})
		}
		return result
	}
	if depth < maxAliasDepth && ast.IsBinaryExpression(value) &&
		value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		binary := value.AsBinaryExpression()
		return append(parts(binary.Left, context, depth+1), parts(binary.Right, context, depth+1)...)
	}
	if depth < maxAliasDepth && ast.IsIdentifier(value) {
		initializer := injection.InitializerOf(value, context.Checker)
		if initializer != nil && ast.GetSourceFileOfNode(initializer) == ast.GetSourceFileOfNode(value) {
			initialParts := parts(initializer, context, depth+1)
			if slices.ContainsFunc(initialParts, func(part contentDispositionPart) bool { return part.node == nil }) {
				return initialParts
			}
		}
	}
	return []contentDispositionPart{{node: value}}
}

// A semicolon inside a preceding quoted parameter does not begin another parameter.
func currentParameter(prefix string) string {
	quoted := false
	start := 0
	for index := 0; index < len(prefix); index++ {
		if quoted && prefix[index] == '\\' {
			index++
		} else if prefix[index] == '"' {
			quoted = !quoted
		} else if !quoted && prefix[index] == ';' {
			start = index + 1
		}
	}
	return prefix[start:]
}

func ContentDispositionCheck(call *ast.Node, context *rule.Context) {
	callee := securitybindings.StripExpression(call.Expression())
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 || !ast.IsPropertyAccessExpression(callee) || !headerSetters[callee.Name().Text()] {
		return
	}
	name, value := arguments[0], arguments[1]
	headerName := parts(name, context, 0)
	var headerNameText strings.Builder
	for _, part := range headerName {
		if part.node != nil {
			return
		}
		headerNameText.WriteString(part.text)
	}
	if jskit.ToLowerCase(headerNameText.String()) != "content-disposition" {
		return
	}
	securityContext := securityContextOf(context)
	if !securitybindingsexpress.IsHttpResponse(tsx.Unreparse(callee.Expression()), securityContext) {
		return
	}

	prefix := ""
	for _, part := range parts(value, context, 0) {
		if part.node == nil {
			prefix += part.text
			continue
		}
		if parameter := filenameParameterPattern.Exec(currentParameter(prefix)); parameter != nil {
			rest, _ := parameter.Group(1)
			filename := jskit.TrimStart(rest)
			openQuote := openQuotePattern.Test(filename)
			alreadyClosed := strings.HasPrefix(filename, `"`) && !openQuote
			var trace *model.Trace
			if !alreadyClosed {
				trace = securityContext.Taint.Trace(part.node, model.SinkKindHeader, nil)
			}
			if trace != nil {
				reason := "Review filename parameter encoding and any validation performed before this response."
				injection.ReportTraced(securityContext, model.TracedReport{
					Node:             part.node,
					RuleID:           "raw-content-disposition-filename",
					Message:          "Request data is inserted into a raw Content-Disposition filename parameter. Use a disposition builder or a framework attachment API.",
					Trace:            trace,
					ContextualReason: &reason,
				})
				return
			}
		}
		prefix += "x"
	}
}
