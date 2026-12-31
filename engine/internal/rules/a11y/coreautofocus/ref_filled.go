package coreautofocus

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Effects that run after the nodes of a render are in the page.
var fillingEffects = []string{"useEffect", "useLayoutEffect"}

type mentionKey struct{ text string }

// mentions searches the document once, because each button without a name asks.
func mentions(document *template.MarkupDocument, text string) bool {
	return document.Memo(mentionKey{text}, func() any { return strings.Contains(document.Text, text) }).(bool)
}

// hasFilledRef is true for an empty JSX button into which an effect of its component writes text or a label, each time
// the button is shown.
func hasFilledRef(element *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	if len(element.Children) > 0 || !isScriptFile(document.File) || !mentions(document, "ref={") {
		return false
	}
	code := codeOf(context)
	start := len(document.Text) - len(template.TextFrom(document, element.Line, element.Column))
	for name, declarations := range code.variables {
		for _, declaration := range declarations {
			component := refOwner(declaration)
			if component == nil || start < component.Pos() || start >= component.End() {
				continue
			}
			fills := document.Memo(refFillsKey{declaration}, func() any { return readRefFills(code, component, name, hostNames(context, code)) }).(*refFills)
			if fills.fillButtonAt(start) {
				return true
			}
		}
	}
	return false
}

// refOwner is the component whose body declares the ref, nil for any other declaration.
func refOwner(declaration *ast.Node) *ast.Node {
	if !ast.IsVariableDeclaration(declaration) {
		return nil
	}
	value := bareExpression(declaration.Initializer())
	if value == nil || !ast.IsCallExpression(value) || calledName(value) != "useRef" {
		return nil
	}
	return ast.FindAncestor(declaration, ast.IsFunctionLike)
}

type refFillsKey struct{ declaration *ast.Node }

// refFills is what one component does with one ref.
type refFills struct {
	code      *componentCode
	component *ast.Node
	name      string
	file      *ast.SourceFile
	buttons   []refButton
	writes    []refWrite
}

type refButton struct {
	node *ast.Node
	// kept: the ref holds a list of nodes, and a callback puts this one in it.
	kept bool
}

type refWrite struct{ node, target, text *ast.Node }

func readRefFills(code *componentCode, component *ast.Node, name string, names map[string]rendererArguments) *refFills {
	fills := &refFills{code: code, component: component, name: name, file: ast.GetSourceFileOfNode(component)}
	declared := 0
	for _, declaration := range code.variables[name] {
		if declaration.Pos() >= component.Pos() && declaration.End() <= component.End() {
			declared++
		}
	}
	// A second variable of the name could be the one that is meant.
	if declared != 1 {
		return fills
	}
	tsx.ForEachDescendant(component, func(node *ast.Node) {
		if ast.IsJsxAttribute(node) && node.Name().Text() == "ref" {
			fills.addButton(node)
		} else if write, writes := code.nameWriteOf(node); writes {
			fills.writes = append(fills.writes, write)
		} else if write, writes := hostWrite(node, names); writes {
			fills.writes = append(fills.writes, write)
		}
	})
	return fills
}

func (fills *refFills) addButton(attribute *ast.Node) {
	opening := ast.FindAncestor(attribute, func(node *ast.Node) bool {
		return ast.IsJsxOpeningElement(node) || ast.IsJsxSelfClosingElement(node)
	})
	value := attribute.Initializer()
	if opening == nil || value == nil || !ast.IsJsxExpression(value) || value.Expression() == nil {
		return
	}
	given := bareExpression(value.Expression())
	if ast.IsIdentifier(given) && given.Text() == fills.name {
		fills.buttons = append(fills.buttons, refButton{node: opening})
		return
	}
	if !ast.IsArrowFunction(given) || len(given.Parameters()) != 1 {
		return
	}
	node := declaredIdentifier(given.Parameters()[0])
	tsx.ForEachDescendant(given, func(inner *ast.Node) {
		if !ast.IsBinaryExpression(inner) || inner.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken || !isNamed(inner.AsBinaryExpression().Right, node) {
			return
		}
		holder := bareExpression(inner.AsBinaryExpression().Left)
		kept := ast.IsElementAccessExpression(holder)
		if kept {
			holder = holder.Expression()
		}
		if fills.isCurrent(holder) {
			fills.buttons = append(fills.buttons, refButton{opening, kept})
		}
	})
}

func (fills *refFills) fillButtonAt(start int) bool {
	place := slices.IndexFunc(fills.buttons, func(button refButton) bool { return tsx.Start(fills.file, button.node) == start })
	if place < 0 {
		return false
	}
	button, filled := fills.buttons[place], false
	conditions := fills.conditionsOf(button.node)
	for _, write := range fills.writes {
		holder := fills.holderOf(write, button.kept)
		if holder == "" {
			continue
		}
		if mayBeBlank(write.text) {
			return false
		}
		filled = filled || fills.runsWhenShown(write.node, holder, conditions)
	}
	return filled
}

// currentNode stands for `ref.current` itself where a write names no variable.
const currentNode = ".current"

// holderOf tells how the write names the button's node: `ref.current`, a constant that holds it, or the variable of a
// loop over the kept nodes. It is "" for any other target.
func (fills *refFills) holderOf(write refWrite, kept bool) string {
	target := bareExpression(write.target)
	if !kept && fills.isCurrent(target) {
		return currentNode
	}
	if !ast.IsIdentifier(target) {
		return ""
	}
	holds := false
	for _, declaration := range fills.code.variables[target.Text()] {
		scope := scopeOf(declaration)
		if scope == nil || write.node.Pos() < scope.Pos() || write.node.End() > scope.End() {
			continue
		}
		if !fills.holdsNode(declaration, scope, kept) {
			return ""
		}
		holds = true
	}
	if !holds {
		return ""
	}
	return target.Text()
}

// scopeOf is the function in which a variable or parameter has its meaning, nil at the top of the file.
func scopeOf(declaration *ast.Node) *ast.Node {
	return ast.FindAncestor(declaration.Parent, ast.IsFunctionLike)
}

// holdsNode is true for a loop variable over the kept nodes, and for a constant made from the ref of a single node.
func (fills *refFills) holdsNode(declaration, scope *ast.Node, kept bool) bool {
	if kept {
		return fills.visitsKeptNodes(scope) && scope.Parameters()[0] == declaration
	}
	return ast.IsVariableDeclaration(declaration) && ast.IsVarConst(declaration) && fills.isCurrent(declaration.Initializer())
}

// visitsKeptNodes is true for the callback of `ref.current.forEach(...)`.
func (fills *refFills) visitsKeptNodes(function *ast.Node) bool {
	call := function.Parent
	return ast.IsCallExpression(call) && calledName(call) == "forEach" && len(function.Parameters()) > 0 &&
		ast.IsPropertyAccessExpression(call.Expression()) && fills.isCurrent(bareExpression(call.Expression().Expression()))
}

// isCurrent is true for `ref.current`.
func (fills *refFills) isCurrent(expression *ast.Node) bool {
	expression = bareExpression(expression)
	return expression != nil && ast.IsPropertyAccessExpression(expression) && expression.Name().Text() == "current" &&
		isNamed(expression.Expression(), fills.name)
}

func isNamed(expression *ast.Node, name string) bool {
	expression = bareExpression(expression)
	return expression != nil && name != "" && ast.IsIdentifier(expression) && expression.Text() == name
}
