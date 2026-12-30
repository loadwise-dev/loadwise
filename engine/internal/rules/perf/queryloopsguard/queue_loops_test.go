package queryloopsguard

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func queueProgram(t testing.TB, implementation, queueDeclaration string) (*model.PerformanceRuleContext, func()) {
	t.Helper()
	const filename = "/repo/src/jobs.ts"
	files := vfstest.FromMap(map[string]string{
		filename:         implementation,
		queueDeclaration: "declare class Queue { add(value: number): void }",
	}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config: &tsoptions.ParsedCommandLine{ParsedConfig: &core.ParsedOptions{
			FileNames: []string{filename, queueDeclaration}, CompilerOptions: &core.CompilerOptions{NoLib: core.TSTrue},
		}},
		Host:           compiler.NewCompilerHost("/repo", files, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	typeChecker, release := program.GetTypeChecker(t.Context())
	scan := &rule.Scan{CurrentDirectory: "/repo", FS: files, Policy: &rule.Policy{}}
	job := &rule.Program{Scan: scan, TS: program, Checker: typeChecker, FS: files, Options: program.Options()}
	untrack := job.Track()
	context := rule.NewContext(scan, job, program.GetSourceFile(filename), "performance")
	return &model.PerformanceRuleContext{Context: context}, func() {
		untrack()
		release()
	}
}

func TestQueueStaticAdd(t *testing.T) {
	const source = `
		declare const queue: Queue;
		declare const local: { add(value: number): void };
		declare const method: string;
		function enqueue(value: number) { queue["add"](value); }
		queue['add'](0);
		for (let index = 0; index < count; index++) {
			queue.add(index);
			queue['add'](index);
			queue['add' as const](index);
			enqueue(index);
			queue[method](index);
			queue["addBulk"](index);
			local["add"](index);
		}
	`
	context, release := queueProgram(t, source, "/repo/node_modules/bullmq/index.d.ts")
	t.Cleanup(release)
	context.IsRepeated = func(call *ast.Node) bool { return collections.IsRepeated(call, context.Checker) }
	var reports []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reports = append(reports, context.NodeText(report.Node))
	}
	for _, node := range tsx.Preorder(context.File) {
		if ast.IsCallExpression(node) {
			QueueLoopsCheck(node, context)
		}
	}
	want := []string{"add", "'add'", "'add' as const", "enqueue"}
	if !slices.Equal(reports, want) {
		t.Errorf("queue reports = %q, want %q", reports, want)
	}
}

func TestWrappedQueueAdd(t *testing.T) {
	const wrapper = "declare const queue: Queue; function send(value: number) {queue.add(value)}; send(1);"
	for _, example := range []struct {
		declaration string
		found       bool
	}{
		{"/repo/node_modules/bull/index.d.ts", true},
		{"/repo/node_modules/@types/bull/index.d.ts", true},
		{"/repo/node_modules/.pnpm/bullmq@1/node_modules/bullmq/index.d.ts", true},
		{"/repo/node_modules/bullseye/index.d.ts", false},
		{"/repo/src/queue.d.ts", false},
	} {
		t.Run(example.declaration, func(t *testing.T) {
			context, release := queueProgram(t, wrapper, example.declaration)
			t.Cleanup(release)
			for _, call := range tsx.Preorder(context.File) {
				if ast.IsCallExpression(call) && ast.IsIdentifier(call.Expression()) && call.Expression().Text() == "send" {
					if found := wrappedQueueAdd(call, context) != nil; found != example.found {
						t.Errorf("wrapped queue add = %t, want %t", found, example.found)
					}
					return
				}
			}
			t.Fatal("missing wrapper call")
		})
	}
}

func BenchmarkWrappedQueueAdd(b *testing.B) {
	const callCount = 128
	source := "function send<T>(value: T) {return value}; " + strings.Repeat("send({value: 1});\n", callCount)
	b.ReportAllocs()
	for b.Loop() {
		context, release := queueProgram(b, source, "/repo/src/queue.d.ts")
		for _, call := range tsx.Preorder(context.File) {
			if ast.IsCallExpression(call) {
				wrappedQueueAdd(call, context)
			}
		}
		release()
	}
}
