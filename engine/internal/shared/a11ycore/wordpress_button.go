package a11ycore

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// createInterpolateElement supplies the translated children of the button
// placeholder. Require a direct map entry and literal text for that same tag.
func wordpressButtonText(button *ast.Node, typeChecker *checker.Checker) bool {
	if typeChecker == nil {
		return false
	}
	property := button.Parent
	for property != nil && ast.IsParenthesizedExpression(property) {
		property = property.Parent
	}
	if property == nil || !ast.IsPropertyAssignment(property) || !ast.IsIdentifier(property.Name()) ||
		property.Name().Text() != "button" || !ast.IsObjectLiteralExpression(property.Parent) {
		return false
	}
	mapping := property.Parent
	args := wordpressCall(mapping.Parent, typeChecker, "@wordpress/element", "createInterpolateElement")
	if len(args) != 2 || args[1] != mapping {
		return false
	}
	return wordpressMessageNamesButton(args[0], typeChecker)
}

func wordpressMessageNamesButton(message *ast.Node, typeChecker *checker.Checker) bool {
	if formatted := wordpressCall(message, typeChecker, "@wordpress/i18n", "sprintf"); len(formatted) > 0 {
		message = formatted[0]
	}
	translated := wordpressCall(message, typeChecker, "@wordpress/i18n", "__")
	if len(translated) == 0 || !ast.IsStringLiteralLike(translated[0]) {
		return false
	}
	text := translated[0].Text()
	// A repeated placeholder can also render an unnamed, self-closing button.
	if strings.Count(text, "<button") != 1 {
		return false
	}
	_, rest, opened := strings.Cut(text, "<button>")
	label, _, closed := strings.Cut(rest, "</button>")
	return opened && closed && strings.TrimSpace(label) != "" && !strings.ContainsAny(label, "<%")
}

func wordpressCall(call *ast.Node, typeChecker *checker.Checker, module, name string) []*ast.Node {
	if call == nil || !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) || call.Expression().Text() != name {
		return nil
	}
	binding := coresyntaxast.ResolveImportedBinding(call.Expression(), typeChecker, nil)
	if binding == nil || binding.Module != module || binding.Exported == nil || *binding.Exported != name {
		return nil
	}
	return tsx.Arguments(call)
}
