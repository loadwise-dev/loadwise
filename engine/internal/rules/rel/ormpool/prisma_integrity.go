package ormpool

import (
	"slices"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopstransaction"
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
	argument := astkit.Argument(call, 0)
	if argument == nil {
		return
	}
	callback := skipOuterExpressions(argument)
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return
	}
	modern := method.Name().Text() == "transaction"
	if modern {
		if !perfanalysis.Prisma8Transaction(call, context.Checker) {
			return
		}
	} else if !IsPrismaTransactionMethod(method.Name(), context.Checker) {
		return
	}
	client := tsx.Unreparse(method.Expression())
	message := "This call uses the outer Prisma client inside a transaction callback, so it runs outside the transaction and is not rolled back with it. Call it on the callback client, for example `tx.order.create(...)`."
	var details *rule.Object
	if modern {
		message = "This call uses the outer Prisma client inside a transaction callback, so it runs outside that transaction. Use the callback client for the query."
		details = rule.NewObject().Set("prismaVersion", 8)
	}
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsClassLike(node) {
			return
		}
		if ast.IsFunctionLike(node) {
			if runsImmediately(node, context.Checker) {
				visit(node.Body())
			}
			return
		}
		if ast.IsCallExpression(node) {
			callee := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(callee) && outsideQuery(node, client, callback, modern, context) {
				context.Report(callee.Name(), "prisma-transaction-client-escape", message, "", details)
			} else if ast.IsIdentifier(callee) && helperWritesOutside(node, client, callback, modern, context) {
				context.Report(callee, "prisma-transaction-client-escape", "`"+callee.Text()+"` writes using the outer Prisma client, so the write runs outside this transaction. Pass the callback client into the helper and use it for the write.", "", details)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(callback.Body())
}

func samePrismaClient(client, queryClient *ast.Node, typeChecker *checker.Checker) bool {
	if sameReference(client, queryClient, typeChecker) {
		return true
	}
	client = skipOuterExpressions(client)
	queryClient = skipOuterExpressions(queryClient)
	if !ast.IsIdentifier(client) || !ast.IsIdentifier(queryClient) {
		return false
	}
	// Immutable aliases must lead to the very same construction or factory call.
	// Two calls with identical source text can create independent clients.
	origin := perfanalysis.InitializerOf(client, typeChecker)
	return origin != nil && (ast.IsNewExpression(origin) || ast.IsCallExpression(origin)) &&
		origin == perfanalysis.InitializerOf(queryClient, typeChecker)
}

func outsideQuery(call, client, callback *ast.Node, modern bool, context *rule.Context) bool {
	// Transactions adopt their callback result even for a synchronous callback.
	result := sharedmisc.OutermostExpression(call)
	parent := tsx.Parent(result)
	returned := isSlot(result, callback.Body()) || (ast.IsReturnStatement(parent) && tsx.FindAncestor(parent, ast.IsFunctionLike) == callback)
	if modern {
		query, ok := perfanalysis.Prisma8Call(call, context.Checker)
		return ok && query.Operation != "build" && query.Client != nil && (query.Runs || returned) &&
			samePrismaClient(client, query.Client, context.Checker)
	}
	method := tsx.Unreparse(call.Expression())
	delegate := tsx.Unreparse(method.Expression())
	return ast.IsPropertyAccessExpression(delegate) && samePrismaClient(client, delegate.Expression(), context.Checker) &&
		(returned || ormprisma.ConsumesPrismaQuery(call, context.Checker)) && hasPrismaModelName(context, method.Name())
}

// Follow a single awaited file-level function. Its writes must use the very
// same binding as the transaction receiver, not a parameter or another client.
func helperWritesOutside(call, client, callback *ast.Node, modern bool, context *rule.Context) bool {
	if !ast.IsIdentifier(client) || (!queryloopstransaction.IsAwaited(call) && !queryloopstransaction.IsReturned(call)) {
		return false
	}
	if parameters := tsx.Parameters(callback); len(parameters) > 0 {
		for _, argument := range tsx.Arguments(call) {
			if sameReference(argument, parameters[0].Name(), context.Checker) {
				return false
			}
		}
	}
	helper := astkit.ResolvedDeclaration(call, context.Checker)
	if helper == nil || !ast.IsFunctionDeclaration(helper) || helper.Parent != context.File.AsNode() || helper.Body() == nil || helper.BodyData().AsteriskToken != nil {
		return false
	}
	var writes func(*ast.Node) bool
	writes = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) || ast.IsClassLike(node) {
			return false
		}
		if ast.IsCallExpression(node) {
			method := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(method) {
				switch method.Name().Text() {
				case "create", "createMany", "createManyAndReturn", "upsert", "update", "updateMany", "updateManyAndReturn", "updateFirst", "updateAll", "updateAndCount", "delete", "deleteMany", "deleteFirst", "deleteAll", "deleteAndCount":
					if outsideQuery(node, client, helper, modern, context) {
						return true
					}
				}
			}
		}
		return tsx.ForEachChildUntil(node, writes)
	}
	return writes(helper.Body())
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

// rowKeyOf returns nil when there is no row key.
func rowKeyOf(options *ast.Node, typeChecker *checker.Checker) *rowKey {
	where := fieldInitializer(ObjectField(options, "where"))
	return rowKeyFromFilter(where, typeChecker)
}

func rowKeyFromFilter(where *ast.Node, typeChecker *checker.Checker) *rowKey {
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

func isExitGuard(statement *ast.Node, binding *ast.Node, field string, typeChecker *checker.Checker) bool {
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
		return false
	}
	condition := skipOuterExpressions(statement.Expression())
	// A stock check may follow the null check. Do not cross arbitrary calls or assignments.
	if ast.IsBinaryExpression(condition) && condition.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken {
		if !stockComparison(skipOuterExpressions(condition.AsBinaryExpression().Right), binding, field, typeChecker) {
			return false
		}
		condition = skipOuterExpressions(condition.AsBinaryExpression().Left)
	}
	if !(ast.IsPrefixUnaryExpression(condition) &&
		condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
		sameReference(condition.AsPrefixUnaryExpression().Operand, binding, typeChecker)) &&
		!stockComparison(condition, binding, field, typeChecker) {
		return false
	}
	branch := statement.AsIfStatement().ThenStatement
	exit := branch
	if ast.IsBlock(branch) && len(tsx.Statements(branch)) == 1 {
		exit = tsx.Statements(branch)[0]
	}
	return ast.IsReturnStatement(exit) || ast.IsThrowStatement(exit)
}

func stockComparison(condition, binding *ast.Node, field string, typeChecker *checker.Checker) bool {
	if !ast.IsBinaryExpression(condition) {
		return false
	}
	comparison := condition.AsBinaryExpression()
	switch comparison.OperatorToken.Kind {
	case ast.KindLessThanToken, ast.KindLessThanEqualsToken, ast.KindGreaterThanToken, ast.KindGreaterThanEqualsToken:
	default:
		return false
	}
	access := skipOuterExpressions(comparison.Left)
	amount := skipOuterExpressions(comparison.Right)
	return ast.IsPropertyAccessExpression(access) && access.Name().Text() == field &&
		sameReference(access.Expression(), binding, typeChecker) && (ast.IsIdentifier(amount) || ast.IsNumericLiteral(amount))
}

// Keep the name node so the checker can verify the method's generated declaration.
func prismaAccessName(access *ast.Node) *ast.Node {
	if !ast.IsAccessExpression(access) {
		return nil
	}
	return ast.GetElementOrPropertyAccessName(access)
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
		len(tsx.Parameters(callback)) == 0 ||
		!sameReference(delegate.Expression(), tsx.Parameters(callback)[0].Name(), typeChecker) {
		return false
	}
	method := prismaAccessName(tsx.Unreparse(transaction.Expression()))
	if method == nil {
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
	return serializable && IsPrismaTransactionMethod(method, typeChecker)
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

type prismaUpdate struct {
	statement *ast.Node
	delegate  *ast.Node
	key       *rowKey
	prisma8   bool
}

func (update prismaUpdate) readThatSupplied(field *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	value := skipOuterExpressions(field.Initializer())
	if !ast.IsBinaryExpression(value) || !arithmetic(value.AsBinaryExpression().OperatorToken.Kind) {
		return false
	}
	for _, operand := range []*ast.Node{value.AsBinaryExpression().Left, value.AsBinaryExpression().Right} {
		access := skipOuterExpressions(operand)
		if name, known := coresyntaxast.StaticMemberName(access); !known || name != field.Name().Text() {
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
		if !ast.IsVariableStatement(declaration) || declaration.Parent != update.statement.Parent {
			continue
		}
		if declaration.End() != update.statement.Pos() {
			statements, ok := statementsOf(update.statement.Parent)
			if !ok {
				continue
			}
			readIndex := slices.Index(statements, declaration)
			if readIndex < 0 || readIndex+2 >= len(statements) || statements[readIndex+2] != update.statement ||
				!isExitGuard(statements[readIndex+1], binding.Name(), field.Name().Text(), typeChecker) {
				continue
			}
		}
		initializer := skipOuterExpressions(binding.Initializer())
		if !ast.IsAwaitExpression(initializer) {
			continue
		}
		read := skipOuterExpressions(initializer.Expression())
		if !ast.IsCallExpression(read) {
			continue
		}
		var original *rowKey
		if update.prisma8 {
			query, ok := perfanalysis.Prisma8Call(read, typeChecker)
			if !ok || query.Locked || (query.Operation != "first" && query.Operation != "firstOrThrow") ||
				query.Collection == nil || !sameReference(query.Collection, update.delegate, typeChecker) {
				continue
			}
			original = rowKeyFromFilter(query.Filter, typeChecker)
		} else {
			readMethod := tsx.Unreparse(read.Expression())
			name := prismaAccessName(readMethod)
			if name == nil || (name.Text() != "findUnique" && name.Text() != "findUniqueOrThrow") ||
				!sameReference(readMethod.Expression(), update.delegate, typeChecker) || !hasPrismaModelName(context, name) {
				continue
			}
			original = rowKeyOf(astkit.Argument(read, 0), typeChecker)
		}
		if original != nil &&
			original.name == update.key.name &&
			original.value == update.key.value &&
			typeChecker.GetTypeAtLocation(access).Flags()&(checker.TypeFlagsNumberLike|checker.TypeFlagsBigIntLike) != 0 {
			return true
		}
	}
	return false
}

func CheckPrismaIntegrity(call *ast.Node, context *rule.Context) {
	method := tsx.Unreparse(call.Expression())
	name := prismaAccessName(method)
	if name == nil {
		return
	}
	if ast.IsPropertyAccessExpression(method) && (name.Text() == "$transaction" || name.Text() == "transaction") {
		checkTransaction(call, method, context)
		return
	}
	modern := name.Text() == "updateFirst"
	delegate := tsx.Unreparse(method.Expression())
	if !modern && (name.Text() != "update" || !ast.IsPropertyAccessExpression(delegate)) {
		return
	}
	options := astkit.Argument(call, 0)
	data := options
	if !modern {
		data = fieldInitializer(ObjectField(options, "data"))
	}
	if data == nil || !ast.IsObjectLiteralExpression(data) {
		return
	}
	var calculated []*ast.Node
	for _, property := range data.Properties() {
		if ast.IsPropertyAssignment(property) &&
			(ast.IsIdentifier(property.Name()) || ast.IsStringLiteral(property.Name())) &&
			ast.IsBinaryExpression(skipOuterExpressions(property.Initializer())) {
			calculated = append(calculated, property)
		}
	}
	if len(calculated) == 0 {
		return
	}
	typeChecker := context.Checker
	write := writeStatement(call)
	if write == nil {
		return
	}
	var key *rowKey
	var details *rule.Object
	message := "This update writes a value computed from an earlier read of the same row, so concurrent requests can overwrite each other. Use an atomic update such as `data: { count: { increment: 1 } }`, or check a version field and retry on conflict."
	if modern {
		query, ok := perfanalysis.Prisma8Call(call, typeChecker)
		if !ok || !query.Runs || query.Collection == nil || query.Client == nil {
			return
		}
		delegate = query.Collection
		key = rowKeyFromFilter(query.Filter, typeChecker)
		if key == nil {
			return
		}
		message = "This update writes a value computed from an earlier read of the same row, so concurrent requests can overwrite each other. Use an atomic update, lock the row when reading it in a transaction where supported, or check a version field and retry on conflict."
		details = rule.NewObject().Set("prismaVersion", 8)
	} else {
		key = rowKeyOf(options, typeChecker)
		if key == nil || !ormprisma.ConsumesPrismaQuery(call, typeChecker) ||
			!hasPrismaModelName(context, name) || guardedBySerializable(call, delegate, typeChecker) {
			return
		}
	}
	update := prismaUpdate{statement: write, delegate: delegate, key: key, prisma8: modern}
	for _, field := range calculated {
		if ObjectField(data, field.Name().Text()) != field {
			continue
		}
		if update.readThatSupplied(field, context) {
			context.Report(
				field.Name(),
				"prisma-read-modify-write",
				message,
				"",
				details,
			)
		}
	}
}
