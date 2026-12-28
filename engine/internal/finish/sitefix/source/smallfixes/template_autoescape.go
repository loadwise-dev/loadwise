package smallfixes

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const autoescapeNote = "Every value this engine renders is HTML-escaped again, so a template that prints trusted markup, or HTML escaped earlier, shows visible tags or doubled entities. Check each view, and mark trusted values individually (`| safe` in nunjucks and swig, triple braces in Handlebars)."

func autoescapeFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	property := fixkit.Ancestor(input.Node, ast.IsPropertyAssignment)
	if property == nil || !ast.IsIdentifier(property.Name()) {
		return nil
	}
	option := property.Name().Text()
	var disablingKind ast.Kind
	var replacement string
	switch option {
	case "autoescape":
		disablingKind = ast.KindFalseKeyword
		replacement = "true"
	case "noEscape":
		disablingKind = ast.KindTrueKeyword
		replacement = "false"
	default:
		return nil
	}
	value := ast.SkipOuterExpressions(property.Initializer(), ast.OEKAll)
	if value == nil || value.Kind != disablingKind {
		return nil
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{fixkit.ReplaceNode(source, value, replacement)},
		RequiresReview: true,
		Note:           autoescapeNote,
	}
}
