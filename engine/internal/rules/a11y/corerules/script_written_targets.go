package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// What an expression of a script stands for in the page: one element or each element of a selection.

type scriptTarget struct {
	// selector finds the element; key is the property that holds its id in a table, as in `getElementById(service.key)`.
	selector, key string
	// parameter stands for the id, for a helper that receives it.
	parameter *ast.Node
	// loop is the body that runs once for each element of a selection.
	loop *ast.Node
}

// Too many unrelated objects hold these for a matching value to tie one to a lookup.
var commonProperties = []string{"id", "name", "key", "value"}

// How far one name may lead to another before the reader gives up.
const maxTargetSteps = 4

type targetReader struct {
	lookups map[string]bool
	reading *scriptReading
}

func (reader targetReader) target(expression *ast.Node, steps int) (scriptTarget, bool) {
	if expression == nil || steps > maxTargetSteps {
		return scriptTarget{}, false
	}
	expression = ast.SkipOuterExpressions(expression, ast.OEKAll)
	switch {
	case ast.IsCallExpression(expression):
		return reader.lookup(expression.AsCallExpression())
	case ast.IsElementAccessExpression(expression):
		access := expression.AsElementAccessExpression()
		return reader.selection(access.Expression, countedLoop(access), steps+1)
	case ast.IsIdentifier(expression):
		return reader.named(expression, steps+1)
	}
	return scriptTarget{}, false
}

// countedLoop is the body of `for (let i = 0; i < buttons.length; i++)` around `buttons[i]`, nil for any other loop.
func countedLoop(access *ast.ElementAccessExpression) *ast.Node {
	selection := propertyChain(access.Expression)
	var loop *ast.Node
	for node := access.Expression; node != nil; node = node.Parent {
		if ast.IsFunctionLike(node) {
			break
		}
		if node.Kind == ast.KindForStatement {
			loop = node
			break
		}
	}
	if loop == nil || selection == "" || !ast.IsIdentifier(access.ArgumentExpression) {
		return nil
	}
	index, counted := access.ArgumentExpression.Text(), loop.AsForStatement()
	if counted.Initializer == nil || counted.Initializer.Kind != ast.KindVariableDeclarationList || counted.Condition == nil ||
		!ast.IsBinaryExpression(counted.Condition) {
		return nil
	}
	start := declarationNamed(counted.Initializer.AsVariableDeclarationList().Declarations.Nodes, index)
	if start == nil || !ast.IsVariableDeclaration(start) {
		return nil
	}
	first, condition := start.AsVariableDeclaration().Initializer, counted.Condition.AsBinaryExpression()
	if first == nil || !ast.IsNumericLiteral(first) || first.Text() != "0" || condition.OperatorToken.Kind != ast.KindLessThanToken ||
		propertyChain(condition.Left) != index || propertyChain(condition.Right) != selection+".length" {
		return nil
	}
	if !stepsByOne(counted.Incrementor, index) {
		return nil
	}
	return counted.Statement
}

func stepsByOne(incrementor *ast.Node, index string) bool {
	if incrementor == nil {
		return false
	}
	node := ast.SkipOuterExpressions(incrementor, ast.OEKAll)
	switch {
	case ast.IsPostfixUnaryExpression(node):
		unary := node.AsPostfixUnaryExpression()
		return unary.Operator == ast.KindPlusPlusToken && propertyChain(unary.Operand) == index
	case ast.IsPrefixUnaryExpression(node):
		unary := node.AsPrefixUnaryExpression()
		return unary.Operator == ast.KindPlusPlusToken && propertyChain(unary.Operand) == index
	case ast.IsBinaryExpression(node):
		binary := node.AsBinaryExpression()
		right := ast.SkipOuterExpressions(binary.Right, ast.OEKAll)
		return binary.OperatorToken.Kind == ast.KindPlusEqualsToken &&
			propertyChain(binary.Left) == index &&
			right != nil && ast.IsNumericLiteral(right) && right.Text() == "1"
	}
	return false
}

// lookup reads `document.getElementById(x)`, `document.querySelector(x)` and a shorthand of the first.
func (reader targetReader) lookup(call *ast.CallExpression) (scriptTarget, bool) {
	if len(call.Arguments.Nodes) != 1 {
		return scriptTarget{}, false
	}
	argument, method := call.Arguments.Nodes[0], scriptCalledName(call)
	switch {
	case ast.IsIdentifier(call.Expression) && reader.lookups[method]:
		method = "getElementById"
	case !isDocumentMember(call.Expression):
		return scriptTarget{}, false
	}
	switch {
	case method == "querySelector" && literalText(argument) != "":
		return scriptTarget{selector: literalText(argument)}, true
	case method != "getElementById":
	case literalText(argument) != "":
		return scriptTarget{selector: "#" + literalText(argument)}, true
	case ast.IsPropertyAccessExpression(argument) && !slices.Contains(commonProperties, argument.Name().Text()):
		return scriptTarget{key: argument.Name().Text()}, true
	case ast.IsIdentifier(argument):
		if declaration := declarationOf(argument); declaration != nil && ast.IsParameterDeclaration(declaration) {
			return scriptTarget{parameter: declaration}, true
		}
	}
	return scriptTarget{}, false
}

func isDocumentMember(expression *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(expression) {
		return false
	}
	receiver := expression.AsPropertyAccessExpression().Expression
	return ast.IsIdentifier(receiver) && receiver.Text() == "document" && declarationOf(receiver) == nil
}

// named follows a name to the declaration that gives it its element.
func (reader targetReader) named(name *ast.Node, steps int) (scriptTarget, bool) {
	declaration := declarationOf(name)
	if declaration == nil {
		return scriptTarget{}, false
	}
	if ast.IsParameterDeclaration(declaration) {
		// The first parameter of `selection.forEach(element => ...)`.
		function := declaration.Parent
		if call := function.Parent; call != nil && ast.IsCallExpression(call) && function.Parameters()[0] == declaration &&
			scriptCalledName(call.AsCallExpression()) == "forEach" && ast.IsPropertyAccessExpression(call.AsCallExpression().Expression) {
			return reader.selection(call.AsCallExpression().Expression.AsPropertyAccessExpression().Expression, function.Body(), steps)
		}
		return scriptTarget{}, false
	}
	if !ast.IsVariableDeclaration(declaration) {
		return scriptTarget{}, false
	}
	if list := declaration.Parent; list.Parent != nil && list.Parent.Kind == ast.KindForOfStatement {
		loop := list.Parent.AsForInOrOfStatement()
		return reader.selection(loop.Expression, loop.Statement, steps)
	}
	if declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return scriptTarget{}, false
	}
	return reader.target(declaration.AsVariableDeclaration().Initializer, steps)
}

// selection reads `document.querySelectorAll('.key')`, a copy of it as an array, and a constant that holds either.
func (reader targetReader) selection(expression, loop *ast.Node, steps int) (scriptTarget, bool) {
	if expression == nil || loop == nil || steps > maxTargetSteps {
		return scriptTarget{}, false
	}
	expression = ast.SkipOuterExpressions(expression, ast.OEKAll)
	switch {
	case ast.IsIdentifier(expression):
		declaration := declarationOf(expression)
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || reader.reading.reassigned[expression.Text()] {
			return scriptTarget{}, false
		}
		return reader.selection(declaration.AsVariableDeclaration().Initializer, loop, steps+1)
	case ast.IsArrayLiteralExpression(expression):
		elements := expression.AsArrayLiteralExpression().Elements.Nodes
		if len(elements) != 1 || !ast.IsSpreadElement(elements[0]) {
			return scriptTarget{}, false
		}
		return reader.selection(elements[0].Expression(), loop, steps+1)
	case !ast.IsCallExpression(expression):
		return scriptTarget{}, false
	}
	call := expression.AsCallExpression()
	if len(call.Arguments.Nodes) != 1 {
		return scriptTarget{}, false
	}
	if scriptCalledName(call) == "from" {
		return reader.selection(call.Arguments.Nodes[0], loop, steps+1)
	}
	selector := literalText(call.Arguments.Nodes[0])
	if scriptCalledName(call) != "querySelectorAll" || !isDocumentMember(call.Expression) || selector == "" {
		return scriptTarget{}, false
	}
	return scriptTarget{selector: selector, loop: loop}, true
}

// declarationOf is what a use of a name refers to: a variable, a parameter, a part taken out of either, a function or
// a class. It is nil for a name from elsewhere.
func declarationOf(use *ast.Node) *ast.Node {
	name := use.Text()
	for scope := use.Parent; scope != nil; scope = scope.Parent {
		if found := declaredIn(scope, name); found != nil {
			return found
		}
	}
	return nil
}

func declaredIn(scope *ast.Node, name string) *ast.Node {
	switch {
	case ast.IsFunctionLike(scope):
		return declarationNamed(scope.Parameters(), name)
	case scope.Kind == ast.KindForOfStatement || scope.Kind == ast.KindForInStatement:
		return declaredInList(scope.AsForInOrOfStatement().Initializer, name)
	case scope.Kind == ast.KindForStatement:
		return declaredInList(scope.AsForStatement().Initializer, name)
	case scope.Kind == ast.KindCatchClause:
		if caught := scope.AsCatchClause().VariableDeclaration; caught != nil {
			return declarationNamed([]*ast.Node{caught}, name)
		}
	case ast.IsBlock(scope) || ast.IsSourceFile(scope):
		for _, statement := range scope.Statements() {
			if (ast.IsFunctionDeclaration(statement) || ast.IsClassDeclaration(statement)) && statement.Name() != nil && statement.Name().Text() == name {
				return statement
			}
			if statement.Kind != ast.KindVariableStatement {
				continue
			}
			if found := declaredInList(statement.AsVariableStatement().DeclarationList, name); found != nil {
				return found
			}
		}
	}
	return nil
}

func declaredInList(list *ast.Node, name string) *ast.Node {
	if list == nil || list.Kind != ast.KindVariableDeclarationList {
		return nil
	}
	return declarationNamed(list.AsVariableDeclarationList().Declarations.Nodes, name)
}

// declarationNamed also looks into patterns such as `{ button }`, where it gives the part that binds the name.
func declarationNamed(declarations []*ast.Node, name string) *ast.Node {
	for _, declaration := range declarations {
		written := declaration.Name()
		switch {
		case written == nil:
		case ast.IsIdentifier(written):
			if written.Text() == name {
				return declaration
			}
		case ast.IsBindingPattern(written):
			if found := declarationNamed(written.AsBindingPattern().Elements.Nodes, name); found != nil {
				return found
			}
		}
	}
	return nil
}

var compoundSelector = regexp.MustCompile(`^([a-zA-Z][\w-]*|\*)?((?:[#.][\w-]+|\[[\w:.-]+(?:[\^*$]?=(?:"[^"]*"|'[^']*'|[\w-]+))?\])*)$`)
var compoundPart = regexp.MustCompile(`[#.][\w-]+|\[([\w:.-]+)(?:([\^*$]?=)(?:"([^"]*)"|'([^']*)'|([\w-]+)))?\]`)

// selectorMatches reads a list of compound selectors. One that depends on other elements proves nothing.
func selectorMatches(element *template.MarkupElement, selectors string) bool {
	return slices.ContainsFunc(strings.Split(selectors, ","), func(selector string) bool {
		found := compoundSelector.FindStringSubmatch(strings.TrimSpace(selector))
		if found == nil || found[0] == "" {
			return false
		}
		if tag := found[1]; tag != "" && tag != "*" && !strings.EqualFold(tag, element.TagName) {
			return false
		}
		return !slices.ContainsFunc(compoundPart.FindAllStringSubmatch(found[2], -1), func(part []string) bool {
			return !matchesPart(element, part)
		})
	})
}

func matchesPart(element *template.MarkupElement, part []string) bool {
	switch part[0][0] {
	case '#':
		id, _ := template.StaticAttributeText(element, "id")
		return id == part[0][1:]
	case '.':
		classes, _ := template.StaticAttributeText(element, "class")
		return slices.Contains(strings.Fields(classes), part[0][1:])
	}
	index := slices.IndexFunc(element.Attributes, func(attribute *template.MarkupAttribute) bool {
		return strings.EqualFold(attribute.Name, part[1])
	})
	if index < 0 {
		return false
	}
	value, wanted := element.Attributes[index].Value.Text, part[3]+part[4]+part[5]
	switch part[2] {
	case "=":
		return value == wanted
	case "^=":
		return strings.HasPrefix(value, wanted)
	case "*=":
		return strings.Contains(value, wanted)
	case "$=":
		return strings.HasSuffix(value, wanted)
	}
	return true
}
