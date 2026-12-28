package corerules

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Whether anything but the visitor's own action starts a write, and what its value comes from.

// isStarted is true when every named function around the node is used outside handlers of what the visitor does.
func (query *scriptWriteQuery) isStarted(node *ast.Node) bool {
	for function := ast.FindAncestor(node, ast.IsFunctionLike); function != nil; function = ast.FindAncestor(function.Parent, ast.IsFunctionLike) {
		if name := functionName(function); name != "" && !query.isUsed(function, name) {
			return false
		}
	}
	return true
}

type usedFunctionsKey struct{}

// isUsed keeps its answer for the page, whose elements often share the function that writes them.
func (query *scriptWriteQuery) isUsed(function *ast.Node, name string) bool {
	known := query.context.Document.Memo(usedFunctionsKey{}, func() any { return map[*ast.Node]bool{} }).(map[*ast.Node]bool)
	used, asked := known[function]
	if !asked {
		used = query.findsUse(function, name)
		known[function] = used
	}
	return used
}

func (query *scriptWriteQuery) findsUse(function *ast.Node, name string) bool {
	// A module of a page script may be imported by one that is not read here.
	if !query.source.built && isExported(function) {
		return true
	}
	return slices.ContainsFunc(query.usesOf(function, name), func(use *ast.Node) bool { return !handlesVisitor(use) && !inPassingCode(use) }) ||
		usedInMarkup(query.context.Document, name)
}

// usesOf are the places in the scripts of the page that mention the function, without its own declaration.
func (query *scriptWriteQuery) usesOf(function *ast.Node, name string) []*ast.Node {
	var uses []*ast.Node
	for _, source := range writerSources(query.context) {
		if !strings.Contains(source.text, name) {
			continue
		}
		reading := source.read(query.context.FileSystem)
		if reading == nil {
			continue
		}
		for _, mention := range reading.mentions[name] {
			if !isWithin(mention, function) && !onlyNamesIt(mention) {
				uses = append(uses, mention)
			}
		}
	}
	return uses
}

func isWithin(node, outer *ast.Node) bool {
	return ast.FindAncestor(node, func(ancestor *ast.Node) bool { return ancestor == outer }) != nil
}

// onlyNamesIt is true for a declaration, an import or an export, none of which runs the function.
func onlyNamesIt(mention *ast.Node) bool {
	switch parent := mention.Parent; parent.Kind {
	case ast.KindImportSpecifier, ast.KindExportSpecifier, ast.KindImportClause:
		return true
	case ast.KindVariableDeclaration, ast.KindParameter, ast.KindFunctionDeclaration:
		return parent.Name() == mention
	}
	return false
}

func isExported(function *ast.Node) bool {
	statement := ast.FindAncestor(function, func(node *ast.Node) bool {
		return ast.IsFunctionDeclaration(node) || node.Kind == ast.KindVariableStatement
	})
	return statement != nil && ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport)
}

// usedInMarkup finds the name in the inline scripts of the page and in the handler of its load.
func usedInMarkup(document *template.MarkupDocument, name string) bool {
	return slices.ContainsFunc(template.WalkElements(document.Roots), func(element *template.MarkupElement) bool {
		if handler, _ := template.StaticAttributeText(element, "onload"); strings.Contains(handler, name) {
			return true
		}
		return element.TagName == "script" && template.AttributeNamed(element, "src") == nil && strings.Contains(inlineScriptText(document, element), name)
	})
}

// titlesOneState is true for a title below a condition that leaves the element without one otherwise: such a tooltip
// explains a state, as in `if (!valid) save.title = "Fill in all fields"`. Asking whether the element exists is no state.
func titlesOneState(write nameWrite) bool {
	for node := write.expression; node.Parent != nil && !ast.IsFunctionLike(node.Parent); node = node.Parent {
		if node.Parent.Kind != ast.KindIfStatement || writesOnEveryPath(node.Parent, write.target) {
			continue
		}
		branches, owner := node.Parent.AsIfStatement(), propertyChain(write.target)
		if owner == "" || node != branches.ThenStatement || propertyChain(branches.Expression) != owner {
			return true
		}
	}
	return false
}

// passesText is false when every call that hands over the parameter's value gives it an empty text or a passing state.
func (query *scriptWriteQuery) passesText(parameter *ast.Node) bool {
	function := parameter.Parent
	name, position := functionName(function), slices.Index(function.Parameters(), parameter)
	if name == "" {
		return true
	}
	called := false
	for _, use := range query.usesOf(function, name) {
		if !ast.IsCallExpression(use.Parent) || use.Parent.AsCallExpression().Expression != use {
			continue
		}
		called = true
		arguments := use.Parent.AsCallExpression().Arguments.Nodes
		if position < len(arguments) && mayHoldText(arguments[position]) && !passesBy(arguments[position]) {
			return true
		}
	}
	return !called
}

// readsNothing is true for a value that comes from the element itself where the element has nothing: its own text or
// title, which the finding says are missing, or an attribute that it lacks.
func (query *scriptWriteQuery) readsNothing(value, target *ast.Node) bool {
	owner := propertyChain(target)
	if owner == "" {
		return false
	}
	if name := attributeRead(value, owner); name != "" {
		text, _ := template.StaticAttributeText(query.element, name)
		return strings.TrimSpace(text) == ""
	}
	return readsOwnName(value, owner)
}

// attributeRead is "data-tip" for `element.dataset.tip` and for `element.getAttribute('data-tip')`.
func attributeRead(value *ast.Node, owner string) string {
	value = ast.SkipOuterExpressions(value, ast.OEKAll)
	if property, found := strings.CutPrefix(propertyChain(value), owner+".dataset."); found {
		return dataAttributeName(property)
	}
	if !ast.IsCallExpression(value) {
		return ""
	}
	call := value.AsCallExpression()
	if propertyChain(call.Expression) != owner+".getAttribute" || len(call.Arguments.Nodes) != 1 {
		return ""
	}
	return strings.ToLower(literalText(call.Arguments.Nodes[0]))
}

func readsOwnName(value *ast.Node, owner string) bool {
	if ast.IsPropertyAccessExpression(value) && propertyChain(value.AsPropertyAccessExpression().Expression) == owner {
		property := value.Name().Text()
		_, naming := propertySlots[property]
		return naming || property == "innerHTML"
	}
	return value.ForEachChild(func(child *ast.Node) bool { return readsOwnName(child, owner) })
}
