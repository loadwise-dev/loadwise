package requestnode2

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// valueInputs is every name that may reach a provider value inside its component. It is deliberately generous:
// a whole statement counts once it declares, assigns, mutates or hands on something the value reads, which
// covers conditions, loops, effects and helpers. Matching by name also errs towards reading more.
type valueInputs struct {
	read map[string]bool
	// setters maps a state setter to its state.
	setters map[string]string
}

func namesReadByValue(value, body *ast.Node) map[string]bool {
	inputs := &valueInputs{read: map[string]bool{}, setters: stateSetters(body)}
	forEachIdentifier(value, func(name string) { inputs.read[name] = true })
	for known := -1; known != len(inputs.read); {
		known = len(inputs.read)
		for _, statement := range body.Statements() {
			inputs.follow(statement)
		}
	}
	return inputs.read
}

func (inputs *valueInputs) follow(statement *ast.Node) {
	switch {
	// The returned markup is where the value is consumed, not where it is built.
	case ast.IsReturnStatement(statement):
	case ast.IsVariableStatement(statement):
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			inputs.followDeclaration(declaration)
		}
	case inputs.writes(statement):
		if ast.IsFunctionDeclaration(statement) && statement.Name() != nil {
			inputs.read[statement.Name().Text()] = true
		}
		inputs.add(statement)
	}
}

func (inputs *valueInputs) followDeclaration(declaration *ast.Node) {
	names, defaults := boundNames(declaration.Name())
	initial := declaration.Initializer()
	writes := initial != nil && inputs.writes(initial)
	var reaches bool
	for _, name := range names {
		reaches = reaches || inputs.read[name]
	}
	if !reaches && !writes {
		return
	}
	if initial != nil {
		inputs.add(initial)
	}
	for _, expression := range defaults {
		inputs.add(expression)
	}
	// A helper that writes an input is followed to the statements that call it.
	if writes && ast.IsIdentifier(declaration.Name()) {
		inputs.read[declaration.Name().Text()] = true
	}
}

// add reads every name in node. A setter used beside an input changes its state at the same time.
func (inputs *valueInputs) add(node *ast.Node) {
	forEachIdentifier(node, func(name string) {
		inputs.read[name] = true
		if state, ok := inputs.setters[name]; ok {
			inputs.read[state] = true
		}
	})
}

// writes is true when node may change something the value reads.
func (inputs *valueInputs) writes(node *ast.Node) bool {
	switch {
	case ast.IsIdentifier(node):
		state, isSetter := inputs.setters[node.Text()]
		return isSetter && inputs.read[state]
	case ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind):
		if inputs.reads(node.AsBinaryExpression().Left) {
			return true
		}
	case ast.IsPrefixUnaryExpression(node):
		operator := node.AsPrefixUnaryExpression().Operator
		if (operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken) && inputs.reads(node.AsPrefixUnaryExpression().Operand) {
			return true
		}
	case ast.IsPostfixUnaryExpression(node):
		if inputs.reads(node.AsPostfixUnaryExpression().Operand) {
			return true
		}
	case ast.IsDeleteExpression(node) && inputs.reads(node.Expression()):
		return true
	case ast.IsVariableDeclaration(node):
		names, _ := boundNames(node.Name())
		for _, name := range names {
			if inputs.read[name] {
				return true
			}
		}
	case ast.IsCallExpression(node):
		// A method may mutate its receiver, and a function its arguments.
		if callee := node.Expression(); ast.IsIdentifier(callee) && inputs.read[callee.Text()] ||
			ast.IsPropertyAccessExpression(callee) && inputs.reads(callee.Expression()) {
			return true
		}
		for _, argument := range tsx.Arguments(node) {
			if inputs.reads(argument) {
				return true
			}
		}
	}
	var found bool
	tsx.ForEachChild(node, func(child *ast.Node) { found = found || inputs.writes(child) })
	return found
}

// reads is true when the object an expression reaches into is an input.
func (inputs *valueInputs) reads(expression *ast.Node) bool {
	for {
		switch {
		case ast.IsIdentifier(expression):
			return inputs.read[expression.Text()]
		case ast.IsPropertyAccessExpression(expression), ast.IsElementAccessExpression(expression),
			ast.IsParenthesizedExpression(expression), ast.IsNonNullExpression(expression), ast.IsAsExpression(expression),
			ast.IsCallExpression(expression), ast.IsSpreadElement(expression):
			expression = expression.Expression()
		default:
			return false
		}
	}
}

// boundNames is every name a binding name or pattern declares, with the default expressions inside it.
func boundNames(name *ast.Node) (names []string, defaults []*ast.Node) {
	if name == nil {
		return nil, nil
	}
	if ast.IsIdentifier(name) {
		return []string{name.Text()}, nil
	}
	if !ast.IsObjectBindingPattern(name) && !ast.IsArrayBindingPattern(name) {
		return nil, nil
	}
	for _, element := range name.Elements() {
		if !ast.IsBindingElement(element) {
			continue
		}
		if initial := element.Initializer(); initial != nil {
			defaults = append(defaults, initial)
		}
		if key := element.PropertyName(); key != nil && ast.IsComputedPropertyName(key) {
			defaults = append(defaults, key)
		}
		nestedNames, nestedDefaults := boundNames(element.Name())
		names = append(names, nestedNames...)
		defaults = append(defaults, nestedDefaults...)
	}
	return names, defaults
}

// stateSetters pairs the two names of every hook result destructured as a tuple.
func stateSetters(body *ast.Node) map[string]string {
	setters := map[string]string{}
	for _, statement := range body.Statements() {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if !ast.IsArrayBindingPattern(declaration.Name()) {
				continue
			}
			elements := declaration.Name().Elements()
			if len(elements) != 2 {
				continue
			}
			state, _ := boundNames(elements[0].Name())
			setter, _ := boundNames(elements[1].Name())
			if len(state) == 1 && len(setter) == 1 {
				setters[setter[0]] = state[0]
			}
		}
	}
	return setters
}

func forEachIdentifier(node *ast.Node, visit func(name string)) {
	if ast.IsIdentifier(node) {
		visit(node.Text())
		return
	}
	tsx.ForEachChild(node, func(child *ast.Node) { forEachIdentifier(child, visit) })
}
