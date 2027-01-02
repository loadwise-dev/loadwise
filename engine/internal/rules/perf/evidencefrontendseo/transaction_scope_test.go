package evidencefrontendseo

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func transactionProbes(t testing.TB, body string) (*testprogram.Project, []*ast.Node) {
	t.Helper()
	const prelude = `
import type { QueryRunner } from "typeorm";
declare const runner: QueryRunner;
declare const db: { $transaction(callback: (client: unknown) => Promise<void>): Promise<void> };
declare function probe(): Promise<void>;
`
	project := testprogram.New(t, map[string]string{
		"orders.ts":   prelude + body,
		"timers.d.ts": "declare function setTimeout(fn: () => void, delay: number): void;",
		"node_modules/typeorm/index.d.ts": `export interface QueryRunner {
			startTransaction(): Promise<void>;
			commitTransaction(): Promise<void>;
			rollbackTransaction(): Promise<void>;
		}`,
	})
	file := project.File(t, "orders.ts")
	var calls []*ast.Node
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "probe" {
			calls = append(calls, node)
		}
	}
	return project, calls
}

func TestTransactionScopeByCallSite(t *testing.T) {
	project, calls := transactionProbes(t, `
export async function explicit() {
  await probe();
  await runner.startTransaction();
  await probe();
  await runner.commitTransaction();
  await probe();
  await runner.startTransaction();
  await probe();
  await runner.rollbackTransaction();
  await probe();
}
async function named(client: unknown) {
  await probe();
  setTimeout(async () => { await probe(); }, 0);
  await probe();
}
db.$transaction(named);
`)
	want := []string{"", "runner", "", "runner", "", "client", "", "client"}
	if len(calls) != len(want) {
		t.Fatalf("got %d probes, want %d", len(calls), len(want))
	}
	for range 2 {
		for index, call := range calls {
			found := AwaitedTransactions(call, project.Checker)
			if want[index] == "" && len(found) == 0 {
				continue
			}
			if len(found) != 1 || found[0].Client == nil || *found[0].Client != want[index] {
				t.Fatalf("probe at %d: got %v, want client %q", call.Pos(), found, want[index])
			}
		}
		slices.Reverse(calls)
		slices.Reverse(want)
	}
}

// Both versions use the same checker and call sequence.
func BenchmarkAwaitedTransactionScope(b *testing.B) {
	const batch = 16
	calls := strings.Repeat("await probe();\n", batch)
	for _, sample := range []struct {
		name, source string
		matches      int
	}{
		{"ordinary", "async function save() {" + calls + "}", 0},
		{"inline", "db.$transaction(async client => {" + calls + "});", batch},
		{"named", "async function save(client: unknown) {" + calls + "} db.$transaction(save);", batch},
		{"mixed", "async function save() {" + calls + "await runner.startTransaction();" + calls +
			"await runner.commitTransaction();" + calls + "}", batch},
	} {
		b.Run(sample.name, func(b *testing.B) {
			project, probes := transactionProbes(b, sample.source)
			b.ReportAllocs()
			for b.Loop() {
				found := 0
				for _, probe := range probes {
					found += len(AwaitedTransactions(probe, project.Checker))
				}
				if found != sample.matches {
					b.Fatalf("got %d matches, want %d", found, sample.matches)
				}
			}
		})
	}
}
