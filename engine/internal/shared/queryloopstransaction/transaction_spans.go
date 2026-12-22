// Port of lib/performance/query-loops/transaction-spans.ts.
package queryloopstransaction

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// CommittedRange is one `{ from, to }` entry of TransactionSpan.committed.
type CommittedRange struct {
	From int
	To   int
}

// TransactionSpan is the source range between `startTransaction()` and `commitTransaction()` on one client.
type TransactionSpan struct {
	Client        string
	ClientBinding *ast.Symbol
	Opener        *ast.Node
	Start         int
	End           int
	Rollback      bool
	// Committed holds ranges after an earlier commit of the same start on another branch, up to the end of its block.
	Committed []CommittedRange
}

var postgresPackages = []string{"pg/", "@types/pg/"}
var typeormPackages = []string{"typeorm/"}
var sqlCommentStart = jsre.MustCompile(`\/\*|--`, "")
var beginSql = jsre.MustCompile(`^\s*(?:begin|start\s+transaction)\b`, "i")

// COMMIT, END, ROLLBACK or ABORT ends the transaction; ROLLBACK TO a savepoint does not.
var commitSql = jsre.MustCompile(`^\s*(?:commit|end)\b`, "i")
var rollbackSql = jsre.MustCompile(`^\s*(?:abort|rollback(?!\s+(?:work\s+|transaction\s+)?to\b))\b`, "i")

// queryRunnerSpans is the module-level WeakMap of transaction-spans.ts, kept per checker.
type queryRunnerSpanCache struct {
	spans map[*ast.Node][]TransactionSpan
}

var queryRunnerSpansKey = rule.NewKey[*queryRunnerSpanCache]("queryloopstransaction.queryRunnerSpans")

func queryRunnerCall(node *ast.Node, typeChecker *checker.Checker, method string) *ast.Node {
	if !ast.IsCallExpression(node) {
		return nil
	}
	callee := skipOuterExpressions(expressionOf(node))
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != method {
		return nil
	}
	receiver := skipOuterExpressions(expressionOf(callee))
	if !ast.IsIdentifier(receiver) || !IsInPackages(astkit.ResolvedDeclaration(node, typeChecker), typeormPackages) {
		return nil
	}
	return receiver
}

// postgresControlCall is `client.query('BEGIN')` or `client.query('COMMIT')` on a checked-out pg client.
func postgresControlCall(node *ast.Node, typeChecker *checker.Checker, statement *jsre.Regexp) *ast.Node {
	if !ast.IsCallExpression(node) {
		return nil
	}
	callee := skipOuterExpressions(expressionOf(node))
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "query" {
		return nil
	}
	receiver := skipOuterExpressions(expressionOf(callee))
	arguments := astkit.Arguments(node)
	if !ast.IsIdentifier(receiver) || len(arguments) == 0 || !ast.IsStringLiteralLike(arguments[0]) {
		return nil
	}
	sql := arguments[0].Text()
	if sqlCommentStart.Test(sql) {
		sql = maskSql(sql, false)
	}
	if !statement.Test(sql) {
		return nil
	}
	if !IsInPackages(astkit.ResolvedDeclaration(node, typeChecker), postgresPackages) {
		return nil
	}
	return receiver
}

// transactionStartInfo is the client a start binds, and whether it is one persistent handle or a captured
// transaction object.
type transactionStartInfo struct {
	client *ast.Node
	// A pg client, QueryRunner or mysql2 connection stays the same handle across transactions. A Knex
	// or Sequelize `transaction()` returns a new object each time, so an alias captured the old one.
	persistent bool
}

func transactionStart(node *ast.Node, typeChecker *checker.Checker) *transactionStartInfo {
	if queryRunner := queryRunnerCall(node, typeChecker, "startTransaction"); queryRunner != nil {
		return &transactionStartInfo{client: queryRunner, persistent: true}
	}
	if postgres := postgresControlCall(node, typeChecker, beginSql); postgres != nil {
		return &transactionStartInfo{client: postgres, persistent: true}
	}
	client := libraryTransactionStart(node, typeChecker)
	if client == nil {
		return nil
	}
	name, _ := MethodName(node)
	return &transactionStartInfo{client: client, persistent: ast.IsCallExpression(node) && name == "beginTransaction"}
}

type transactionEndInfo struct {
	client   *ast.Node
	rollback bool
}

func transactionEnd(node *ast.Node, typeChecker *checker.Checker) *transactionEndInfo {
	if !ast.IsCallExpression(node) {
		return nil
	}
	if libraryClient := libraryTransactionEnd(node, typeChecker); libraryClient != nil {
		name, _ := MethodName(node)
		return &transactionEndInfo{client: libraryClient, rollback: name == "rollback"}
	}
	committed := queryRunnerCall(node, typeChecker, "commitTransaction")
	if committed == nil {
		committed = postgresControlCall(node, typeChecker, commitSql)
	}
	if committed != nil {
		return &transactionEndInfo{client: committed, rollback: false}
	}
	rolledBack := queryRunnerCall(node, typeChecker, "rollbackTransaction")
	if rolledBack == nil {
		rolledBack = postgresControlCall(node, typeChecker, rollbackSql)
	}
	if rolledBack != nil {
		return &transactionEndInfo{client: rolledBack, rollback: true}
	}
	return nil
}

// branchEnd is the end of the branch a commit sits on: its block, its switch case, or the statement itself in the unbraced
// body of an `if` (`if (done) await trx.commit();` leaves the main path inside the transaction). ok is false where
// TypeScript returns undefined.
func branchEnd(commit *ast.Node) (int, bool) {
	for child, parent := commit, parentOf(commit); parent != nil; child, parent = parent, parentOf(parent) {
		if ast.IsCaseClause(parent) || ast.IsDefaultClause(parent) {
			return parent.End(), true
		}
		if ast.IsIfStatement(parent) && child != expressionOf(parent) {
			return child.End(), true
		}
		if !ast.IsBlock(parent) {
			continue
		}
		holder := parentOf(parent)
		// Plain lexical blocks do not end a branch. Keep the boundary of a handler, loop or function body.
		if ast.IsTryStatement(holder) ||
			ast.IsCatchClause(holder) ||
			ast.IsIterationStatement(holder, false) ||
			ast.IsLabeledStatement(holder) ||
			ast.IsFunctionLike(holder) {
			return parent.End(), true
		}
	}
	return 0, false
}

// handleBindingInfo is a commit or rollback through `const alias = client` that ends the transaction `client` started.
// The alias keeps the handle value it captured: `capturedAt` is where it read that value, so a later
// assignment to the original binding does not make the alias commit the new transaction.
type handleBindingInfo struct {
	binding *ast.Symbol
	// capturedAt is meaningful when hasCapturedAt is true (the TS `undefined` otherwise).
	capturedAt    int
	hasCapturedAt bool
}

func handleBinding(client *ast.Node, typeChecker *checker.Checker) *handleBindingInfo {
	binding := typeChecker.GetSymbolAtLocation(client)
	seen := map[*ast.Symbol]bool{}
	capturedAt := 0
	hasCapturedAt := false
	for binding != nil && !seen[binding] {
		seen[binding] = true
		declaration := binding.ValueDeclaration
		if declaration == nil && len(binding.Declarations) > 0 {
			declaration = binding.Declarations[0]
		}
		var value *ast.Node
		if declaration != nil && ast.IsVariableDeclaration(declaration) {
			if initializer := tsx.Unreparse(declaration.Initializer()); initializer != nil {
				value = skipOuterExpressions(initializer)
			}
		}
		if value == nil || !ast.IsIdentifier(value) || sourceFileOf(value) != sourceFileOf(client) {
			break
		}
		target := typeChecker.GetSymbolAtLocation(value)
		if target == nil || target == binding {
			break
		}
		capturedAt = nodeStart(value)
		hasCapturedAt = true
		binding = target
	}
	if binding == nil {
		return nil
	}
	return &handleBindingInfo{binding: binding, capturedAt: capturedAt, hasCapturedAt: hasCapturedAt}
}

// transactionStartRecord is one entry of the `starts` list of transactionSpans.
type transactionStartRecord struct {
	client     string
	binding    *ast.Symbol
	persistent bool
	opener     *ast.Node
	start      int
	committed  []CommittedRange
	ended      bool
}

// TransactionSpans is transactionSpans of transaction-spans.ts: source ranges between the start and the commit of a
// transaction in one function body.
func TransactionSpans(owner model.FunctionWithBody, typeChecker *checker.Checker) []TransactionSpan {
	cache := queryRunnerSpansKey.InChecker(typeChecker, func() *queryRunnerSpanCache {
		return &queryRunnerSpanCache{spans: map[*ast.Node][]TransactionSpan{}}
	})
	if known, ok := cache.spans[owner]; ok {
		return known
	}
	var starts []*transactionStartRecord
	spans := []TransactionSpan{}
	body := owner.Body()
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node != body && ast.IsFunctionLike(node) {
			return
		}
		started := transactionStart(node, typeChecker)
		var startBinding *ast.Symbol
		if started != nil {
			startBinding = typeChecker.GetSymbolAtLocation(started.client)
		}
		if started != nil && startBinding != nil && ast.IsCallExpression(node) {
			starts = append(starts, &transactionStartRecord{
				client:     started.client.Text(),
				binding:    startBinding,
				persistent: started.persistent,
				opener:     node,
				start:      node.End(),
				committed:  []CommittedRange{},
				ended:      false,
			})
		}
		ended := transactionEnd(node, typeChecker)
		var handle *handleBindingInfo
		if ended != nil {
			handle = handleBinding(ended.client, typeChecker)
		}
		// The innermost transaction this handle left open. When all its starts already ended, the latest
		// one pairs instead: a commit on one branch does not close another branch's transaction. A start
		// after the alias captured the handle belongs to a later transaction the alias never held, but a
		// persistent client is one handle, so the alias still names its later transaction.
		var startsOfHandle []*transactionStartRecord
		if handle != nil {
			for _, span := range starts {
				if span.binding == handle.binding {
					startsOfHandle = append(startsOfHandle, span)
				}
			}
		}
		capturedStarts := startsOfHandle
		if handle != nil && handle.hasCapturedAt {
			capturedStarts = nil
			for _, span := range startsOfHandle {
				if span.persistent || nodeStart(span.opener) <= handle.capturedAt {
					capturedStarts = append(capturedStarts, span)
				}
			}
		}
		pairing := startsOfHandle
		if len(capturedStarts) > 0 {
			pairing = capturedStarts
		}
		var paired *transactionStartRecord
		for index := len(pairing) - 1; index >= 0; index-- {
			if !pairing[index].ended {
				paired = pairing[index]
				break
			}
		}
		if paired == nil && len(pairing) > 0 {
			paired = pairing[len(pairing)-1]
		}
		if ended != nil && handle != nil && paired != nil {
			spans = append(spans, TransactionSpan{
				Client:        paired.client,
				ClientBinding: paired.binding,
				Opener:        paired.opener,
				Start:         paired.start,
				End:           nodeStart(node),
				Rollback:      ended.rollback,
				Committed:     slices.Clone(paired.committed),
			})
			paired.ended = true
			// A later commit of the same start sits on another branch; the rest of this commit's block runs
			// after the transaction ended. An outer start of the same handle is still open, so its window
			// keeps covering the work between the two ends (nesting savepoints or a reassigned handle).
			outerStillOpen := false
			for _, span := range starts {
				if span.binding == handle.binding && !span.ended {
					outerStillOpen = true
					break
				}
			}
			if !outerStillOpen {
				if to, ok := branchEnd(node); ok {
					paired.committed = append(paired.committed, CommittedRange{From: node.End(), To: to})
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	cache.spans[owner] = spans
	return spans
}
