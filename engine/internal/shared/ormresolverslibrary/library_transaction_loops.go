// Port of lib/performance/orm/library-transaction-loops.ts.
package ormresolverslibrary

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopstransaction"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// LibraryTransactionName is libraryTransactionName of library-transaction-loops.ts. The library of a transaction a
// statement expression opens, other than TypeORM: a callback transaction, or a Prisma `$transaction([...])` batch.
// ok is false when the TS returns undefined.
func LibraryTransactionName(expression *ast.Node, checker *checker.Checker) (name string, ok bool) {
	call := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsCallExpression(call) {
		return "", false
	}
	if opener := queryloopstransaction.TransactionOpener(call, checker); opener != nil && opener.Library.Name != "" {
		return opener.Library.Name, true
	}
	if methodName, hasName := queryloopstransaction.MethodName(call); !hasName || methodName != "$transaction" || len(tsx.Arguments(call)) == 0 {
		return "", false
	}
	if library := queryloopstransaction.LibraryOf(call, checker); library != nil && library.Name == "Prisma" {
		return "Prisma", true
	}
	return "", false
}

// SpanTransactionName is spanTransactionName of library-transaction-loops.ts. The library of an unmanaged transaction a
// function body opens and commits: pg `BEGIN` and `COMMIT`, mysql2 `beginTransaction()` and `commit()`, or a Knex or
// Sequelize transaction object. ok is false when the TS returns undefined.
func SpanTransactionName(body model.FunctionWithBody, checker *checker.Checker) (name string, ok bool) {
	for _, span := range queryloopstransaction.TransactionSpans(body, checker) {
		if library := queryloopstransaction.LibraryOf(span.Opener, checker); library != nil && library.Name != "" {
			return library.Name, true
		}
	}
	return "", false
}

// LoopMessage is loopMessage of library-transaction-loops.ts (exported there as libraryLoopMessage).
func LoopMessage(name string, library string, isolated bool) string {
	if isolated {
		return name + "() opens a " + library + " transaction for every item, costing a transaction start and commit round trip per item on top of the work inside. The per-item try/catch keeps one failed item from undoing the others, so do not just wrap the loop in one transaction: load the per-item reads in bulk before the loop, or process bounded chunks in one transaction."
	}
	return name + "() can open a " + library + " transaction on every iteration, costing a transaction start and commit round trip per item. Open one transaction around the loop, or process bounded chunks with one batched write; keep per-item rollback needs."
}
