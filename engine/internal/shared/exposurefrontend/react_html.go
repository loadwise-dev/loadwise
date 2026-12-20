// Port of lib/security/exposure/react-html.ts.
package exposurefrontend

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// `<script type="application/ld+json" dangerouslySetInnerHTML=... />` carries data, but
// `JSON.stringify` leaves `</script>` intact, so data in it can still close the element.
const JsonScriptAdvice = "Escape `<` in the serialized JSON, for example with `.replace(/</g, \"\\\\u003c\")`, so the data cannot close the script element."

func IsJsonScript(attribute *ast.Node) bool {
	element := tsx.Parent(tsx.Parent(attribute))
	tagName := element.TagName()
	if !ast.IsIdentifier(tagName) || tagName.Text() != "script" {
		return false
	}
	for _, property := range element.Attributes().Properties() {
		if !ast.IsJsxAttribute(property) || !ast.IsIdentifier(property.Name()) || property.Name().Text() != "type" {
			continue
		}
		initializer := property.Initializer()
		if initializer != nil && ast.IsStringLiteral(initializer) && strings.Contains(initializer.Text(), "json") {
			return true
		}
	}
	return false
}

// Only generate the DOMPurify edit when this exact runtime import is visible at the sink.
func HasDomPurifyAt(attribute *ast.Node, typeChecker *checker.Checker) bool {
	binding := typeChecker.ResolveName("DOMPurify", attribute, ast.SymbolFlagsValue, true)
	var declaration *ast.Node
	if binding != nil && len(binding.Declarations) > 0 {
		declaration = binding.Declarations[0]
	}
	if declaration == nil || !ast.IsImportClause(declaration) || declaration.IsTypeOnly() {
		return false
	}
	if name := declaration.Name(); name == nil || name.Text() != "DOMPurify" {
		return false
	}
	specifier := tsx.Parent(declaration).ModuleSpecifier()
	return ast.IsStringLiteral(specifier) && specifier.Text() == "dompurify"
}
