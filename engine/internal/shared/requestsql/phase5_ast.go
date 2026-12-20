// Port of lib/performance/request/phase5-ast.ts.
package requestsql

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ARRAY_LOOP_METHODS is a membership set; it is never written or iterated.
var ARRAY_LOOP_METHODS = map[string]bool{"forEach": true, "map": true, "reduce": true, "flatMap": true, "filter": true}

// MAX_SOURCE_DEPTH ports MAX_SOURCE_DEPTH.
const MAX_SOURCE_DEPTH = 3

const maxBranchScopeSpan = 4096

// bindingElementName is element.name of an array or object binding element; nil for the nameless element typescript-go
// uses for an array binding hole (an OmittedExpression in TypeScript).
func bindingElementName(element *ast.Node) *ast.Node {
	if element.Kind != ast.KindBindingElement {
		return nil
	}
	return element.Name()
}

// BindingIdentifiers ports bindingIdentifiers.
func BindingIdentifiers(name *ast.Node, into []*ast.Node) []*ast.Node {
	if name.Kind == ast.KindIdentifier {
		into = append(into, name)
	} else {
		for _, element := range name.Elements() {
			if elementName := bindingElementName(element); elementName != nil {
				into = BindingIdentifiers(elementName, into)
			}
		}
	}
	return into
}

// IsGlobalMethodCall: `Promise.all(...)`, `Promise['all'](...)` or `(JSON).stringify(...)` on the unshadowed global.
func IsGlobalMethodCall(call *ast.Node, global string, method string, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return false
	}
	name, ok := coresyntaxast.StaticMemberName(callee)
	return ok && name == method &&
		coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(callee.Expression()), global, typeChecker)
}

func isArrayIterationCallback(node *ast.Node) bool {
	if !ast.IsArrowFunction(node) && !ast.IsFunctionExpression(node) {
		return false
	}
	parent := tsx.Parent(node)
	if parent == nil || !ast.IsCallExpression(parent) {
		return false
	}
	callee := tsx.Unreparse(parent.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	arguments := tsx.Arguments(parent)
	return ARRAY_LOOP_METHODS[callee.Name().Text()] && len(arguments) > 0 && tsx.Unreparse(arguments[0]) == node
}

// EnclosingLoop returns nil when undefined.
func EnclosingLoop(node *ast.Node) *ast.Node {
	current := tsx.Parent(node)
	for current != nil {
		if coresyntaxast.IsLoopStatement(current) {
			return current
		}
		if isArrayIterationCallback(current) {
			return tsx.Parent(current)
		}
		if ast.IsFunctionLike(current) {
			return nil
		}
		current = tsx.Parent(current)
	}
	return nil
}

// ContainsMatchingNode ports containsMatchingNode; the TS default of stopAtFunctions is true and callers pass it
// explicitly.
func ContainsMatchingNode(root *ast.Node, predicate func(node *ast.Node) bool, stopAtFunctions bool) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if predicate(node) {
			found = true
			return
		}
		if stopAtFunctions && node != root && ast.IsFunctionLike(node) {
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return found
}

// ConstSource: the initializer of a local `const` that `identifier` names directly or destructures, as in
// `const ids = req.body.ids` or `const { ids } = req.body`. Returns nil when undefined.
func ConstSource(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := ValueSymbol(identifier, typeChecker)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	declaration := symbol.Declarations[0]
	if ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(identifier) {
		return nil
	}
	variable := declaration
	if declaration.Kind == ast.KindBindingElement && tsx.Parent(declaration).Kind == ast.KindObjectBindingPattern &&
		declaration.AsBindingElement().DotDotDotToken == nil {
		variable = tsx.Parent(tsx.Parent(declaration))
	}
	if !ast.IsVariableDeclaration(variable) || !ast.IsVariableDeclarationList(tsx.Parent(variable)) {
		return nil
	}
	if !coresyntaxast.HasBitMask(tsx.Parent(variable).Flags, ast.NodeFlagsBlockScoped, ast.NodeFlagsConst) {
		return nil
	}
	initializer := sharedmisc.UnwrapExpression(variable.Initializer())
	if initializer != nil && !ast.IsFunctionLike(initializer) {
		return initializer
	}
	return nil
}

// ValueSymbol returns nil when undefined.
func ValueSymbol(identifier *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	parent := tsx.Parent(identifier)
	if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == identifier {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent)
	}
	return typeChecker.GetSymbolAtLocation(identifier)
}

type soleAssignmentResult struct {
	target *ast.Node
	value  *ast.Node
}

func soleAssignment(branch *ast.Node) *soleAssignmentResult {
	statement := branch
	if branch != nil && ast.IsBlock(branch) && len(tsx.Statements(branch)) == 1 {
		statement = tsx.Statements(branch)[0]
	}
	if statement == nil || !ast.IsExpressionStatement(statement) {
		return nil
	}
	expression := sharedmisc.UnwrapExpression(statement.Expression())
	if ast.IsBinaryExpression(expression) {
		binary := expression.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindEqualsToken && ast.IsIdentifier(binary.Left) {
			return &soleAssignmentResult{target: binary.Left, value: binary.Right}
		}
	}
	return nil
}

// ConditionalAssignments: a loop-local let initialized on each branch and read immediately afterward cannot carry a
// previous item's value.
func ConditionalAssignments(identifier *ast.Node, loop *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	binding := ValueSymbol(identifier, typeChecker)
	var declaration *ast.Node
	if binding != nil {
		declaration = binding.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() != nil {
		return []*ast.Node{}
	}
	list := tsx.Parent(declaration)
	if !ast.IsVariableDeclarationList(list) ||
		!coresyntaxast.HasBitMask(list.Flags, ast.NodeFlagsBlockScoped, ast.NodeFlagsLet) ||
		len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return []*ast.Node{}
	}
	declarationStatement := tsx.Parent(list)
	block := tsx.Parent(declarationStatement)
	if !ast.IsVariableStatement(declarationStatement) || !ast.IsBlock(block) || block.Pos() < loop.Pos() ||
		block.End() > loop.End() || blockSpan(block) > maxBranchScopeSpan {
		return []*ast.Node{}
	}
	statements := tsx.Statements(block)
	index := indexOfNode(statements, declarationStatement)
	choice := nodeAt(statements, index+1)
	use := tsx.FindAncestor(identifier, func(ancestor *ast.Node) bool { return tsx.Parent(ancestor) == block })
	if choice == nil || !ast.IsIfStatement(choice) || use == nil || nodeAt(statements, index+2) != use {
		return []*ast.Node{}
	}
	ifStatement := choice.AsIfStatement()
	first := soleAssignment(ifStatement.ThenStatement)
	second := soleAssignment(ifStatement.ElseStatement)
	if first == nil || second == nil || ValueSymbol(first.target, typeChecker) != binding ||
		ValueSymbol(second.target, typeChecker) != binding {
		return []*ast.Node{}
	}
	references, _ := sharedmisc.IdentifiersByName(block).Get(identifier.Text())
	// A read before serialization could hand the object to a mutator, even without rebinding it.
	nonMutatingRead := func(reference *ast.Node) bool {
		parent := tsx.Parent(reference)
		if ast.IsTypeOfExpression(parent) {
			return true
		}
		if ast.IsConditionalExpression(parent) {
			conditional := parent.AsConditionalExpression()
			var alternate *ast.Node
			if reference == tsx.Unreparse(conditional.WhenTrue) {
				alternate = conditional.WhenFalse
			} else if reference == tsx.Unreparse(conditional.WhenFalse) {
				alternate = conditional.WhenTrue
			}
			if alternate != nil && alternate.Pos() <= identifier.Pos() && alternate.End() >= identifier.End() {
				return true
			}
		}
		if !ast.IsBinaryExpression(parent) {
			return false
		}
		binary := parent.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		return (operator == ast.KindEqualsEqualsEqualsToken || operator == ast.KindExclamationEqualsEqualsToken) &&
			reference == tsx.Unreparse(binary.Left) &&
			(ast.IsStringLiteralLike(binary.Right) ||
				(ast.IsIdentifier(binary.Right) && binary.Right.Text() == "undefined" &&
					coresyntaxast.IsUnshadowedGlobal(binary.Right, "undefined", typeChecker)))
	}
	for _, reference := range references {
		if reference != declaration.Name() && reference != first.target && reference != second.target &&
			ValueSymbol(reference, typeChecker) == binding &&
			(ast.IsAssignmentTarget(reference) || (reference.Pos() < identifier.Pos() && !nonMutatingRead(reference))) {
			return []*ast.Node{}
		}
	}
	return []*ast.Node{first.value, second.value}
}

// blockSpan is `block.end - block.pos` in UTF-16 units.
func blockSpan(block *ast.Node) int {
	text := ast.GetSourceFileOfNode(block).Text()
	return tsx.UTF16Offset(text, block.End()) - tsx.UTF16Offset(text, block.Pos())
}

// indexOfNode is `list.indexOf(node)`.
func indexOfNode(list []*ast.Node, node *ast.Node) int {
	for index, candidate := range list {
		if candidate == node {
			return index
		}
	}
	return -1
}

// nodeAt is `list[index]`, nil for an index outside the list.
func nodeAt(list []*ast.Node, index int) *ast.Node {
	if index < 0 || index >= len(list) {
		return nil
	}
	return list[index]
}

func isDirectSerializationOutput(statement *ast.Node, serialize *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsReturnStatement(statement) {
		return sharedmisc.UnwrapExpression(statement.Expression()) == serialize
	}
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	output := sharedmisc.UnwrapExpression(statement.Expression())
	if !ast.IsCallExpression(output) || len(tsx.Arguments(output)) != 1 {
		return false
	}
	callee := sharedmisc.UnwrapExpression(output.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !ast.IsIdentifier(callee.Expression()) ||
		callee.Name().Text() != "push" || sharedmisc.UnwrapExpression(tsx.Arguments(output)[0]) != serialize {
		return false
	}
	name, ok := collections.StandardInterface(output, typeChecker)
	return ok && name == "Array"
}

// FreshSelectedProperty returns nil when undefined.
func FreshSelectedProperty(value *ast.Node, serialize *ast.Node, typeChecker *checker.Checker) *ast.Node {
	selected := sharedmisc.UnwrapExpression(value)
	if !ast.IsPropertyAccessExpression(selected) && !ast.IsElementAccessExpression(selected) {
		return nil
	}
	receiver := sharedmisc.UnwrapExpression(selected.Expression())
	key, hasKey := coresyntaxast.StaticMemberName(selected)
	if !ast.IsIdentifier(receiver) || !hasKey {
		return nil
	}
	var statement *ast.Node
	if tsx.Parent(serialize) != nil {
		statement = tsx.FindAncestor(serialize, func(node *ast.Node) bool {
			parent := tsx.Parent(node)
			return parent != nil && ast.IsBlock(parent)
		})
	}
	if statement == nil || !ast.IsBlock(tsx.Parent(statement)) || !isDirectSerializationOutput(statement, serialize, typeChecker) {
		return nil
	}
	statements := tsx.Statements(tsx.Parent(statement))
	var previous *ast.Node
	for index, candidate := range statements {
		if nodeAt(statements, index+1) == statement {
			previous = candidate
			break
		}
	}
	if previous == nil || !ast.IsVariableStatement(previous) ||
		len(previous.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return nil
	}
	previousDeclaration := previous.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
	receiverSymbol := ValueSymbol(receiver, typeChecker)
	if receiverSymbol == nil || len(receiverSymbol.Declarations) == 0 || receiverSymbol.Declarations[0] != previousDeclaration {
		return nil
	}
	source := ConstSource(receiver, typeChecker)
	if source == nil || !ast.IsObjectLiteralExpression(source) {
		return nil
	}
	property, _ := coresyntaxast.EffectiveProperty(source, key, nil, 0)
	if property == nil {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return property.Initializer()
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	return nil
}

// SingleUseConstSource: additional references can create aliases or modify the initializer before this use. Returns
// nil when undefined.
func SingleUseConstSource(reference *ast.Node, typeChecker *checker.Checker) *ast.Node {
	source := ConstSource(reference, typeChecker)
	if source == nil {
		return nil
	}
	binding := ValueSymbol(reference, typeChecker)
	var declaration *ast.Node
	if binding != nil {
		declaration = binding.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	references, _ := sharedmisc.IdentifiersByName(ast.GetSourceFileOfNode(reference).AsNode()).Get(reference.Text())
	for _, node := range references {
		if node != declaration.Name() && node != reference && ValueSymbol(node, typeChecker) == binding {
			return nil
		}
	}
	return source
}
