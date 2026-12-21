// Port of lib/security/site-fixes/jwt.ts.
package secexposure

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	jwtExpiryPlaceholder   = "expiresIn: '15m'"
	jwtExpiryNote          = "The 15 minute lifetime is a placeholder: set it from how long this token may stay valid, and check that clients refresh or re-authenticate when it ends. Tokens already issued keep their old lifetime. Only an object-literal payload is edited: jsonwebtoken rejects `expiresIn` for a string payload."
	jwtNoneNote            = "Unsigned tokens are no longer accepted by this algorithm list. Check that nothing still issues or sends tokens with the none algorithm."
	jsonwebtokenOptionsIdx = 2
	nestJwtOptionsIdx      = 1
)

func isPlainObjectLiteral(literal *ast.Node) bool {
	for _, prop := range literal.Properties() {
		if ast.IsSpreadAssignment(prop) {
			return false
		}
		if name := prop.Name(); name != nil && ast.IsComputedPropertyName(name) {
			return false
		}
	}
	return true
}

func jwtOptionsIndexFor(source *ast.SourceFile, call *ast.Node) (int, bool) {
	libraries := map[string]bool{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node == nil {
			return
		}
		if ast.IsImportDeclaration(node) {
			decl := node.AsImportDeclaration()
			if (decl.ImportClause == nil || !decl.ImportClause.IsTypeOnly()) && ast.IsStringLiteral(decl.ModuleSpecifier) {
				libraries[decl.ModuleSpecifier.Text()] = true
			}
		}
		if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "require" {
			args := tsx.Arguments(node)
			if len(args) == 1 && ast.IsStringLiteral(args[0]) {
				libraries[args[0].Text()] = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
	usesJsonwebtoken := libraries["jsonwebtoken"]
	usesNest := libraries["@nestjs/jwt"]
	if usesJsonwebtoken == usesNest {
		return 0, false
	}
	name, ok := callsyntax.CalleeName(call, callsyntax.SkipOuterExpressions)
	if !ok {
		return 0, false
	}
	if usesJsonwebtoken {
		if name == "sign" {
			return jsonwebtokenOptionsIdx, true
		}
		return 0, false
	}
	if name == "sign" || name == "signAsync" {
		return nestJwtOptionsIdx, true
	}
	return 0, false
}

func jwtExpiryFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil {
		return nil
	}
	optionsIndex, ok := jwtOptionsIndexFor(source, call)
	if !ok {
		return nil
	}
	args := tsx.Arguments(call)
	if len(args) < optionsIndex {
		return nil
	}
	payload := callsyntax.SkipOuterExpressions(args[0])
	if !ast.IsObjectLiteralExpression(payload) || !isPlainObjectLiteral(payload) {
		return nil
	}
	if len(args) == optionsIndex {
		return &sitefix.Result{
			Edits:          []sitefix.Edit{fixkit.AddOptionsArgument(source, call, jwtExpiryPlaceholder)},
			RequiresReview: true,
			Note:           jwtExpiryNote,
		}
	}
	options := callsyntax.SkipOuterExpressions(args[optionsIndex])
	hasCallback := optionsIndex == jsonwebtokenOptionsIdx &&
		len(args) == optionsIndex+2 &&
		ast.IsObjectLiteralExpression(options) &&
		!ast.IsSpreadElement(args[optionsIndex+1])
	if len(args) > optionsIndex+1 && !hasCallback {
		return nil
	}
	if ast.IsObjectLiteralExpression(options) && isPlainObjectLiteral(options) {
		return &sitefix.Result{
			Edits:          []sitefix.Edit{fixkit.AddProperty(source, options, jwtExpiryPlaceholder)},
			RequiresReview: true,
			Note:           jwtExpiryNote,
		}
	}
	if optionsIndex == jsonwebtokenOptionsIdx && (ast.IsArrowFunction(options) || ast.IsFunctionExpression(options)) {
		at := fixkit.Start(source, args[optionsIndex])
		return &sitefix.Result{
			Edits:          []sitefix.Edit{{Start: at, End: at, NewText: "{ " + jwtExpiryPlaceholder + " }, "}},
			RequiresReview: true,
			Note:           jwtExpiryNote,
		}
	}
	return nil
}

func jwtNoneFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	literal := fixkit.Ancestor(input.Node, ast.IsStringLiteralLike)
	if literal == nil {
		return nil
	}
	list := tsx.Parent(literal)
	if list == nil || !ast.IsArrayLiteralExpression(list) {
		return nil
	}
	property := tsx.Parent(list)
	if property == nil || !ast.IsPropertyAssignment(property) {
		return nil
	}
	propName := property.Name()
	if propName == nil || (!ast.IsIdentifier(propName) && !ast.IsStringLiteralLike(propName)) || propName.Text() != "algorithms" {
		return nil
	}
	elements := list.AsArrayLiteralExpression().Elements.Nodes
	var kept []*ast.Node
	for _, el := range elements {
		if !ast.IsStringLiteralLike(el) || strings.ToLower(el.Text()) != "none" {
			kept = append(kept, el)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	if len(kept) < len(elements)-1 {
		for _, el := range elements {
			if !ast.IsStringLiteralLike(el) {
				return nil
			}
		}
		listText := fixkit.TextOf(source, list)
		if strings.Contains(listText, "//") || strings.Contains(listText, "/*") {
			return nil
		}
		var parts []string
		for _, el := range kept {
			parts = append(parts, fixkit.TextOf(source, el))
		}
		return &sitefix.Result{
			Edits: []sitefix.Edit{{
				Start:   fixkit.Start(source, list),
				End:     list.End(),
				NewText: "[" + strings.Join(parts, ", ") + "]",
			}},
			Note: jwtNoneNote,
		}
	}
	edit, ok := removeListItem(source, elements, literal)
	if !ok {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{edit},
		Note:  jwtNoneNote,
	}
}
