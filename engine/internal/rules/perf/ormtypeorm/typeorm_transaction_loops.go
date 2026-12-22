// Port of lib/performance/orm/typeorm-transaction-loops.ts.
package ormtypeorm

import (
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type methodWithBody = *ast.Node

// transactionLoopTarget is a per-item call of a private method that only runs a transaction.
type transactionLoopTarget struct {
	// Access is a PropertyAccessExpression.
	Access *ast.Node
	Owner  model.RepeatOwner
	// SavepointManager is "" where TypeScript has undefined.
	SavepointManager string
	Library          string
}

// The transaction a helper runs: a TypeORM transaction() call, or another library's.
type executedTransactionResult struct {
	typeorm model.MethodCall
	library string
}

func isMethodWithBody(node *ast.Node) bool {
	return ast.IsMethodDeclaration(node) && node.Body() != nil
}

func typeormTransactionCall(expression *ast.Node, checker *checker.Checker) model.MethodCall {
	call := skipOuterExpressions(expression)
	if !coresyntaxast.IsMemberCall(call) {
		return nil
	}
	if tsx.Unreparse(call.Expression()).Name().Text() != "transaction" || len(tsx.Arguments(call)) == 0 {
		return nil
	}
	signature := checker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	declaration := signature.Declaration()
	if declaration == nil || !ast.IsMethodDeclaration(declaration) {
		return nil
	}
	owner := tsx.Parent(declaration)
	if !ast.IsClassDeclaration(owner) || owner.Name() == nil ||
		(owner.Name().Text() != "DataSource" && owner.Name().Text() != "EntityManager") {
		return nil
	}
	file := ast.GetSourceFileOfNode(declaration)
	path := system.NormalizeSlashes(file.FileName())
	const marker = "/node_modules/"
	start := strings.LastIndex(path, marker)
	if file.IsDeclarationFile && start >= 0 && strings.HasPrefix(path[start+len(marker):], "typeorm/") {
		return call
	}
	return nil
}

func isTypeormTransaction(expression *ast.Node, checker *checker.Checker) bool {
	return typeormTransactionCall(expression, checker) != nil
}

// The expression a statement runs: a returned or evaluated expression, or the initializer of a
// single declaration (const result = await db.transaction(...) before return result).
func statementExpression(statement *ast.Node) *ast.Node {
	if ast.IsReturnStatement(statement) || ast.IsExpressionStatement(statement) {
		return tsx.Unreparse(statement.Expression())
	}
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 {
		return nil
	}
	return tsx.Unreparse(declarations[0].Initializer())
}

// The transaction a method runs as its work, if it only wraps one, or an unmanaged transaction it
// opens and commits.
func executedTransaction(method methodWithBody, checker *checker.Checker) *executedTransactionResult {
	for _, statement := range tsx.Statements(method.Body()) {
		if written := statementExpression(statement); written != nil {
			expression := skipOuterExpressions(written)
			if ast.IsAwaitExpression(expression) {
				expression = tsx.Unreparse(expression.Expression())
			}
			if transaction := typeormTransactionCall(expression, checker); transaction != nil {
				return &executedTransactionResult{typeorm: transaction, library: "TypeORM"}
			}
			if library, _ := ormresolverslibrary.LibraryTransactionName(expression, checker); library != "" {
				return &executedTransactionResult{library: library}
			}
		}
		if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
			return nil
		}
	}
	if library, _ := ormresolverslibrary.SpanTransactionName(method, checker); library != "" {
		return &executedTransactionResult{library: library}
	}
	return nil
}

// manager.transaction() on a manager parameter that the loop fills with the manager of an
// enclosing transaction(async (manager) => ...) callback: TypeORM runs the nested call as a SAVEPOINT.
func nestedManager(call *ast.Node, method methodWithBody, transaction model.MethodCall, checker *checker.Checker) string {
	receiver := skipOuterExpressions(tsx.Unreparse(transaction.Expression()).Expression())
	if !ast.IsIdentifier(receiver) {
		return ""
	}
	index := -1
	for i, parameter := range tsx.Parameters(method) {
		if ast.IsIdentifier(parameter.Name()) && parameter.Name().Text() == receiver.Text() {
			index = i
			break
		}
	}
	argument := skipOuterExpressions(astkit.Argument(call, index))
	if argument == nil || !ast.IsIdentifier(argument) {
		return ""
	}
	symbol := checker.GetSymbolAtLocation(argument)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsParameterDeclaration(symbol.ValueDeclaration) {
		return ""
	}
	callback := tsx.Parent(symbol.ValueDeclaration)
	if callback == nil || (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) {
		return ""
	}
	opener := tsx.Parent(sharedmisc.OutermostExpression(callback))
	if ast.IsCallExpression(opener) && isTypeormTransaction(opener, checker) {
		return receiver.Text()
	}
	return ""
}

func receivesBatch(argument *ast.Node, owner model.RepeatOwner, checker *checker.Checker) bool {
	if queryloopsquery.IsBatchCollection(argument, owner, checker, 0) {
		return true
	}
	// A row worker and a chunk worker can be called with the same map/forEach syntax.
	if !ast.IsFunctionLike(owner) {
		return false
	}
	symbol := checker.GetTypeAtLocation(argument).Symbol()
	if symbol == nil || (symbol.Name != "Array" && symbol.Name != "ReadonlyArray") {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if rule.IsDefaultLibrary(checker, ast.GetSourceFileOfNode(declaration)) {
			return true
		}
	}
	return false
}

// The transaction call resolves through the receiver's declaration, which can live in another file.
type transactionWrappers = map[methodWithBody]*executedTransactionResult

var transactionWrappersByChecker = rule.NewKey[transactionWrappers](unitID + ".transactionWrappers")

// TransactionLoopTarget is the private same-class method a per-item loop calls when that method only
// runs a TypeORM transaction.
func TransactionLoopTarget(call *ast.Node, checker *checker.Checker) *transactionLoopTarget {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()).Kind != ast.KindThisKeyword {
		return nil
	}
	if !ast.IsAwaitExpression(tsx.Parent(call)) || len(tsx.Arguments(call)) == 0 {
		return nil
	}
	owner := collections.FindRepeatOwner(call, checker)
	if owner == nil || !queryloopsquery.ShouldReportLoopQuery(call, checker, model.LoopQueryOptions{Owner: owner}) {
		return nil
	}
	// An explicit retry or polling loop can require a fresh transaction on each attempt.
	if !ast.IsFunctionLike(owner) && !ast.IsForOfStatement(owner) {
		if !ast.IsForStatement(owner) {
			return nil
		}
		condition := tsx.Unreparse(owner.AsForStatement().Condition)
		if condition == nil || !ast.IsBinaryExpression(condition) {
			return nil
		}
		right := tsx.Unreparse(condition.AsBinaryExpression().Right)
		if !ast.IsPropertyAccessExpression(right) || right.Name().Text() != "length" {
			return nil
		}
	}
	symbol := checker.GetSymbolAtLocation(access.Name())
	if symbol == nil {
		return nil
	}
	method := symbol.ValueDeclaration
	if method == nil || !isMethodWithBody(method) || method.AsMethodDeclaration().AsteriskToken != nil {
		return nil
	}
	if !coresyntaxast.HasBitFlag(ast.GetCombinedModifierFlags(method), ast.ModifierFlagsPrivate) && !ast.IsPrivateIdentifier(method.Name()) {
		return nil
	}
	if modifiers := method.Modifiers(); modifiers != nil {
		for _, modifier := range modifiers.Nodes {
			if modifier.Kind == ast.KindDecorator {
				return nil
			}
		}
	}
	if tsx.Parent(method) != tsx.FindAncestor(call, ast.IsClassLike) {
		return nil
	}
	wrappers := transactionWrappersByChecker.InChecker(checker, func() transactionWrappers { return make(transactionWrappers) })
	transaction, known := wrappers[method]
	if !known {
		transaction = executedTransaction(method, checker)
		wrappers[method] = transaction
	}
	if transaction == nil {
		return nil
	}
	for _, argument := range tsx.Arguments(call) {
		if receivesBatch(tsx.Unreparse(argument), owner, checker) {
			return nil
		}
	}
	var savepointManager string
	if transaction.typeorm != nil {
		savepointManager = nestedManager(call, method, transaction.typeorm, checker)
	}
	return &transactionLoopTarget{Access: access, Owner: owner, SavepointManager: savepointManager, Library: transaction.library}
}

func loopMessage(name string, isolated bool, savepointManager string) string {
	if savepointManager != "" {
		nested := name + "() runs `" + savepointManager + ".transaction()` on the surrounding transaction's manager for every item, which TypeORM sends as a SAVEPOINT and RELEASE SAVEPOINT round trip pair per item on top of the work inside."
		if isolated {
			return nested + " The savepoint and the per-item try/catch keep one failed item from undoing the others, so keep them where rows can fail; to cut round trips, load the per-item reads in bulk before the loop or validate rows up front."
		}
		return nested + " Nothing in the loop catches a failed item, so the savepoint isolates nothing and the error still rolls back the outer transaction: run the work on the outer manager directly, or batch it with `manager.insert()`."
	}
	// A per-item try/catch keeps one failed item from rolling back the others, which one transaction
	// around the loop would break, so the advice differs.
	if isolated {
		return name + "() opens a TypeORM transaction for every item, costing a BEGIN and COMMIT round trip per item on top of the work inside. The per-item try/catch keeps one failed item from undoing the others, so do not just wrap the loop in one transaction: load the per-item reads in bulk before the loop, or process bounded chunks in one transaction with a savepoint per item."
	}
	return name + "() can open a TypeORM transaction on every iteration, costing a BEGIN and COMMIT round trip per item. Open one transaction around the loop, or process bounded chunks with `manager.insert()`; keep per-item rollback needs."
}

var transactionOrBegin = jsre.MustCompile("transaction|begin", "i")

// Skip regexp2's full rune conversion only for ASCII misses. Non-ASCII case folding
// and malformed UTF-8 are left to the original expression.
func mayMentionTransaction(text string) bool {
	for index := range len(text) {
		var word string
		switch text[index] {
		case 't', 'T':
			word = "transaction"
		case 'b', 'B':
			word = "begin"
		default:
			if text[index] >= utf8.RuneSelf {
				return true
			}
			continue
		}
		if end := index + len(word); end <= len(text) && strings.EqualFold(text[index:end], word) {
			return true
		}
	}
	return false
}

// CreateTransactionLoopCheck returns nil where TypeScript returns undefined.
func CreateTransactionLoopCheck(sourceFile *ast.SourceFile, checker *checker.Checker) func(call *ast.Node, context *rule.Context) {
	// The call and the implementation must occur in this file.
	text := sourceFile.Text()
	if !mayMentionTransaction(text) || !transactionOrBegin.Test(text) {
		return nil
	}
	return func(call *ast.Node, context *rule.Context) {
		target := TransactionLoopTarget(call, checker)
		if target == nil {
			return
		}
		name := target.Access.Name().Text()
		isolated := collections.CatchesItemFailure(call, target.Owner)
		if target.Library != "TypeORM" {
			context.Report(target.Access.Name(), "orm-transaction-in-loop", ormresolverslibrary.LoopMessage(name, target.Library, isolated), "", nil)
			return
		}
		context.Report(target.Access.Name(), "typeorm-transaction-in-loop", loopMessage(name, isolated, target.SavepointManager), "", nil)
	}
}
