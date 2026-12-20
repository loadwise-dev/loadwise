// Port of lib/security/request-forgery/open-redirect-host-lead.ts.
// The values of a redirect target that decide where it points. Request data later in the target, such as a path
// remainder or a query string after a value read from the database, cannot move the redirect to another site, so
// only request data in these positions confirms an open redirect.
package injectionrequestforgery

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// Text before a value that still leaves the value to name the host: nothing, a slash, or a scheme and slashes.
var hostOpenPrefix = jsre.MustCompile(`^(?:[a-z][a-z0-9+.-]*:)?\/{0,2}$`, "i")

const maximumConstHops = 8

// concatenatedPart is `string | Expression`: literal text, or an expression.
type concatenatedPart struct {
	isText bool
	text   string
	node   *ast.Node
}

// concatenatedParts: the parts of a template or `+` chain in order: literal text or an expression. ok is false where
// the TypeScript returns undefined.
func concatenatedParts(value *ast.Node) (parts []concatenatedPart, ok bool) {
	if ast.IsTemplateExpression(value) {
		template := value.AsTemplateExpression()
		parts = []concatenatedPart{{isText: true, text: template.Head.Text()}}
		for _, span := range template.TemplateSpans.Nodes {
			templateSpan := span.AsTemplateSpan()
			parts = append(parts, concatenatedPart{node: templateSpan.Expression}, concatenatedPart{isText: true, text: templateSpan.Literal.Text()})
		}
		return parts, true
	}
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		binary := value.AsBinaryExpression()
		left := strip(binary.Left)
		right := strip(binary.Right)
		leftParts, leftAssembled := concatenatedParts(left)
		if !leftAssembled {
			leftParts = []concatenatedPart{partOf(left)}
		}
		rightParts, rightAssembled := concatenatedParts(right)
		if !rightAssembled {
			rightParts = []concatenatedPart{partOf(right)}
		}
		return append(append([]concatenatedPart{}, leftParts...), rightParts...), true
	}
	return nil, false
}

func isComposite(value *ast.Node) bool {
	if ast.IsConditionalExpression(value) {
		return true
	}
	_, assembled := concatenatedParts(value)
	return assembled
}

func partOf(value *ast.Node) concatenatedPart {
	if ast.IsStringLiteralLike(value) {
		return concatenatedPart{isText: true, text: value.Text()}
	}
	return concatenatedPart{node: value}
}

func hostLeads(target *ast.Node, typeChecker *checker.Checker, hops int) []*ast.Node {
	value := strip(target)
	if hops < maximumConstHops && ast.IsIdentifier(value) {
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		// A const that is not built by concatenation or a condition is its own lead, traced as it is used.
		if initializer != nil && isComposite(strip(initializer)) {
			return hostLeads(initializer, typeChecker, hops+1)
		}
	}
	if ast.IsConditionalExpression(value) {
		conditional := value.AsConditionalExpression()
		return append(hostLeads(conditional.WhenTrue, typeChecker, hops), hostLeads(conditional.WhenFalse, typeChecker, hops)...)
	}
	parts, assembled := concatenatedParts(value)
	if !assembled {
		return []*ast.Node{value}
	}
	prefix := ""
	for _, part := range parts {
		if part.isText {
			prefix += part.text
			if !hostOpenPrefix.Test(prefix) {
				return []*ast.Node{}
			}
			continue
		}
		return hostLeads(part.node, typeChecker, hops)
	}
	return []*ast.Node{}
}

// RequestDecidesTarget is true when request data a link or cross-site form sets reaches a position that decides the
// redirect's site. The caller has already found such data in the whole target, so a target that is its own lead
// qualifies.
func RequestDecidesTarget(target *ast.Node, context *model.SecurityRuleContext) bool {
	whole := strip(target)
	for _, lead := range hostLeads(target, context.Checker, 0) {
		if lead == whole {
			return true
		}
		trace := context.Taint.Trace(lead, model.SinkKindURL, nil)
		if trace != nil && taintpath.IsThirdPartyControllable(trace) {
			return true
		}
	}
	return false
}
