package ormtypeorm

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func typeormTestContext(t *testing.T, source, declarations string) *rule.Context {
	t.Helper()
	const fileName = "/repo/worker.ts"
	const dependency = "/repo/node_modules/.pnpm/typeorm/node_modules/typeorm/index.d.ts"
	fileSystem := vfstest.FromMap(map[string]string{fileName: source, dependency: declarations}, true)
	options := &core.CompilerOptions{NoLib: core.TSTrue}
	config := tsoptions.NewParsedCommandLine(options, []string{fileName, dependency}, tspath.ComparePathsOptions{CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config: config, Host: compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil), SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	loadwiseProgram := &rule.Program{TS: program, Checker: typeChecker, FS: fileSystem}
	t.Cleanup(loadwiseProgram.Track())
	return rule.NewContext(&rule.Scan{}, loadwiseProgram, program.GetSourceFile(fileName), "perf")
}

func TestTransactionGuardMatchesRegexp(t *testing.T) {
	for _, text := range []string{
		"", "begin", "BEgIn", "BEGINNING", "xTRANSACTION", "source.startTrAnSaCtIoN()",
		"commit", "begi", "transactio", "bEGIN_WORK", "bbegin", "tTransaction", "end transaction",
		"begİn", "transactİon", "tranſaction", "éBEGIN", "\xfftransaction", "beg\xffin", "你好",
	} {
		file := pageSizeTestFile(text)
		if got, want := CreateTransactionLoopCheck(file, nil) != nil, transactionOrBegin.Test(file.Text()); got != want {
			t.Errorf("transaction check enabled for %q = %v, want %v", text, got, want)
		}
	}
}

func TestTransactionFactoryAndMessages(t *testing.T) {
	for _, example := range []struct {
		text    string
		enabled bool
	}{
		{"// BEGIN", true}, {"database.TrAnSaCtIoN()", true}, {"// beginning", true}, {"commit()", false},
	} {
		if (CreateTransactionLoopCheck(pageSizeTestFile(example.text), nil) != nil) != example.enabled {
			t.Errorf("unexpected guard for %q", example.text)
		}
	}
	for _, example := range []struct {
		manager    string
		isolated   bool
		start, end string
	}{
		{"", false, "store() can open a TypeORM", "keep per-item rollback needs."},
		{"", true, "store() opens a TypeORM", "with a savepoint per item."},
		{"tx", false, "store() runs `tx.transaction()`", "batch it with `manager.insert()`."},
		{"tx", true, "store() runs `tx.transaction()`", "or validate rows up front."},
	} {
		message := loopMessage("store", example.isolated, example.manager)
		if !strings.HasPrefix(message, example.start) || !strings.HasSuffix(message, example.end) {
			t.Errorf("unexpected transaction advice %q", message)
		}
	}
}

func TestTransactionLoopTarget(t *testing.T) {
	const declarations = `
		declare class DataSource { transaction<T>(fn: (manager: EntityManager) => T): T; }
		declare class EntityManager { transaction<T>(fn: (manager: EntityManager) => T): T; }
		declare const db: DataSource;`
	const source = `
		class Service {
			private async store(row: number) {
				const saved = await (db.transaction(() => row));
				return saved;
			}
			private nested(row: number, tx: EntityManager) {
				return tx.transaction(() => row);
			}
			private stop() { return; db.transaction(() => true); }
			public external(row: number) { return db.transaction(() => row); }
			async run(rows: number[]) {
				for (const row of rows) {
					await this.store(row);
					await this.external(row);
					await this.stop(row);
				}
				await db.transaction(async manager => {
					for (const row of rows) await this.nested(row, manager);
				});
				while (retry) await this.store(1);
			}
		}`
	context := typeormTestContext(t, source, declarations)
	check := CreateTransactionLoopCheck(context.File, context.Checker)
	var messages, targets []string
	context.Reporter = func(_ *rule.Context, reported rule.Report) {
		node, id, message, reason, details := reported.Node, reported.RuleID, reported.Message, reported.ContextualReason, reported.Details
		if id != "typeorm-transaction-in-loop" || reason != "" || details != nil {
			t.Errorf("unexpected report at %q for %q", node.Text(), id)
		}
		messages = append(messages, message)
	}
	for _, node := range tsx.Preorder(context.File) {
		if !ast.IsCallExpression(node) {
			continue
		}
		if target := TransactionLoopTarget(node, context.Checker); target != nil {
			targets = append(targets, target.Access.Name().Text()+":"+target.SavepointManager)
		}
		check(node, context)
	}
	if !slices.Equal(targets, []string{"store:", "nested:tx"}) {
		t.Errorf("targets = %q", targets)
	}
	if !slices.Equal(messages, []string{loopMessage("store", false, ""), loopMessage("nested", false, "tx")}) {
		t.Errorf("reports = %q", messages)
	}
}
