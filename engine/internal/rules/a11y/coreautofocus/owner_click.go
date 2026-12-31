package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Many components take an optional click handler and put it on a plain element. While no owner hands one over, that
// element does nothing when it is clicked. This file reads which prop a click depends on; who passes it is asked where
// the uses of a component are read.

// OwnerClick is the prop a click depends on alone, and the names by which other files reach its component.
type OwnerClick struct {
	// Component is "" for a default export without a name of its own.
	Component, Prop string
	// Named and Default tell how the component is exported. Without either only its own file can render it.
	Named, Default bool
}

var mayRunProp = regexp.MustCompile(`^(?:(?:this\.)?props\.)?[A-Za-z_$][\w$]*$|\?\.\s*\(|&&|\?`)

// OwnerClickOf is nil unless the click does nothing without one optional prop of a component declared at the top of a
// script file.
func OwnerClickOf(element *template.MarkupElement, context *RuleContext) *OwnerClick {
	document := context.Document
	click := template.AttributeNamed(element, "onclick")
	if click == nil || !isScriptFile(document.File) || answersPress(element, document) || !mayRunProp.MatchString(strings.TrimSpace(handlerSource(document, click))) ||
		strings.Contains(document.Text, "defaultProps") {
		return nil
	}
	start := len(document.Text) - len(template.TextFrom(document, click.Line, click.Column))
	return codeOf(context).ownerPropAt(start)
}

// The press that starts a click, which an element may answer without its click handler.
var pressEvents = []string{"onmousedown", "onmouseup", "onpointerdown", "onpointerup", "ontouchstart", "ontouchend"}
var onlyKeepsPress = regexp.MustCompile(`^\(?\s*(\w+)[^()=]*\)?\s*=>\s*\{?\s*\w+\.(?:stopPropagation|preventDefault)\(\)\s*;?\s*\}?$`)

func answersPress(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return slices.ContainsFunc(pressEvents, func(name string) bool {
		press := template.AttributeNamed(element, name)
		return press != nil && !onlyKeepsPress.MatchString(strings.TrimSpace(handlerSource(document, press)))
	})
}

// OwnerPropAt reads the handler that starts at the offset of a script, as another component's use passes one.
func OwnerPropAt(source string, start int) *OwnerClick {
	if strings.Contains(source, "defaultProps") {
		return nil
	}
	code := newComponentCode()
	if file := parseCode(source, core.ScriptKindTSX); file != nil {
		code.parsed, code.root = true, file.AsNode()
		tsx.ForEachDescendant(code.root, code.declare)
	}
	return code.ownerPropAt(start)
}

// ownerPropAt is the prop that the attribute at the offset depends on alone, nil when it does something without one.
func (code *componentCode) ownerPropAt(start int) *OwnerClick {
	if !code.parsed {
		return nil
	}
	handler := attributeValueAt(code.root, start)
	if handler == nil {
		return nil
	}
	component := topComponent(handler)
	if component == nil {
		return nil
	}
	if ast.IsIdentifier(handler) {
		// `const pick = () => onPick?.(row)` is only another name for what it runs.
		if named := functionOf(code.variables[handler.Text()]); named != nil {
			handler = named
		}
	}
	prop := propRun(handler)
	if prop == nil {
		return nil
	}
	name := component.propName(prop)
	if name == "" {
		return nil
	}
	owner := &OwnerClick{Prop: name}
	owner.readExports(component, code.root)
	return owner
}

// attributeValueAt is the expression of the JSX attribute that starts at the offset.
func attributeValueAt(root *ast.Node, start int) *ast.Node {
	var value *ast.Node
	var search func(node *ast.Node) bool
	search = func(node *ast.Node) bool {
		if node.Pos() > start || node.End() <= start {
			return false
		}
		if ast.IsJsxAttribute(node) && node.Name().End() > start && node.Initializer() != nil && ast.IsJsxExpression(node.Initializer()) {
			value = node.Initializer().Expression()
			return true
		}
		return node.ForEachChild(search)
	}
	root.ForEachChild(search)
	return bareExpression(value)
}

// propRun is the name or property without which the handler does nothing, nil for any other handler.
func propRun(handler *ast.Node) *ast.Node {
	handler = bareExpression(handler)
	switch {
	case handler == nil:
		return nil
	case isPropReference(handler):
		return handler
	case ast.IsFunctionExpressionOrArrowFunction(handler):
		return propInFunction(handler)
	case ast.IsConditionalExpression(handler):
		return propChosen(handler.AsConditionalExpression())
	case isConjunction(handler):
		return propAsked(handler)
	}
	return nil
}

// propChosen accepts `onPick ? () => onPick(row) : undefined` and `disabled ? undefined : onPick`.
func propChosen(choice *ast.ConditionalExpression) *ast.Node {
	switch {
	case isNothing(bareExpression(choice.WhenFalse)):
		if asked := propAsked(choice.Condition); asked != nil {
			return asked
		}
		return propRun(choice.WhenTrue)
	case isNothing(bareExpression(choice.WhenTrue)):
		return propRun(choice.WhenFalse)
	}
	return nil
}

// propAsked is the first name in a conjunction that says by its name that it holds a handler.
func propAsked(condition *ast.Node) *ast.Node {
	condition = bareExpression(condition)
	if isConjunction(condition) {
		either := condition.AsBinaryExpression()
		if left := propAsked(either.Left); left != nil {
			return left
		}
		return propAsked(either.Right)
	}
	if isPropReference(condition) && handlerProp.MatchString(lastName(condition)) {
		return condition
	}
	return nil
}

var handlerProp = regexp.MustCompile(`^(?:on|handle)[A-Z]`)

// propCalled accepts `onPick?.(row)` and `onPick && onPick(row)`.
func propCalled(expression *ast.Node) *ast.Node {
	expression = bareExpression(expression)
	switch {
	case expression == nil:
		return nil
	case isConjunction(expression):
		if asked := propAsked(expression); asked != nil {
			return asked
		}
		return propCalled(expression.AsBinaryExpression().Right)
	case ast.IsCallExpression(expression) && expression.QuestionDotToken() != nil:
		if callee := bareExpression(expression.Expression()); isPropReference(callee) {
			return callee
		}
	}
	return nil
}

// propInFunction reads a function that does one thing beside keeping the click to itself.
func propInFunction(function *ast.Node) *ast.Node {
	body := function.Body()
	if body == nil || !ast.IsBlock(body) {
		return propCalled(body)
	}
	acting := slices.DeleteFunc(slices.Clone(tsx.Statements(body)), onlyKeepsClick)
	if len(acting) != 1 {
		return nil
	}
	if ast.IsExpressionStatement(acting[0]) {
		return propCalled(acting[0].Expression())
	}
	if ast.IsIfStatement(acting[0]) && acting[0].AsIfStatement().ElseStatement == nil {
		return propAsked(acting[0].Expression())
	}
	return nil
}

func onlyKeepsClick(statement *ast.Node) bool {
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	expression := bareExpression(statement.Expression())
	return ast.IsCallExpression(expression) && keepsClickToItself[calledName(expression)]
}

var keepsClickToItself = map[string]bool{"stopPropagation": true, "preventDefault": true}

// isPropReference accepts `onPick`, `props.onPick` and `this.props.onPick`.
func isPropReference(expression *ast.Node) bool {
	if ast.IsIdentifier(expression) {
		return expression.Text() != "undefined"
	}
	if !ast.IsPropertyAccessExpression(expression) {
		return false
	}
	return ast.IsIdentifier(expression.Expression()) || isOwnProps(expression.Expression())
}

func isOwnProps(expression *ast.Node) bool {
	return ast.IsPropertyAccessExpression(expression) && expression.Expression().Kind == ast.KindThisKeyword && expression.Name().Text() == "props"
}

func lastName(reference *ast.Node) string {
	if ast.IsIdentifier(reference) {
		return reference.Text()
	}
	return reference.Name().Text()
}

// declaredAtTop is a component at the top level of its file: a function or a class.
type declaredAtTop struct {
	// unit is the function or class, statement what declares it in the file.
	unit, statement *ast.Node
	name            string
}

// These hand the props on as they are. Any other wrapper may add a handler.
var plainWrappers = map[string]bool{"memo": true, "forwardRef": true, "observer": true}

// topComponent is the outermost function or class around the node, nil when that is not a component.
func topComponent(node *ast.Node) *declaredAtTop {
	var unit *ast.Node
	for step := node.Parent; step != nil; step = step.Parent {
		if ast.IsFunctionLike(step) || ast.IsClassLike(step) {
			unit = step
		}
	}
	if unit == nil {
		return nil
	}
	found := &declaredAtTop{unit: unit, statement: unit}
	// `@inject` and `@connect` add props that no tag shows.
	if slices.ContainsFunc(unit.Decorators(), func(decorator *ast.Node) bool { return !plainWrappers[wrapperName(decorator.Expression())] }) {
		return nil
	}
	if ast.IsFunctionDeclaration(unit) || ast.IsClassDeclaration(unit) {
		found.name = declaredIdentifier(unit)
	}
	for step := unit.Parent; step != nil && !ast.IsSourceFile(step); step = step.Parent {
		switch {
		case ast.IsVariableDeclaration(step):
			found.name = declaredIdentifier(step)
		case ast.IsCallExpression(step) && !plainWrappers[calledName(step)], !ast.IsCallExpression(step) && !holdsOneValue(step):
			return nil
		}
		found.statement = step
	}
	if found.name != "" && !topComponentName.MatchString(found.name) {
		return nil
	}
	return found
}

func wrapperName(decorator *ast.Node) string {
	if ast.IsIdentifier(decorator) {
		return decorator.Text()
	}
	return ""
}

// holdsOneValue leaves out an object or list of components, whose name is not the component's own.
func holdsOneValue(node *ast.Node) bool {
	return ast.IsVariableDeclarationList(node) || ast.IsVariableStatement(node) || ast.IsExportAssignment(node) || ast.IsOuterExpression(node, ast.OEKAll)
}

var topComponentName = regexp.MustCompile(`^[A-Z][\w$]*$`)

// propName is the prop the reference reads, "" when the name may hold something else or has a default.
func (component *declaredAtTop) propName(reference *ast.Node) string {
	if ast.IsPropertyAccessExpression(reference) {
		holder := reference.Expression()
		if isOwnProps(holder) && ast.IsClassLike(component.unit) ||
			ast.IsIdentifier(holder) && component.propsName() == holder.Text() && component.declares(holder.Text()) == 1 && !component.assigns(holder.Text()) {
			return reference.Name().Text()
		}
		return ""
	}
	name := reference.Text()
	if component.declares(name) != 1 || component.assigns(name) {
		return ""
	}
	var prop string
	tsx.ForEachDescendant(component.unit, func(node *ast.Node) {
		if ast.IsBindingElement(node) && declaredIdentifier(node) == name && component.takesFromProps(node) {
			prop = node.PropertyNameOrName().Text()
		}
	})
	return prop
}

// takesFromProps: the binding is written directly in the pattern of the first parameter, or in one that takes the
// props apart, and has no value of its own to fall back on.
func (component *declaredAtTop) takesFromProps(binding *ast.Node) bool {
	element := binding.AsBindingElement()
	if element.Initializer != nil || element.DotDotDotToken != nil || element.PropertyName != nil && !ast.IsIdentifier(element.PropertyName) {
		return false
	}
	taker := binding.Parent.Parent
	if ast.IsParameterDeclaration(taker) {
		return component.firstParameter() == taker
	}
	if !ast.IsVariableDeclaration(taker) || taker.Initializer() == nil {
		return false
	}
	source := bareExpression(taker.Initializer())
	return isOwnProps(source) || ast.IsIdentifier(source) && source.Text() == component.propsName() && component.declares(source.Text()) == 1
}

func (component *declaredAtTop) firstParameter() *ast.Node {
	if !ast.IsFunctionLike(component.unit) {
		return nil
	}
	if parameters := tsx.Parameters(component.unit); len(parameters) > 0 {
		return parameters[0]
	}
	return nil
}

func (component *declaredAtTop) propsName() string {
	if parameter := component.firstParameter(); parameter != nil && parameter.Initializer() == nil {
		return declaredIdentifier(parameter)
	}
	return ""
}

// declares counts the declarations of the name in the component, so that one hidden by another is left alone.
func (component *declaredAtTop) declares(name string) int {
	count := 0
	tsx.ForEachDescendant(component.unit, func(node *ast.Node) {
		if (ast.IsBindingElement(node) || ast.IsVariableDeclaration(node) || ast.IsParameterDeclaration(node) || ast.IsFunctionDeclaration(node)) && declaredIdentifier(node) == name {
			// The parameters of a function type only describe it.
			if !ast.IsParameterDeclaration(node) || node.Parent.Body() != nil {
				count++
			}
		}
	})
	return count
}

func (component *declaredAtTop) assigns(name string) bool {
	assigned := false
	tsx.ForEachDescendant(component.unit, func(node *ast.Node) {
		if ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind) {
			target := node.AsBinaryExpression().Left
			assigned = assigned || ast.IsIdentifier(target) && target.Text() == name
		}
	})
	return assigned
}

func (owner *OwnerClick) readExports(component *declaredAtTop, root *ast.Node) {
	owner.Component = component.name
	statement := component.statement
	owner.Default = ast.IsExportAssignment(statement) || ast.HasSyntacticModifier(statement, ast.ModifierFlagsDefault)
	owner.Named = !owner.Default && ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport)
	for _, other := range tsx.Statements(root) {
		switch {
		case ast.IsExportAssignment(other):
			owner.Default = owner.Default || owner.Component != "" && exportsName(other.Expression(), owner.Component)
		case ast.IsExportDeclaration(other) && other.AsExportDeclaration().ExportClause != nil && ast.IsNamedExports(other.AsExportDeclaration().ExportClause):
			owner.Named = owner.Named || slices.ContainsFunc(other.AsExportDeclaration().ExportClause.Elements(), func(exported *ast.Node) bool {
				return exported.PropertyNameOrName().Text() == owner.Component
			})
		}
	}
}

// exportsName accepts `Name` and `memo(Name)`.
func exportsName(expression *ast.Node, name string) bool {
	expression = bareExpression(expression)
	if ast.IsCallExpression(expression) && plainWrappers[calledName(expression)] && len(tsx.Arguments(expression)) > 0 {
		expression = bareExpression(tsx.Arguments(expression)[0])
	}
	return ast.IsIdentifier(expression) && expression.Text() == name
}
