// Port of lib/performance/orm/prisma-integrity.ts.
package ormpool

import (
	"slices"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// arithmetic is `arithmetic()`: the operators a calculated update field may use.
func arithmetic(kind ast.Kind) bool {
	return kind == ast.KindPlusToken || kind == ast.KindMinusToken || kind == ast.KindAsteriskToken || kind == ast.KindSlashToken
}

// rowKey is RowKey: what identifies the row an update or a read targets, the filtered field and the value it is
// compared with. value is a *ast.Symbol or the string `kind/text` of a literal.
type rowKey struct {
	name  string
	value any
}

func IsPrismaTransactionMethod(name *ast.Node, checker *checker.Checker) bool {
	if name.Text() != "$transaction" {
		return false
	}
	symbol := checker.GetSymbolAtLocation(name)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	return slices.IndexFunc(symbol.Declarations, func(declaration *ast.Node) bool {
		parent := declaration.Parent
		return !((ast.IsClassLike(parent) || ast.IsInterfaceDeclaration(parent)) &&
			parent.Name() != nil && parent.Name().Text() == "PrismaClient" &&
			ormprisma.IsGeneratedPrismaFile(ast.GetSourceFileOfNode(declaration)))
	}) < 0
}

func sameReference(left *ast.Node, right *ast.Node, typeChecker *checker.Checker) bool {
	left = skipOuterExpressions(left)
	right = skipOuterExpressions(right)
	if left.Kind != right.Kind {
		return false
	}
	if ast.IsPropertyAccessExpression(left) && ast.IsPropertyAccessExpression(right) {
		return left.Name().Text() == right.Name().Text() && sameReference(left.Expression(), right.Expression(), typeChecker)
	}
	if left.Kind == ast.KindThisKeyword {
		bindsThis := func(node *ast.Node) bool {
			return (ast.IsFunctionLike(node) && !ast.IsArrowFunction(node)) || ast.IsClassLike(node)
		}
		return tsx.FindAncestor(left, bindsThis) == tsx.FindAncestor(right, bindsThis)
	}
	if !ast.IsIdentifier(left) || !ast.IsIdentifier(right) || left.Text() != right.Text() {
		return false
	}
	binding := typeChecker.GetSymbolAtLocation(left)
	return binding != nil && binding == typeChecker.GetSymbolAtLocation(right)
}

// A standard array or collection iteration callback, or an immediately invoked function, runs
// before the surrounding expression completes. A function that is only stored or returned may run
// after the transaction has ended.
func runsImmediately(node *ast.Node, typeChecker *checker.Checker) bool {
	if (!ast.IsArrowFunction(node) && !ast.IsFunctionExpression(node)) || node.BodyData().AsteriskToken != nil {
		return false
	}
	callee := sharedmisc.OutermostExpression(node)
	call := tsx.Parent(callee)
	if !ast.IsCallExpression(call) {
		return false
	}
	return isSlot(call.Expression(), callee) || (astkit.Argument(call, 0) == tsx.Unreparse(callee) && collections.IsStandardCallback(call, typeChecker))
}

// hasPrismaModelName is the truthiness of `prismaModelName(name, checker)`.
func hasPrismaModelName(context *rule.Context, name *ast.Node) bool {
	model, found := ormprisma.PrismaModelName(context.FS(), name, context.Checker)
	return found && model != ""
}

func checkTransaction(call *ast.Node, method *ast.Node, context *rule.Context) {
	var callback *ast.Node
	if argument := astkit.Argument(call, 0); argument != nil {
		callback = skipOuterExpressions(argument)
	}
	if callback == nil ||
		(!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) ||
		!IsPrismaTransactionMethod(method.Name(), context.Checker) {
		return
	}
	client := tsx.Unreparse(method.Expression())
	callbackBody := callback.Body()
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsClassLike(node) {
			return
		}
		if ast.IsFunctionLike(node) {
			// Parameter defaults run only when the argument is missing, so only the body is followed.
			if (ast.IsArrowFunction(node) || ast.IsFunctionExpression(node)) && runsImmediately(node, context.Checker) {
				visit(node.Body())
			}
			return
		}
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) {
			queryMethod := tsx.Unreparse(node.Expression())
			delegate := tsx.Unreparse(queryMethod.Expression())
			if ast.IsPropertyAccessExpression(delegate) && sameReference(client, delegate.Expression(), context.Checker) {
				result := sharedmisc.OutermostExpression(node)
				// The transaction adopts the callback result even when the callback is synchronous. A
				// nested callback's return value is only consumed when consumesPrismaQuery sees it used.
				resultParent := tsx.Parent(result)
				returned := isSlot(result, callbackBody) ||
					(ast.IsReturnStatement(resultParent) && tsx.FindAncestor(resultParent, ast.IsFunctionLike) == callback)
				if (returned || ormprisma.ConsumesPrismaQuery(node, context.Checker)) &&
					hasPrismaModelName(context, queryMethod.Name()) {
					context.Report(
						queryMethod.Name(),
						"prisma-transaction-client-escape",
						"This call uses the outer Prisma client inside a transaction callback, so it runs outside the transaction and is not rolled back with it. Call it on the callback client, for example `tx.order.create(...)`.",
						"",
						nil,
					)
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(callbackBody)
}

// Computed keys, duplicate names and spreads can override any apparent guard. Returns the KeyedProperty
// (PropertyAssignment or ShorthandPropertyAssignment) node, or nil.
func ObjectField(object *ast.Node, name string) *ast.Node {
	object = tsx.Unreparse(object)
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	var match *ast.Node
	for _, property := range object.Properties() {
		if (!ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property)) ||
			(!ast.IsIdentifier(property.Name()) && !ast.IsStringLiteral(property.Name())) {
			return nil
		}
		if property.Name().Text() != name {
			continue
		}
		if match != nil {
			return nil
		}
		match = property
	}
	return match
}

// The value of a `name: value` field; a shorthand field has none to inspect.
func fieldInitializer(field *ast.Node) *ast.Node {
	if field != nil && ast.IsPropertyAssignment(field) {
		return tsx.Unreparse(field.Initializer())
	}
	return nil
}

// rowKeyOf is rowKey(options, checker) of prisma-integrity.ts; nil where TypeScript returns undefined.
func rowKeyOf(options *ast.Node, typeChecker *checker.Checker) *rowKey {
	where := fieldInitializer(ObjectField(options, "where"))
	if where == nil || !ast.IsObjectLiteralExpression(where) || len(where.Properties()) != 1 {
		return nil
	}
	property := where.Properties()[0]
	if property.Name() == nil || !ast.IsIdentifier(property.Name()) {
		return nil
	}
	var value any
	if ast.IsShorthandPropertyAssignment(property) {
		if symbol := typeChecker.GetShorthandAssignmentValueSymbol(property); symbol != nil {
			value = symbol
		}
	}
	if ast.IsPropertyAssignment(property) {
		expression := skipOuterExpressions(property.Initializer())
		if ast.IsIdentifier(expression) {
			if symbol := typeChecker.GetSymbolAtLocation(expression); symbol != nil {
				value = symbol
			}
		}
		if ast.IsStringLiteral(expression) || ast.IsNumericLiteral(expression) {
			value = strconv.Itoa(int(expression.Kind)) + "/" + expression.Text()
		}
	}
	if value != nil {
		return &rowKey{name: property.Name().Text(), value: value}
	}
	return nil
}

func writeStatement(call *ast.Node) *ast.Node {
	expression := call
	for ast.IsOuterExpression(expression.Parent, ast.OEKAll) || ast.IsAwaitExpression(expression.Parent) {
		expression = expression.Parent
	}
	parent := expression.Parent
	if ast.IsReturnStatement(parent) || ast.IsExpressionStatement(parent) {
		return parent
	}
	if ast.IsVariableDeclaration(parent) &&
		parent.Initializer() != nil && isSlot(parent.Initializer(), expression) &&
		ast.IsVariableDeclarationList(parent.Parent) &&
		len(parent.Parent.AsVariableDeclarationList().Declarations.Nodes) == 1 &&
		ast.IsVariableStatement(parent.Parent.Parent) {
		return parent.Parent.Parent
	}
	return nil
}

func isNullGuard(statement *ast.Node, binding *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
		return false
	}
	condition := skipOuterExpressions(statement.Expression())
	if !ast.IsPrefixUnaryExpression(condition) ||
		condition.AsPrefixUnaryExpression().Operator != ast.KindExclamationToken ||
		!sameReference(condition.AsPrefixUnaryExpression().Operand, binding, typeChecker) {
		return false
	}
	branch := statement.AsIfStatement().ThenStatement
	exit := branch
	if ast.IsBlock(branch) && len(tsx.Statements(branch)) == 1 {
		exit = tsx.Statements(branch)[0]
	}
	return ast.IsReturnStatement(exit) || ast.IsThrowStatement(exit)
}

func guardedBySerializable(update *ast.Node, delegate *ast.Node, typeChecker *checker.Checker) bool {
	callback := tsx.FindAncestor(update, ast.IsFunctionLike)
	if callback == nil || (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) {
		return false
	}
	callbackExpression := callback
	for ast.IsOuterExpression(callbackExpression.Parent, ast.OEKAll) {
		callbackExpression = callbackExpression.Parent
	}
	transaction := callbackExpression.Parent
	if !ast.IsCallExpression(transaction) ||
		astkit.Argument(transaction, 0) != tsx.Unreparse(callbackExpression) ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(transaction.Expression())) ||
		len(tsx.Parameters(callback)) == 0 ||
		!sameReference(delegate.Expression(), tsx.Parameters(callback)[0].Name(), typeChecker) {
		return false
	}
	isolation := fieldInitializer(ObjectField(astkit.Argument(transaction, 1), "isolationLevel"))
	if isolation == nil {
		return false
	}
	var serializable bool
	if ast.IsStringLiteral(isolation) {
		serializable = isolation.Text() == "Serializable"
	} else {
		serializable = ast.IsPropertyAccessExpression(isolation) &&
			isolation.Name().Text() == "Serializable" &&
			ast.IsPropertyAccessExpression(tsx.Unreparse(isolation.Expression())) &&
			tsx.Unreparse(isolation.Expression()).Name().Text() == "TransactionIsolationLevel"
	}
	return serializable && IsPrismaTransactionMethod(tsx.Unreparse(transaction.Expression()).Name(), typeChecker)
}

// The statements of a block-like container, if the node is one. The second result is false where TypeScript returns
// undefined.
func statementsOf(node *ast.Node) ([]*ast.Node, bool) {
	if ast.IsBlock(node) || ast.IsSourceFile(node) || ast.IsModuleBlock(node) ||
		node.Kind == ast.KindCaseClause || node.Kind == ast.KindDefaultClause {
		return tsx.Statements(node), true
	}
	return nil, false
}

func readThatSupplied(
	field *ast.Node,
	delegate *ast.Node,
	write *ast.Node,
	key *rowKey,
	context *rule.Context,
) bool {
	typeChecker := context.Checker
	value := skipOuterExpressions(field.Initializer())
	if !ast.IsBinaryExpression(value) || !arithmetic(value.AsBinaryExpression().OperatorToken.Kind) {
		return false
	}
	for _, operand := range []*ast.Node{value.AsBinaryExpression().Left, value.AsBinaryExpression().Right} {
		access := skipOuterExpressions(operand)
		if !ast.IsPropertyAccessExpression(access) || access.Name().Text() != field.Name().Text() {
			continue
		}
		row := skipOuterExpressions(access.Expression())
		if !ast.IsIdentifier(row) {
			continue
		}
		rowSymbol := typeChecker.GetSymbolAtLocation(row)
		var binding *ast.Node
		if rowSymbol != nil {
			binding = rowSymbol.ValueDeclaration
		}
		if binding == nil ||
			!ast.IsVariableDeclaration(binding) ||
			binding.Initializer() == nil ||
			!ast.IsVariableDeclarationList(binding.Parent) ||
			binding.Parent.Flags&ast.NodeFlagsConst == 0 ||
			len(binding.Parent.AsVariableDeclarationList().Declarations.Nodes) != 1 {
			continue
		}
		declaration := binding.Parent.Parent
		if !ast.IsVariableStatement(declaration) || declaration.Parent != write.Parent {
			continue
		}
		if declaration.End() != write.Pos() {
			statements, ok := statementsOf(write.Parent)
			if !ok {
				continue
			}
			readIndex := slices.Index(statements, declaration)
			if readIndex+2 >= len(statements) || readIndex+2 < 0 || statements[readIndex+2] != write ||
				!isNullGuard(statements[readIndex+1], binding.Name(), typeChecker) {
				continue
			}
		}
		initializer := skipOuterExpressions(binding.Initializer())
		if !ast.IsAwaitExpression(initializer) {
			continue
		}
		read := skipOuterExpressions(initializer.Expression())
		if !ast.IsCallExpression(read) || !ast.IsPropertyAccessExpression(tsx.Unreparse(read.Expression())) {
			continue
		}
		readMethod := tsx.Unreparse(read.Expression())
		if readMethod.Name().Text() != "findUnique" && readMethod.Name().Text() != "findUniqueOrThrow" {
			continue
		}
		if !sameReference(readMethod.Expression(), delegate, typeChecker) {
			continue
		}
		original := rowKeyOf(astkit.Argument(read, 0), typeChecker)
		if original != nil &&
			original.name == key.name &&
			original.value == key.value &&
			hasPrismaModelName(context, readMethod.Name()) &&
			typeChecker.GetTypeAtLocation(access).Flags()&(checker.TypeFlagsNumberLike|checker.TypeFlagsBigIntLike) != 0 {
			return true
		}
	}
	return false
}

func CheckPrismaIntegrity(call *ast.Node, context *rule.Context) {
	method := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(method) {
		return
	}
	if method.Name().Text() == "$transaction" {
		checkTransaction(call, method, context)
		return
	}
	if method.Name().Text() != "update" || !ast.IsPropertyAccessExpression(tsx.Unreparse(method.Expression())) {
		return
	}
	options := astkit.Argument(call, 0)
	data := fieldInitializer(ObjectField(options, "data"))
	if data == nil || !ast.IsObjectLiteralExpression(data) {
		return
	}
	var calculated []*ast.Node
	for _, property := range data.Properties() {
		if ast.IsPropertyAssignment(property) &&
			ast.IsIdentifier(property.Name()) &&
			ast.IsBinaryExpression(skipOuterExpressions(property.Initializer())) {
			calculated = append(calculated, property)
		}
	}
	if len(calculated) == 0 {
		return
	}
	typeChecker := context.Checker
	key := rowKeyOf(options, typeChecker)
	write := writeStatement(call)
	if key == nil ||
		write == nil ||
		!ormprisma.ConsumesPrismaQuery(call, typeChecker) ||
		!hasPrismaModelName(context, method.Name()) ||
		guardedBySerializable(call, tsx.Unreparse(method.Expression()), typeChecker) {
		return
	}
	for _, field := range calculated {
		if ObjectField(data, field.Name().Text()) != field {
			continue
		}
		if readThatSupplied(field, tsx.Unreparse(method.Expression()), write, key, context) {
			context.Report(
				field.Name(),
				"prisma-read-modify-write",
				"This update writes a value computed from an earlier read of the same row, so concurrent requests can overwrite each other. Use an atomic update such as `data: { count: { increment: 1 } }`, or check a version field and retry on conflict.",
				"",
				nil,
			)
		}
	}
}
