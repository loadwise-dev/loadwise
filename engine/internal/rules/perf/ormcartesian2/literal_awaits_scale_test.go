package ormcartesian2

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSerialAwaitAnchorOrder(t *testing.T) {
	file := parseAwaitSource(`async function run() {
		const rows = [(await first()), { x: await pending, y: (await inner()) }, await waiting, await outer(), await later()];
		const pair = { a: await first(), b: await pending, c: await (last()), d: await later() };
		const only = [await once()];
		const noAnchor = [await once(), await pending];
		const writes = [await first(), await later(), count++];
		const combined = Promise.all([await first(), await later()]);
		const transaction = db.$transaction(async tx => [await tx.items.find(), await get(tx)]);
	}`)
	var reports []string
	context := &rule.Context{File: file, Reporter: func(_ *rule.Context, report rule.Report) {
		reports = append(reports, report.Node.Expression().Text())
	}}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			LiteralAwaitsCheck(context, node)
		}
	}
	if want := []string{"inner", "outer", "last"}; !slices.Equal(reports, want) {
		t.Fatalf("reported calls = %v, want %v", reports, want)
	}
}

func TestSerialAwaitNestModuleRegistrations(t *testing.T) {
	const source = `import { DynamicModule } from '@nestjs/common';
	class AppModule {
		static async register(): Promise<DynamicModule> {
			const providers = { module: AppModule, imports: [await load(), await lookup()] };
			const audit = { imports: [await RemoteModule.register(), await OtherModule.register()] };
			const values = [await AModule.register(), await BModule.register()];
			return cache({
				module: AppModule,
				providers: [{provide: 'audit', useValue: audit}],
				imports: [await AModule.register(), await BModule.register(), ConfigModule.forRoot()],
			});
		}
		static async load(): Promise<Record> {
			return { module: AppModule, imports: [await AModule.register(), await BModule.register()] };
		}
	}`
	for _, test := range []struct {
		module string
		want   int
	}{
		{"@nestjs/common", 4},
		{"./local", 5},
	} {
		file := parseAwaitSource(strings.Replace(source, "@nestjs/common", test.module, 1))
		reports := 0
		context := &rule.Context{File: file, Reporter: func(_ *rule.Context, _ rule.Report) { reports++ }}
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				LiteralAwaitsCheck(context, node)
			}
		}
		if reports != test.want {
			t.Errorf("%s: got %d serial awaits, want %d", test.module, reports, test.want)
		}
	}
}

func BenchmarkSerialAwaitLiterals(b *testing.B) {
	for _, size := range []int{2, 64, 512} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			source := "async function run() { return [" + strings.Repeat("await load(),", size) + "]; }"
			file := parseAwaitSource(source)
			var calls []*ast.Node
			for _, node := range tsx.Preorder(file) {
				if ast.IsCallExpression(node) {
					calls = append(calls, node)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				reports := 0
				context := &rule.Context{File: file, Reporter: func(_ *rule.Context, report rule.Report) {
					if report.Node != calls[1] {
						b.Fatal("unexpected report location")
					}
					reports++
				}}
				for _, call := range calls {
					LiteralAwaitsCheck(context, call)
				}
				if reports != 1 {
					b.Fatalf("reports = %d, want 1", reports)
				}
			}
		})
	}
}
