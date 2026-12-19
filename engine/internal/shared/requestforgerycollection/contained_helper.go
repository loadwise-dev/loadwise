// Port of lib/security/request-forgery/contained-helper.ts.
//
// A path from a same-file helper that returns null outside the base directory: every non-nullish
// return is contained, and the caller checks the result before using it.
package requestforgerycollection

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/queryloopsguard"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

func helperDeclaration(call *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	callee := strip(tsx.Unreparse(call.Expression()))
	var name *ast.Node
	if ast.IsIdentifier(callee) {
		name = callee
	} else if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name()
	}
	thisReceiver := ast.IsPropertyAccessExpression(callee) && tsx.Unreparse(callee.Expression()).Kind == ast.KindThisKeyword
	if name == nil || (ast.IsPropertyAccessExpression(callee) && !thisReceiver) {
		return nil
	}
	symbol := context.Checker.GetSymbolAtLocation(name)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	isHelper := declaration != nil && (ast.IsFunctionDeclaration(declaration) || ast.IsMethodDeclaration(declaration))
	if !isHelper || declaration.Body() == nil || ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(call) {
		return nil
	}
	return declaration
}

func returnStatements(body *ast.Node) []*ast.Node {
	returns := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsReturnStatement(node) {
			returns = append(returns, node)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return returns
}

func isNullishReturn(statement *ast.Node, context *model.SecurityRuleContext) bool {
	expression := tsx.Unreparse(statement.Expression())
	return expression == nil || coresyntaxast.StaticNullish(expression, context.Checker)
}

// Every non-nullish return is contained, and there is at least one.
func returnsOnlyContainedPaths(helper *ast.Node, context *model.SecurityRuleContext) bool {
	if helper.Body() == nil {
		return false
	}
	values := []*ast.Node{}
	for _, statement := range returnStatements(helper.Body()) {
		if !isNullishReturn(statement, context) {
			values = append(values, statement)
		}
	}
	if len(values) == 0 {
		return false
	}
	for _, statement := range values {
		expression := tsx.Unreparse(statement.Expression())
		if expression == nil || !queryloopsguard.IsContainedPath(statement, expression, context) {
			return false
		}
	}
	return true
}

func isNullCheckOf(condition *ast.Node, truth bool, variable *ast.Node, context *model.SecurityRuleContext) bool {
	subject := context.Checker.GetSymbolAtLocation(variable)
	sameSubject := func(node *ast.Node) bool {
		value := strip(node)
		return ast.IsIdentifier(value) && context.Checker.GetSymbolAtLocation(value) == subject
	}
	if sameSubject(condition) {
		return truth
	}
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	binary := condition.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	notEqual := operator == ast.KindExclamationEqualsToken || operator == ast.KindExclamationEqualsEqualsToken
	equal := operator == ast.KindEqualsEqualsToken || operator == ast.KindEqualsEqualsEqualsToken
	if !notEqual && !equal {
		return false
	}
	left := tsx.Unreparse(binary.Left)
	right := tsx.Unreparse(binary.Right)
	var nullSide *ast.Node
	if sameSubject(left) {
		nullSide = right
	} else if sameSubject(right) {
		nullSide = left
	}
	return nullSide != nil && coresyntaxast.StaticNullish(nullSide, context.Checker) && truth == notEqual
}

// IsContainedByHelper: `const filePath = this.resolveStoragePath(key); if (!filePath) return null; readFile(filePath)`.
func IsContainedByHelper(sink *ast.Node, argument *ast.Node, context *model.SecurityRuleContext) bool {
	variable := strip(argument)
	if !ast.IsIdentifier(variable) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(variable)
	if symbol == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		!coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return false
	}
	initializer := strip(tsx.Unreparse(declaration.Initializer()))
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return false
	}
	helper := helperDeclaration(initializer, context)
	if helper == nil || !returnsOnlyContainedPaths(helper, context) {
		return false
	}
	return taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
		return isNullCheckOf(condition, truth, variable, context)
	})
}

// A method can normalize a path in several branches and then check the final value.
// Require the comparison, rejecting guard and sole return to be adjacent.
func rejectsOutsideRoot(call *ast.Node, context *model.SecurityRuleContext) bool {
	typeChecker := context.Checker
	var helper *ast.Node
	if signature := typeChecker.GetResolvedSignature(call); signature != nil {
		helper = signature.Declaration()
	}
	if helper == nil || !ast.IsMethodDeclaration(helper) || helper.Body() == nil ||
		!queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(helper)) {
		return false
	}
	if len(helper.Decorators()) > 0 || helper.AsMethodDeclaration().AsteriskToken != nil {
		return false
	}
	if modifiers := helper.Modifiers(); modifiers != nil {
		for _, modifier := range modifiers.Nodes {
			if modifier.Kind == ast.KindAsyncKeyword {
				return false
			}
		}
	}
	// `statements.slice(-3)` destructured: a body with fewer than three statements leaves the later names undefined,
	// and the predicates below throw on undefined as they do in JavaScript (a nil dereference here).
	bodyStatements := tsx.Statements(helper.Body())
	lastThree := bodyStatements
	if len(lastThree) > 3 {
		lastThree = lastThree[len(lastThree)-3:]
	}
	comparison := nodeAt(lastThree, 0)
	guard := nodeAt(lastThree, 1)
	result := nodeAt(lastThree, 2)
	if comparison == nil || !ast.IsVariableStatement(comparison) || !ast.IsIfStatement(guard) || !ast.IsReturnStatement(result) {
		return false
	}
	resultExpression := tsx.Unreparse(result.Expression())
	if len(returnStatements(helper.Body())) != 1 || resultExpression == nil || !ast.IsIdentifier(resultExpression) {
		return false
	}
	target := typeChecker.GetSymbolAtLocation(resultExpression)
	if target == nil ||
		target.ValueDeclaration == nil ||
		!ast.IsVariableDeclaration(target.ValueDeclaration) ||
		target.ValueDeclaration.Parent.Parent.Parent != helper.Body() ||
		isReassigned(guard, target, typeChecker) {
		return false
	}
	declarations := comparison.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 {
		return false
	}
	relative := declarations[0]
	if !ast.IsIdentifier(relative.Name()) || secmisc.ConstantDeclaration(relative.Name(), typeChecker) == nil {
		return false
	}
	initializer := tsx.Unreparse(relative.Initializer())
	if !pathCall(initializer, "relative", context) ||
		!secmisc.SameValue(nodeAt(tsx.Arguments(initializer), 1), resultExpression, typeChecker) {
		return false
	}
	root := nodeAt(tsx.Arguments(initializer), 0)
	if root == nil || !ast.IsIdentifier(root) {
		return false
	}
	var resolved *ast.Node
	if rootDeclaration := secmisc.ConstantDeclaration(root, typeChecker); rootDeclaration != nil {
		resolved = tsx.Unreparse(rootDeclaration.Initializer())
	}
	if !pathCall(resolved, "resolve", context) || len(tsx.Arguments(resolved)) != 1 {
		return false
	}
	base := tsx.Arguments(resolved)[0]
	if !(ast.IsStringLiteralLike(base) && base.Text() != "") &&
		!(ast.IsPropertyAccessExpression(base) && tsx.Unreparse(base.Expression()).Kind == ast.KindThisKeyword) {
		return false
	}
	relativeName := relative.Name()
	return queryloopsguard.HasRelativeBoundary(result, func(value *ast.Node) bool {
		return secmisc.SameValue(value, relativeName, typeChecker)
	}, context)
}

// CheckedHelperReason returns "" where the TypeScript returns undefined (every reason is non-empty).
// An inherited validator may be overridden, so keep this case available for review.
func CheckedHelperReason(sink *ast.Node, argument *ast.Node, context *model.SecurityRuleContext) string {
	typeChecker := context.Checker
	if !ast.IsIdentifier(argument) {
		return ""
	}
	symbol := typeChecker.GetSymbolAtLocation(argument)
	if symbol == nil {
		return ""
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil ||
		!ast.IsVariableDeclaration(declaration) ||
		declaration.Initializer() != nil ||
		!ast.IsIdentifier(declaration.Name()) {
		return ""
	}
	statement := declaration.Parent.Parent
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(statement.Parent) {
		return ""
	}
	block := statement.Parent
	blockStatements := tsx.Statements(block)
	index := indexOfNode(blockStatements, statement)
	attempt := nodeAt(blockStatements, index+1)
	use := nodeAt(blockStatements, index+2)
	if attempt == nil ||
		!ast.IsTryStatement(attempt) ||
		attempt.AsTryStatement().CatchClause == nil ||
		attempt.AsTryStatement().FinallyBlock != nil ||
		use == nil ||
		sink.Pos() < use.Pos() ||
		sink.End() > use.End() {
		return ""
	}
	catchStatements := tsx.Statements(attempt.AsTryStatement().CatchClause.AsCatchClause().Block)
	var exit *ast.Node
	if len(catchStatements) > 0 {
		exit = catchStatements[len(catchStatements)-1]
	}
	if exit == nil || !(ast.IsReturnStatement(exit) || ast.IsThrowStatement(exit)) {
		return ""
	}
	tryStatements := tsx.Statements(attempt.AsTryStatement().TryBlock)
	write := nodeAt(tryStatements, 0)
	if write == nil || len(tryStatements) != 1 || !ast.IsExpressionStatement(write) {
		return ""
	}
	assignment := tsx.Unreparse(write.Expression())
	if !ast.IsBinaryExpression(assignment) {
		return ""
	}
	assignmentNode := assignment.AsBinaryExpression()
	right := tsx.Unreparse(assignmentNode.Right)
	if assignmentNode.OperatorToken.Kind != ast.KindEqualsToken ||
		!secmisc.SameValue(tsx.Unreparse(assignmentNode.Left), argument, typeChecker) ||
		!ast.IsCallExpression(right) {
		return ""
	}
	for _, candidate := range blockStatements {
		if candidate != attempt && isReassigned(candidate, symbol, typeChecker) {
			return ""
		}
	}
	if rejectsOutsideRoot(right, context) {
		return "The helper checks the returned path against a resolved root and its caller exits on failure. Confirm the root and active implementation."
	}
	return ""
}

// indexOfNode is `statements.indexOf(statement)`.
func indexOfNode(nodes []*ast.Node, node *ast.Node) int {
	for index, candidate := range nodes {
		if candidate == node {
			return index
		}
	}
	return -1
}
