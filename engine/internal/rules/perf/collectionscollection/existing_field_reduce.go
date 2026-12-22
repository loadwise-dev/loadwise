// Port of lib/performance/collections/existing-field-reduce.ts.
package collectionscollection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func sameName(node, name *ast.Node) bool {
	return ast.IsIdentifier(node) && node.Text() == name.Text()
}

// Both forms below skip an absent property. The copied seed can be wide, but
// each step transforms an existing value instead of growing a new dictionary.
func skipsAbsentArray(statement, value, accumulator *ast.Node, context *rule.Context) bool {
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
		return false
	}
	exit := statement.AsIfStatement().ThenStatement
	if ast.IsBlock(exit) && len(tsx.Statements(exit)) == 1 {
		exit = tsx.Statements(exit)[0]
	}
	if !ast.IsReturnStatement(exit) || exit.Expression() == nil || !sameName(tsx.Unreparse(exit.Expression()), accumulator) {
		return false
	}
	test := tsx.Unreparse(statement.Expression())
	if ast.IsBinaryExpression(test) && test.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken {
		test = tsx.Unreparse(test.AsBinaryExpression().Right)
	}
	if !ast.IsPrefixUnaryExpression(test) || test.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken {
		return false
	}
	call := tsx.Unreparse(test.AsPrefixUnaryExpression().Operand)
	if !coresyntaxast.IsMemberCall(call) {
		return false
	}
	member := tsx.Unreparse(call.Expression())
	receiver := tsx.Unreparse(member.Expression())
	binding := astkit.ValueDeclaration(receiver, context.Checker)
	return binding != nil && reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(binding)) &&
		ast.IsIdentifier(receiver) && receiver.Text() == "Array" && member.Name().Text() == "isArray" &&
		len(tsx.Arguments(call)) == 1 && sameName(metadataFirstArgument(call), value)
}

func parameterBinding(source *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(source) {
		return nil
	}
	binding := astkit.ValueDeclaration(source, typeChecker)
	if binding == nil {
		return nil
	}
	if ast.IsParameterDeclaration(binding) {
		return binding
	}
	if ast.IsBindingElement(binding) && ast.IsObjectBindingPattern(tsx.Parent(binding)) && ast.IsParameterDeclaration(tsx.Parent(tsx.Parent(binding))) {
		return binding
	}
	return nil
}

func updatesExistingField(call, input, spread *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	// Iterating a dictionary's own keys while cloning it still costs O(n²).
	// Require separate parameters and reject derived lists or local aliases.
	seed := tsx.Unreparse(core.ElementOrNil(tsx.Arguments(call), 1))
	if seed == nil {
		return false
	}
	source := collections.EnumeratedArgument(input, typeChecker)
	if source == nil {
		source = input
	}
	seedBinding := parameterBinding(seed, typeChecker)
	sourceBinding := parameterBinding(source, typeChecker)
	if seedBinding == nil || sourceBinding == nil || seedBinding == sourceBinding {
		return false
	}
	writes := collections.WrittenBindings(ast.GetSourceFileOfNode(call).AsNode(), typeChecker)
	if writes.Reassigned.Has(typeChecker.GetSymbolAtLocation(seed)) || writes.Reassigned.Has(typeChecker.GetSymbolAtLocation(source)) {
		return false
	}
	callback := collections.SyncCallback(metadataFirstArgument(call))
	if callback == nil || len(tsx.Parameters(callback)) == 0 {
		return false
	}
	accumulator := tsx.Parameters(callback)[0].Name()
	body := tsx.Unreparse(callback.Body())
	if accumulator == nil || !ast.IsIdentifier(accumulator) || !ast.IsBlock(body) {
		return false
	}
	literal := tsx.Parent(spread)
	if !ast.IsObjectLiteralExpression(literal) || len(literal.Properties()) != 2 || literal.Properties()[0] != spread {
		return false
	}
	field := literal.Properties()[1]
	if !ast.IsPropertyAssignment(field) || !ast.IsComputedPropertyName(field.Name()) || !ast.IsIdentifier(tsx.Unreparse(field.Name().Expression())) {
		return false
	}
	key := tsx.Unreparse(field.Name().Expression())
	statements := tsx.Statements(body)
	first := core.FirstOrNil(statements)
	if first == nil || !ast.IsVariableStatement(first) {
		return false
	}
	list := first.AsVariableStatement().DeclarationList
	if !coresyntaxast.HasBitMask(list.Flags, ast.NodeFlagsBlockScoped, ast.NodeFlagsConst) {
		return false
	}
	declaration := core.FirstOrNil(list.AsVariableDeclarationList().Declarations.Nodes)
	if declaration == nil || declaration.Initializer() == nil || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	read := tsx.Unreparse(declaration.Initializer())
	if !ast.IsElementAccessExpression(read) || !sameName(ast.SkipOuterExpressions(read.Expression(), ast.OEKAll), accumulator) ||
		!sameName(tsx.Unreparse(read.AsElementAccessExpression().ArgumentExpression), key) {
		return false
	}
	parameter := astkit.ValueDeclaration(key, typeChecker)
	if parameter == nil || tsx.FindAncestor(parameter, ast.IsParameterDeclaration) != core.ElementOrNil(tsx.Parameters(callback), 1) {
		return false
	}
	if collections.MayChange(typeChecker.GetSymbolAtLocation(accumulator), body, typeChecker) {
		return false
	}
	if collections.WrittenBindings(body, typeChecker).Reassigned.Has(typeChecker.GetSymbolAtLocation(key)) {
		return false
	}
	last := core.LastOrNil(statements)
	if last == nil || !ast.IsReturnStatement(last) || last.Expression() == nil {
		return false
	}
	result := tsx.Unreparse(last.Expression())
	if result == literal {
		return skipsAbsentArray(statements[1], declaration.Name(), accumulator, context)
	}
	return len(statements) == 2 && ast.IsConditionalExpression(result) && tsx.Unreparse(result.AsConditionalExpression().WhenTrue) == literal &&
		requiresString(result, declaration.Name(), accumulator)
}

func requiresString(result, value, accumulator *ast.Node) bool {
	if !ast.IsConditionalExpression(result) || !sameName(tsx.Unreparse(result.AsConditionalExpression().WhenFalse), accumulator) {
		return false
	}
	test := tsx.Unreparse(result.AsConditionalExpression().Condition)
	if ast.IsBinaryExpression(test) && test.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		test = tsx.Unreparse(test.AsBinaryExpression().Left)
	}
	if !ast.IsBinaryExpression(test) || test.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return false
	}
	left, right := tsx.Unreparse(test.AsBinaryExpression().Left), tsx.Unreparse(test.AsBinaryExpression().Right)
	return ast.IsTypeOfExpression(left) && sameName(tsx.Unreparse(left.Expression()), value) && ast.IsStringLiteral(right) && right.Text() == "string"
}
