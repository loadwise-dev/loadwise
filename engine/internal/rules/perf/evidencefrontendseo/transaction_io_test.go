package evidencefrontendseo

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func transactionExpression(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/query.ts", Path: "/query.ts"}, source, core.ScriptKindTS)
	return tsx.Statements(file.AsNode())[0].Expression()
}

func TestSharedReceiverRoot(t *testing.T) {
	if !IsSharedReceiver(transactionExpression("(this.store as Store).repo()![key]"), nil) {
		t.Fatal("a chain rooted at this should be shared")
	}
	if IsSharedReceiver(transactionExpression("new Store().repo"), nil) {
		t.Fatal("a freshly constructed object should not be shared")
	}
}

func TestTransactionTargetPreservesCallTextAndOrder(t *testing.T) {
	call := transactionExpression("(service.提供 as Provider)()")
	work := &foundWork{classifiedWork: classifiedWork{kind: ioWork, label: "fetch"}}
	if got := describeTarget(work, call); got != "`fetch`" {
		t.Fatalf("direct target = %q", got)
	}
	work.via = []string{"提供", "load"}
	if got := describeTarget(work, call); got != "`service.提供()`, which reaches `fetch` through `提供()` -> `load()`," {
		t.Fatalf("indirect target = %q", got)
	}
}

func TestTransactionMessageManagerExample(t *testing.T) {
	work := &foundWork{classifiedWork: classifiedWork{kind: escapeWork, label: "this.repo.save()"}}
	manager := "runner.manager"
	if got := message(work, nil, &manager); !strings.HasSuffix(got, "Run it through `runner.manager` (for example `runner.manager.getRepository(Entity)`), or pass `runner.manager` to the helper that writes.") {
		t.Fatalf("manager advice = %q", got)
	}
	if got := message(work, nil, nil); !strings.HasSuffix(got, "Run it through the TypeORM transaction's manager, or pass the TypeORM transaction's manager to the helper that writes.") {
		t.Fatalf("fallback advice = %q", got)
	}
}

func TestTransactionHandlersInnermostFirst(t *testing.T) {
	fn := transactionExpression("() => { try {} catch { try {} finally { send() } } }")
	var call *ast.Node
	tsx.ForEachDescendant(fn, func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			call = node
		}
	})
	handlers := enclosingHandlers(call, fn)
	if len(handlers) != 2 || !ast.IsTryStatement(tsx.Parent(handlers[0])) || !ast.IsCatchClause(tsx.Parent(handlers[1])) {
		t.Fatalf("expected inner finally then outer catch, got %v", handlers)
	}
}

func TestTransactionMentionsIgnoresPropertyKeys(t *testing.T) {
	for _, source := range []string{"({ tx: true })", "({}).tx", "({})[tx]"} {
		if Mentions(transactionExpression(source), nil, nil) {
			t.Fatalf("unexpected binding in %s", source)
		}
	}
}
