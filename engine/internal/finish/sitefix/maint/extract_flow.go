package maint

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maxParameters = 4

var (
	// Types that cannot be written back as they are, or that hide what the code expects.
	unprintableType = regexp.MustCompile(`\bany\b|import\(|\.\.\.`)
	// A parameter typed like this would not give the block what the original site had.
	uselessParameterType = regexp.MustCompile(`^(\{` + jsSpaceClass + `*\}|unknown|never|object|Object)$`)
)

// jsSpaceClass is JavaScript's \s.
const jsSpaceClass = `[\t\n\v\f\r \x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]`

const extractionTypeFormat = checker.TypeFormatFlagsNoTruncation | checker.TypeFormatFlagsUseAliasDefinedOutsideCurrentScope

var mutatingMethods = map[string]bool{
	"push": true, "pop": true, "shift": true, "unshift": true, "splice": true, "sort": true, "reverse": true,
	"fill": true, "copyWithin": true, "add": true, "set": true, "delete": true, "clear": true, "append": true,
}

// freeVariable is a local variable the statement uses, with every reference and write in the container.
type freeVariable struct {
	symbol      *ast.Symbol
	declaration *ast.Node
	first       *ast.Node
	writes      []*ast.Node
	references  func() []*ast.Node
}

// accessRoot is the identifier, or `this`, at the start of an access chain such as `a.b[c].d()`.
func accessRoot(expression *ast.Node) *ast.Node {
	current := expression
	for {
		switch current.Kind {
		case ast.KindPropertyAccessExpression, ast.KindElementAccessExpression, ast.KindNonNullExpression,
			ast.KindParenthesizedExpression, ast.KindCallExpression:
			current = tsx.Unreparse(current.Expression())
			continue
		}
		break
	}
	if ast.IsIdentifier(current) || current.Kind == ast.KindThisKeyword {
		return current
	}
	return nil
}

// mutatedExpressions is what the node changes: assignment and increment targets, deleted members, and the receiver
// of a call that mutates it.
func mutatedExpressions(node *ast.Node) []*ast.Node {
	switch {
	case isAssignment(node):
		return []*ast.Node{node.AsBinaryExpression().Left}
	case isIncrement(node):
		return []*ast.Node{incrementOperand(node)}
	case node.Kind == ast.KindDeleteExpression:
		return []*ast.Node{tsx.Unreparse(node.Expression())}
	case node.Kind == ast.KindCallExpression && tsx.Unreparse(node.Expression()).Kind == ast.KindPropertyAccessExpression:
		callee := tsx.Unreparse(node.Expression())
		if mutatingMethods[callee.Name().Text()] {
			return []*ast.Node{tsx.Unreparse(callee.Expression())}
		}
	}
	return nil
}

// writtenIdentifiers are the identifiers a node writes to, including destructuring.
func writtenIdentifiers(node *ast.Node) []*ast.Node {
	var target *ast.Node
	switch {
	case isAssignment(node):
		target = node.AsBinaryExpression().Left
	case isIncrement(node):
		target = incrementOperand(node)
	case (node.Kind == ast.KindForOfStatement || node.Kind == ast.KindForInStatement) &&
		node.Initializer().Kind != ast.KindVariableDeclarationList:
		target = node.Initializer()
	}
	if target == nil {
		return nil
	}
	var identifiers []*ast.Node
	var walk func(part *ast.Node)
	walk = func(part *ast.Node) {
		switch {
		case ast.IsIdentifier(part):
			identifiers = append(identifiers, part)
		case part.Kind == ast.KindShorthandPropertyAssignment:
			identifiers = append(identifiers, part.Name())
		case part.Kind == ast.KindPropertyAssignment:
			walk(tsx.Unreparse(part.Initializer()))
		case part.Kind == ast.KindArrayLiteralExpression, part.Kind == ast.KindObjectLiteralExpression,
			part.Kind == ast.KindParenthesizedExpression, part.Kind == ast.KindSpreadElement,
			part.Kind == ast.KindSpreadAssignment,
			ast.IsBinaryExpression(part) && part.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken:
			forEachChild(part, walk)
		}
	}
	walk(target)
	return identifiers
}

// insideClosure: node runs inside a function that does not hold declaration.
func insideClosure(node *ast.Node, declaration *ast.Node) bool {
	for current := parent(node); current != nil; current = parent(current) {
		if contains(current, declaration) {
			return false
		}
		if functionWithBody(current) {
			return true
		}
	}
	return false
}

const memberSymbols = ast.SymbolFlagsProperty | ast.SymbolFlagsMethod | ast.SymbolFlagsAccessor

// isLocal: a binding of the container that the new function cannot see.
func isLocal(declaration *ast.Node, container *ast.Node) bool {
	if !contains(container, declaration) || declaration == container {
		return false
	}
	list := bindingList(declaration)
	return list == nil || parent(list) != container
}

func walkDescendants(node *ast.Node, visit func(node *ast.Node)) {
	visit(node)
	forEachChild(node, func(child *ast.Node) { walkDescendants(child, visit) })
}

// freeVariables are the local variables the statement uses, in order of first use; false when it uses a local
// function, class or type.
func freeVariables(statement *ast.Node, container *ast.Node, typeChecker *checker.Checker) ([]*freeVariable, bool) {
	var found []*freeVariable
	bySymbol := map[*ast.Symbol]*freeVariable{}
	var wantedNames map[string]bool
	hasWantedName := func(name string) bool {
		if wantedNames != nil {
			return wantedNames[name]
		}
		for _, variable := range found {
			if variable.first.Text() == name {
				return true
			}
		}
		return false
	}
	ensureWantedNames := func() {
		if wantedNames != nil || len(found) <= 8 {
			return
		}
		wantedNames = make(map[string]bool, len(found))
		for _, variable := range found {
			wantedNames[variable.first.Text()] = true
		}
	}
	var referencesBySymbol map[*ast.Symbol][]*ast.Node
	references := func(symbol *ast.Symbol) []*ast.Node {
		if referencesBySymbol == nil {
			ensureWantedNames()
			referencesBySymbol = map[*ast.Symbol][]*ast.Node{}
			for _, variable := range found {
				referencesBySymbol[variable.symbol] = []*ast.Node{}
			}
			walkDescendants(container, func(node *ast.Node) {
				if !ast.IsIdentifier(node) || !hasWantedName(node.Text()) {
					return
				}
				if symbol := symbolOf(typeChecker, node); symbol != nil {
					if list, ok := referencesBySymbol[symbol]; ok {
						referencesBySymbol[symbol] = append(list, node)
					}
				}
			})
		}
		return referencesBySymbol[symbol]
	}
	blocked := false
	capture := func(node *ast.Node) {
		symbol := symbolOf(typeChecker, node)
		declaration := declarationOfSymbol(symbol)
		if declaration == nil || contains(statement, declaration) || !isLocal(declaration, container) {
			return
		}
		if symbol.Flags&ast.SymbolFlagsVariable == 0 {
			if symbol.Flags&memberSymbols == 0 {
				blocked = true
			}
			return
		}
		if bySymbol[symbol] != nil {
			return
		}
		variable := &freeVariable{symbol: symbol, declaration: declaration, first: node}
		variable.references = func() []*ast.Node { return references(variable.symbol) }
		bySymbol[symbol] = variable
		found = append(found, variable)
		// Building a collection inside the extracted function can remove at most one parameter.
		if len(found) > maxParameters+1 {
			blocked = true
		}
	}
	var walk func(node *ast.Node)
	walk = func(node *ast.Node) {
		if blocked {
			return
		}
		if ast.IsIdentifier(node) {
			capture(node)
		}
		forEachChild(node, walk)
	}
	walk(statement)
	if blocked {
		return nil, false
	}
	if len(found) == 0 {
		return []*freeVariable{}, true
	}
	ensureWantedNames()
	walkDescendants(container, func(node *ast.Node) {
		for _, identifier := range writtenIdentifiers(node) {
			if !hasWantedName(identifier.Text()) {
				continue
			}
			if symbol := symbolOf(typeChecker, identifier); symbol != nil {
				if variable := bySymbol[symbol]; variable != nil {
					variable.writes = append(variable.writes, identifier)
				}
			}
		}
	})
	return found, true
}

func isLetVariable(declaration *ast.Node) bool {
	list := bindingList(declaration)
	return list != nil && list.Flags&ast.NodeFlagsLet != 0
}

// returnedVariable is the one variable the function hands back (nil for none); false when the parameters would not
// behave like the variables they copy.
func returnedVariable(statement *ast.Node, container *ast.Node, variables []*freeVariable) (*freeVariable, bool) {
	var returned *freeVariable
	for _, variable := range variables {
		declaration, writes := variable.declaration, variable.writes
		// Read before its declaration runs, the copy would throw where the original code did not.
		if declaration.Pos() > statement.Pos() {
			return nil, false
		}
		if len(writes) == 0 {
			continue
		}
		for _, write := range writes {
			if insideClosure(write, declaration) {
				return nil, false
			}
		}
		for _, reference := range variable.references() {
			if contains(statement, reference) && insideClosure(reference, declaration) {
				return nil, false
			}
		}
		writesHere := false
		for _, write := range writes {
			if contains(statement, write) {
				writesHere = true
				break
			}
		}
		if !writesHere {
			continue
		}
		if returned != nil || !isLetVariable(declaration) {
			return nil, false
		}
		for _, reference := range variable.references() {
			if insideClosure(reference, declaration) {
				return nil, false
			}
		}
		returned = variable
	}
	// A throw halfway through would leave the copy's changes behind, where a surrounding try could still look.
	if returned != nil {
		for node := parent(statement); node != nil && node != container; node = parent(node) {
			if node.Kind == ast.KindTryStatement {
				return nil, false
			}
		}
	}
	return returned, true
}

var emptyCollectionConstructors = map[string]bool{"Map": true, "Set": true, "WeakMap": true, "WeakSet": true}

func isEmptyCollection(initializer *ast.Node) bool {
	if initializer == nil {
		return false
	}
	switch initializer.Kind {
	case ast.KindArrayLiteralExpression:
		return len(initializer.Elements()) == 0
	case ast.KindObjectLiteralExpression:
		return len(initializer.Properties()) == 0
	case ast.KindNewExpression:
		callee := initializer.Expression()
		return ast.IsIdentifier(callee) && emptyCollectionConstructors[callee.Text()] && len(initializer.Arguments()) == 0
	}
	return false
}

// mutatesOnly: the statement changes the variable and nothing else that outlives it.
func mutatesOnly(statement *ast.Node, variable *freeVariable, typeChecker *checker.Checker) bool {
	mutatesVariable, mutatesOther := false, false
	walkDescendants(statement, func(node *ast.Node) {
		for _, expression := range mutatedExpressions(node) {
			root := accessRoot(expression)
			var symbol *ast.Symbol
			if root != nil && ast.IsIdentifier(root) {
				symbol = symbolOf(typeChecker, root)
			}
			declaration := declarationOfSymbol(symbol)
			if symbol != nil && symbol == variable.symbol {
				mutatesVariable = true
			} else if declaration == nil || !contains(statement, declaration) {
				mutatesOther = true
			}
		}
	})
	return mutatesVariable && !mutatesOther
}

// builtCollection is the empty collection the statement fills for the code after it.
type builtCollection struct {
	variable             *freeVariable
	declarationStatement *ast.Node
}

func findBuiltCollection(statement *ast.Node, variables []*freeVariable, typeChecker *checker.Checker) *builtCollection {
	block := parent(statement)
	if block.Kind != ast.KindBlock {
		return nil
	}
	siblings := tsx.Statements(block)
	index := indexOfNode(siblings, statement)
	if index < 1 || siblings[index-1].Kind != ast.KindVariableStatement {
		return nil
	}
	declarationStatement := siblings[index-1]
	list := declarationStatement.AsVariableStatement().DeclarationList
	declarations := list.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 || list.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	declaration := declarations[0]
	if !ast.IsIdentifier(declaration.Name()) || !isEmptyCollection(tsx.Unreparse(declaration.Initializer())) {
		return nil
	}
	var variable *freeVariable
	for _, candidate := range variables {
		if candidate.declaration == declaration {
			variable = candidate
			break
		}
	}
	if variable == nil {
		return nil
	}
	usedAfter, usedElsewhereBefore := false, false
	for _, reference := range variable.references() {
		if reference.Pos() >= statement.End() {
			usedAfter = true
		}
		if reference != declaration.Name() && reference.End() <= statement.Pos() {
			usedElsewhereBefore = true
		}
	}
	if !usedAfter || usedElsewhereBefore || !mutatesOnly(statement, variable, typeChecker) {
		return nil
	}
	return &builtCollection{variable: variable, declarationStatement: declarationStatement}
}

// typedParameters is `name: Type` for each parameter; false when a type cannot be written down. When a type prints a
// union whose order TypeScript and typescript-go could disagree on, unordered is true so callers can still reject the
// extraction for order-independent reasons before falling back to JavaScript.
func typedParameters(variables []*freeVariable, returned *freeVariable, typeChecker *checker.Checker, enclosing *ast.Node) (parameters []string, unordered bool, ok bool) {
	parameters = []string{}
	for _, variable := range variables {
		var variableType *checker.Type
		if variable == returned {
			variableType = typeChecker.GetTypeOfSymbol(variable.symbol)
		} else {
			variableType = typeChecker.GetTypeAtLocation(variable.first)
		}
		// The checker ends object types with `; }`, where formatters write ` }`.
		raw, ordered := orderedTypeText(typeChecker, variableType, enclosing, extractionTypeFormat)
		typeText := strings.ReplaceAll(raw, "; }", " }")
		if unprintableType.MatchString(typeText) || uselessParameterType.MatchString(jskit.Trim(typeText)) {
			return nil, false, false
		}
		if !ordered {
			unordered = true
		}
		parameters = append(parameters, variable.symbol.Name+": "+typeText)
	}
	return parameters, unordered, true
}

// dataFlow is what the new function receives and gives back.
type dataFlow struct {
	returned  *freeVariable
	built     *builtCollection
	variables []*freeVariable
}

func dataFlowOf(statement *ast.Node, container *ast.Node, typeChecker *checker.Checker) (dataFlow, bool) {
	allVariables, ok := freeVariables(statement, container, typeChecker)
	if !ok {
		return dataFlow{}, false
	}
	returned, ok := returnedVariable(statement, container, allVariables)
	if !ok {
		return dataFlow{}, false
	}
	var built *builtCollection
	if returned == nil {
		built = findBuiltCollection(statement, allVariables, typeChecker)
	}
	variables := []*freeVariable{}
	for _, variable := range allVariables {
		if built == nil || variable != built.variable {
			variables = append(variables, variable)
		}
	}
	if len(variables) > maxParameters {
		return dataFlow{}, false
	}
	return dataFlow{returned: returned, built: built, variables: variables}, true
}
