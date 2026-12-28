package coreautofocus

import (
	"maps"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

const commandIconReason = "This icon is the `icon` of a command whose buttonProps name the button that shows it, and a button's content is not announced on its own. Check how the command is rendered."

const editorPackage = "@uiw/react-md-editor"

// The commands of the editor package, each of which carries an aria-label in its buttonProps.
var editorCommands = []string{"bold", "checkedListCommand", "code", "codeBlock", "codeEdit", "codeLive", "codePreview",
	"comment", "fullscreen", "help", "hr", "image", "italic", "link", "orderedListCommand", "quote", "strikethrough", "table",
	"title", "unorderedListCommand"}

// ContextualizeCommandIcons gives a reason to an unnamed image that is the icon of a named toolbar command.
func ContextualizeCommandIcons(findings []*rule.Finding, sourceFile *ast.SourceFile, typeChecker *checker.Checker) {
	positions := map[int]*rule.Finding{}
	for _, finding := range findings {
		if finding.RuleID() == "a11y-svg-image-missing-name" && finding.String("contextualReason") == "" &&
			finding.Line() > 0 && finding.Column() > 0 {
			positions[positionOfLineAndCharacter(sourceFile, finding.Line()-1, finding.Column()-1)] = finding
		}
	}
	if len(positions) == 0 || !strings.Contains(sourceFile.Text(), "icon") {
		return
	}
	// An icon file holds many findings and elements, so each element looks its finding up instead of scanning them all.
	starts := slices.Sorted(maps.Keys(positions))
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if !ast.IsJsxOpeningElement(node) && !ast.IsJsxSelfClosingElement(node) {
			return false
		}
		index, _ := slices.BinarySearch(starts, node.Pos())
		if index < len(starts) && starts[index] < node.End() && isNamedCommandIcon(node, typeChecker) {
			positions[starts[index]].Set("contextualReason", commandIconReason)
		}
		return false
	}, nil)
}

// isNamedCommandIcon reads `{ keyCommand: 'bold', buttonProps: { 'aria-label': 'Bold' }, icon: <svg /> }` and `{ ...bold, icon: <svg /> }`.
func isNamedCommandIcon(element *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsJsxOpeningElement(element) {
		element = element.Parent
	}
	for element.Parent != nil && ast.IsParenthesizedExpression(element.Parent) {
		element = element.Parent
	}
	property := element.Parent
	if property == nil || !ast.IsPropertyAssignment(property) || memberName(property) != "icon" ||
		!ast.IsObjectLiteralExpression(property.Parent) {
		return false
	}
	return commandNamesItsButton(property.Parent.AsObjectLiteralExpression().Properties.Nodes, typeChecker)
}

// commandNamesItsButton follows the order of the object, where a later property or spread replaces an earlier one.
func commandNamesItsButton(properties []*ast.Node, typeChecker *checker.Checker) bool {
	// Other libraries put a `buttonProps` beside an icon that is drawn outside the button, so the object must be a
	// command: it carries `keyCommand` or spreads one of the editor's commands.
	named, command := false, false
	for _, property := range properties {
		switch {
		case ast.IsSpreadAssignment(property):
			named = isEditorCommand(property.Expression(), typeChecker)
			command = command || named
		case memberName(property) == "keyCommand":
			command = true
		case memberName(property) == "buttonProps":
			named = ast.IsPropertyAssignment(property) && buttonPropsName(property.Initializer())
		// A renderer of its own may draw the button without the props.
		case memberName(property) == "render":
			return false
		}
	}
	return named && command
}

func buttonPropsName(value *ast.Node) bool {
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return false
	}
	named := false
	for _, property := range value.AsObjectLiteralExpression().Properties.Nodes {
		if ast.IsSpreadAssignment(property) {
			named = false
		} else if slices.Contains([]string{"aria-label", "title"}, memberName(property)) {
			named = named || ast.IsPropertyAssignment(property) && ast.IsStringLiteralLike(property.Initializer()) &&
				strings.TrimSpace(property.Initializer().Text()) != ""
		}
	}
	return named
}

func isEditorCommand(spread *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(spread) {
		return false
	}
	binding := securitybindings.ImportedFrom(spread, typeChecker)
	return binding != nil && binding.Module == editorPackage && binding.Exported != nil &&
		slices.Contains(editorCommands, *binding.Exported)
}

func memberName(property *ast.Node) string {
	name := property.Name()
	if name == nil || !(ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) {
		return ""
	}
	return name.Text()
}
