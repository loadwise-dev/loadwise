// Port of lib/performance/request/axios-idempotency-interceptors.ts.
package requestframework

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/callsyntax"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const IdempotencyKeyHeader = "idempotency-key"

func memberReceiver(expression *ast.Node, name string) *ast.Node {
	value := callsyntax.SkipOuterExpressions(expression)
	if ast.IsPropertyAccessExpression(value) && value.QuestionDotToken() == nil && value.Name().Text() == name {
		return callsyntax.SkipOuterExpressions(value.Expression())
	}
	return nil
}

func isInertStatement(statement *ast.Node) bool {
	if ast.IsEmptyStatement(statement) {
		return true
	}
	if !ast.IsVariableStatement(statement) || statement.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		var value *ast.Node
		if declaration.Initializer() != nil {
			value = callsyntax.SkipOuterExpressions(declaration.Initializer())
		}
		if !(ast.IsIdentifier(declaration.Name()) &&
			value != nil &&
			(ast.IsStringLiteralLike(value) ||
				ast.IsNumericLiteral(value) ||
				value.Kind == ast.KindTrueKeyword ||
				value.Kind == ast.KindFalseKeyword ||
				value.Kind == ast.KindNullKeyword)) {
			return false
		}
	}
	return true
}

func requestStatement(call *ast.Node) *ast.Node {
	value := call
	for ast.IsAwaitExpression(tsx.Parent(value)) || ast.IsParenthesizedExpression(tsx.Parent(value)) {
		value = tsx.Parent(value)
	}
	parent := tsx.Parent(value)
	if ast.IsReturnStatement(parent) {
		return parent
	}
	if ast.IsExpressionStatement(parent) {
		return parent
	}
	if ast.IsBinaryExpression(parent) &&
		tsx.Unreparse(parent.AsBinaryExpression().Right) == value &&
		parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
		ast.IsIdentifier(parent.AsBinaryExpression().Left) &&
		ast.IsExpressionStatement(tsx.Parent(parent)) {
		return tsx.Parent(parent)
	}
	if !ast.IsVariableDeclaration(parent) || tsx.Unreparse(parent.Initializer()) != value {
		return nil
	}
	list := tsx.Parent(parent)
	if ast.IsVariableDeclarationList(list) &&
		list.AsVariableDeclarationList().Declarations.Nodes[0] == parent &&
		ast.IsVariableStatement(tsx.Parent(list)) {
		return tsx.Parent(list)
	}
	return nil
}

// precedingExpression: canSkip is nil for the omitted callback.
func precedingExpression(call *ast.Node, canSkip func(expression *ast.Node) bool) *ast.Node {
	statement := requestStatement(call)
	if statement == nil {
		return nil
	}
	owner := tsx.Parent(statement)
	if !ast.IsSourceFile(owner) && !ast.IsBlock(owner) {
		return nil
	}
	statements := tsx.Statements(owner)
	for index := indexOfNode(statements, statement) - 1; index >= 0; index-- {
		previous := statements[index]
		if isInertStatement(previous) {
			continue
		}
		if !ast.IsExpressionStatement(previous) {
			return nil
		}
		expression := callsyntax.SkipOuterExpressions(previous.Expression())
		if canSkip == nil || !canSkip(expression) {
			return expression
		}
	}
	return nil
}

func requestReceiver(call *ast.Node) *ast.Node {
	callee := callsyntax.SkipOuterExpressions(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return callsyntax.SkipOuterExpressions(callee.Expression())
	}
	return callee
}

func sameIdentifier(left *ast.Node, right *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(left) || !ast.IsIdentifier(right) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(left)
	return symbol != nil && symbol == typeChecker.GetSymbolAtLocation(right)
}

func isMutableBinding(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if ast.IsVariableDeclaration(declaration) {
		return !ast.IsVariableDeclarationList(declaration.Parent) || declaration.Parent.Flags&ast.NodeFlagsConst == 0
	}
	if ast.IsBindingElement(declaration) {
		variable := declaration.Parent.Parent
		return !ast.IsVariableDeclaration(variable) ||
			!ast.IsVariableDeclarationList(variable.Parent) ||
			variable.Parent.Flags&ast.NodeFlagsConst == 0
	}
	return false
}

func axiosImportRoot(receiver *ast.Node, typeChecker *checker.Checker) *ast.Node {
	visited := map[*ast.Node]bool{}
	current := receiver
	for current != nil && ast.IsIdentifier(current) && !visited[current] {
		visited[current] = true
		binding := securitybindings.ImportedFrom(current, typeChecker)
		if binding != nil && binding.Module == "axios" && binding.Exported != nil && (*binding.Exported == "default" || *binding.Exported == "*") {
			if isMutableBinding(current, typeChecker) {
				return nil
			}
			return current
		}
		current = sharedmisc.ConstInitializer(current, typeChecker)
	}
	return nil
}

func sameAxiosInstance(left *ast.Node, right *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(left) && sameIdentifier(left, right, typeChecker) && !isMutableBinding(left, typeChecker) {
		return true
	}
	leftRoot := axiosImportRoot(left, typeChecker)
	rightRoot := axiosImportRoot(right, typeChecker)
	return leftRoot != nil && rightRoot != nil && sameIdentifier(leftRoot, rightRoot, typeChecker)
}

func deletesKeyAndReturnsConfig(callback *ast.Node, typeChecker *checker.Checker) bool {
	handler := callsyntax.SkipOuterExpressions(callback)
	if !ast.IsArrowFunction(handler) && !ast.IsFunctionExpression(handler) {
		return false
	}
	parameters := tsx.Parameters(handler)
	if len(parameters) != 1 || !ast.IsBlock(handler.Body()) || len(tsx.Statements(handler.Body())) != 2 {
		return false
	}
	config := parameters[0].Name()
	statements := tsx.Statements(handler.Body())
	first, last := statements[0], statements[1]
	if !ast.IsReturnStatement(last) || last.Expression() == nil || !sameIdentifier(config, last.Expression(), typeChecker) {
		return false
	}
	if !ast.IsExpressionStatement(first) {
		return false
	}
	deletion := callsyntax.SkipOuterExpressions(first.Expression())
	// Axios can preserve a different spelling from defaults when merging headers. Only the
	// case-insensitive AxiosHeaders.delete method identifies the effective key.
	if !ast.IsCallExpression(deletion) {
		return false
	}
	headers := memberReceiver(deletion.Expression(), "delete")
	var receiver *ast.Node
	if headers != nil {
		receiver = memberReceiver(headers, "headers")
	}
	if receiver == nil || !sameIdentifier(config, receiver, typeChecker) || deletion.QuestionDotToken() != nil || len(deletion.Arguments()) != 1 {
		return false
	}
	keyName, ok := perfanalysis.StringValue(deletion.Arguments()[0])
	return ok && jskit.ToLowerCase(keyName) == IdempotencyKeyHeader
}

// PrecedingAxiosInterceptorRemovesKey: a preceding registration in the same block is visible evidence even
// if other setup can still change the header. Stop at effective statements and registrations that may have
// runtime options.
func PrecedingAxiosInterceptorRemovesKey(call *ast.Node, checker *checker.Checker) bool {
	registration := precedingExpression(call, func(expression *ast.Node) bool {
		return assignsAxiosPostDefaultKey(expression, call, checker)
	})
	if registration == nil || !ast.IsCallExpression(registration) || registration.QuestionDotToken() != nil {
		return false
	}
	arguments := registration.Arguments()
	if len(arguments) == 0 || len(arguments) > 2 {
		return false
	}
	for _, argument := range arguments {
		if ast.IsSpreadElement(argument) {
			return false
		}
	}
	request := memberReceiver(registration.Expression(), "use")
	var interceptors *ast.Node
	if request != nil {
		interceptors = memberReceiver(request, "request")
	}
	var registered *ast.Node
	if interceptors != nil {
		registered = memberReceiver(interceptors, "interceptors")
	}
	return registered != nil &&
		sameAxiosInstance(registered, requestReceiver(call), checker) &&
		deletesKeyAndReturnsConfig(arguments[0], checker)
}

// assignsAxiosPostDefaultKey: a POST header default is more specific than the common bucket. A literal value
// on the same instance sends one key for every payment; broader headers, defaults replacement, and
// interceptor order stay unknown.
func assignsAxiosPostDefaultKey(assignment *ast.Node, call *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	binary := assignment.AsBinaryExpression()
	target := callsyntax.SkipOuterExpressions(binary.Left)
	if !ast.IsElementAccessExpression(target) {
		return false
	}
	memberName, ok := coresyntaxast.StaticMemberName(target)
	if !ok || jskit.ToLowerCase(memberName) != IdempotencyKeyHeader {
		return false
	}
	headers := memberReceiver(target.Expression(), "post")
	var defaults *ast.Node
	if headers != nil {
		defaults = memberReceiver(headers, "headers")
	}
	var axios *ast.Node
	if defaults != nil {
		axios = memberReceiver(defaults, "defaults")
	}
	if axios == nil || !sameAxiosInstance(axios, requestReceiver(call), typeChecker) {
		return false
	}
	value, hasValue := perfanalysis.StringValue(binary.Right)
	return hasValue && value != ""
}

func PrecedingAxiosPostDefaultSetsLiteralKey(call *ast.Node, checker *checker.Checker) bool {
	assignment := precedingExpression(call, nil)
	return assignment != nil && assignsAxiosPostDefaultKey(assignment, call, checker)
}
