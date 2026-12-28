package corerules

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// scopedName is a name in the function that declares it. The scope is nil for the file and for fields.
type scopedName struct {
	name  string
	scope *ast.Node
}

type givenValue struct {
	target *ast.Node
	value  *ast.Node
}

// scriptNames knows every value the names of a script are given, without following the order of the code.
type scriptNames struct {
	declared map[scopedName]bool // true when the value comes from elsewhere, as for parameters
	given    []givenValue
	values   map[scopedName][]*ast.Node
	changed  map[string]bool // names whose properties are assigned
}

func newScriptNames() *scriptNames {
	return &scriptNames{declared: map[scopedName]bool{}, values: map[scopedName][]*ast.Node{}, changed: map[string]bool{}}
}

// dottedName is `win`, `this.win` or "" for anything else.
func dottedName(node *ast.Node) string {
	node = tsx.SkipParentheses(node)
	switch {
	case node == nil:
		return ""
	case ast.IsIdentifier(node):
		return node.Text()
	case node.Kind == ast.KindThisKeyword:
		return "this"
	case node.Kind == ast.KindNonNullExpression:
		return dottedName(node.Expression())
	case ast.IsPropertyAccessExpression(node):
		if owner := dottedName(node.Expression()); owner != "" {
			return owner + "." + node.Name().Text()
		}
	}
	return ""
}

func functionAround(node *ast.Node) *ast.Node {
	return ast.FindAncestor(node.Parent, ast.IsFunctionLike)
}

func (names *scriptNames) see(node *ast.Node) {
	switch {
	case ast.IsVariableDeclaration(node):
		if !ast.IsIdentifier(node.Name()) {
			return
		}
		// The variable of a loop has no initializer of its own.
		loop := node.Parent.Parent
		names.declare(node, loop != nil && (loop.Kind == ast.KindForOfStatement || loop.Kind == ast.KindForInStatement))
		names.give(node.Name(), node.Initializer())
	case node.Kind == ast.KindParameter || ast.IsBindingElement(node):
		names.declare(node, true)
	case node.Kind == ast.KindPropertyDeclaration && ast.IsIdentifier(node.Name()) && node.Initializer() != nil:
		field := scopedName{"this." + node.Name().Text(), nil}
		names.values[field] = append(names.values[field], node.Initializer())
	case ast.IsBinaryExpression(node):
		assignment := node.AsBinaryExpression()
		if assignment.OperatorToken.Kind < ast.KindFirstAssignment || assignment.OperatorToken.Kind > ast.KindLastAssignment {
			return
		}
		names.give(assignment.Left, assignment.Right)
		if owner, _, isProperty := cutLast(dottedName(assignment.Left)); isProperty {
			names.changed[owner] = true
		}
	}
}

func cutLast(name string) (owner, property string, found bool) {
	dot := strings.LastIndexByte(name, '.')
	if dot < 0 {
		return "", name, false
	}
	return name[:dot], name[dot+1:], true
}

func (names *scriptNames) declare(node *ast.Node, fromElsewhere bool) {
	// The gap in `const [, second] = pair` has no name.
	if node.Name() != nil && ast.IsIdentifier(node.Name()) {
		key := scopedName{node.Name().Text(), functionAround(node)}
		names.declared[key] = names.declared[key] || fromElsewhere
	}
}

func (names *scriptNames) give(target, value *ast.Node) {
	if value != nil && dottedName(target) != "" {
		names.given = append(names.given, givenValue{target, value})
	}
}

// settle runs after the whole script is seen, since a function may assign a variable that is declared below it.
func (names *scriptNames) settle() {
	for _, given := range names.given {
		if key, known := names.lookup(given.target); known {
			names.values[key] = append(names.values[key], given.value)
		}
	}
	names.given = nil
}

// lookup finds which declaration a name means where it is written.
func (names *scriptNames) lookup(node *ast.Node) (key scopedName, known bool) {
	name := dottedName(node)
	if name == "" {
		return scopedName{}, false
	}
	if strings.Contains(name, ".") {
		return scopedName{name, nil}, true
	}
	for scope := functionAround(node); ; scope = functionAround(scope) {
		key = scopedName{name, scope}
		if fromElsewhere, declared := names.declared[key]; declared {
			return key, !fromElsewhere
		}
		if scope == nil {
			return key, false
		}
	}
}

// valuesOf are all the values a name is ever given, less those that only clear it.
func (names *scriptNames) valuesOf(node *ast.Node) []*ast.Node {
	key, known := names.lookup(node)
	if !known {
		return nil
	}
	var values []*ast.Node
	for _, value := range names.values[key] {
		if value = tsx.SkipParentheses(value); !isNoValue(value) {
			values = append(values, value)
		}
	}
	return values
}

func isNoValue(node *ast.Node) bool {
	return node.Kind == ast.KindNullKeyword || ast.IsIdentifier(node) && node.Text() == "undefined"
}

// resolved follows a name to its value when it has a single one that nothing changes.
func (names *scriptNames) resolved(node *ast.Node) *ast.Node {
	node = tsx.SkipParentheses(node)
	if name := dottedName(node); name != "" && !names.changed[name] {
		if values := names.valuesOf(node); len(values) == 1 {
			return values[0]
		}
	}
	return node
}

// property is the value an object literal gives a name, or nil when something later in the object may replace it.
func (names *scriptNames) property(object *ast.Node, name string) *ast.Node {
	if object == nil || object.Kind != ast.KindObjectLiteralExpression {
		return nil
	}
	var found *ast.Node
	for _, member := range object.AsObjectLiteralExpression().Properties.Nodes {
		switch {
		case member.Kind == ast.KindSpreadAssignment:
			found = nil
		case member.Name() == nil || !ast.IsIdentifier(member.Name()) && !ast.IsStringLiteral(member.Name()) || member.Name().Text() != name:
			continue
		case member.Kind == ast.KindPropertyAssignment:
			found = names.resolved(member.Initializer())
		case member.Kind == ast.KindShorthandPropertyAssignment:
			found = names.resolved(member.Name())
		}
	}
	return found
}
