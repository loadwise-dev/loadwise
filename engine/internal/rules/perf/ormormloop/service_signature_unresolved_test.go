package ormormloop

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestUnresolvedSignatureUsesSymbolFallback(t *testing.T) {
	const source = `
		declare const client: MissingClient;
		client({ id: 1 });
		client.read("item");
		missing({ nested: { id: 2 } });
	`
	project := testprogram.New(t, map[string]string{"calls.ts": source})
	typeChecker := project.Checker
	var checked int
	for _, call := range tsx.Preorder(project.File(t, "calls.ts")) {
		if !ast.IsCallExpression(call) {
			continue
		}
		checked++
		label := scanner.GetTextOfNode(call)
		direct, known := directCallDeclaration(call, typeChecker)
		got := ServiceSignatureDeclaration(call, typeChecker)
		resolved := typeChecker.GetResolvedSignature(call)
		if resolved != nil && resolved.Declaration() != nil {
			t.Fatalf("%s unexpectedly resolved to a declaration", label)
		}
		if !known || got != direct || got != calleeSymbolDeclaration(call, typeChecker) {
			t.Errorf("%s did not take the declarationless fast path", label)
		}
		if ast.IsIdentifier(call.Expression()) && call.Expression().Text() == "client" && (got == nil || !ast.IsVariableDeclaration(got)) {
			t.Error("the unresolved annotation must not hide the client binding")
		}
	}
	if checked != 3 {
		t.Fatalf("checked %d unresolved calls", checked)
	}
}

func TestSignatureDeclarationRespectsCheckerContext(t *testing.T) {
	const file = "calls.ts"
	const source = "declare const client: Client; client(1);"
	for _, declaration := range []string{"", "interface Client { (id: number): string }"} {
		project := testprogram.New(t, map[string]string{file: source, "client.d.ts": declaration})
		call := project.File(t, file).Statements.Nodes[1].Expression()
		got := SignatureDeclaration(call, project.Checker)
		if declaration == "" {
			if got == nil || !ast.IsVariableDeclaration(got) {
				t.Fatal("expected the fallback client binding")
			}
		} else if resolved := project.Checker.GetResolvedSignature(call); resolved == nil || got == nil || got != resolved.Declaration() {
			t.Fatal("the same call in a typed program must use its own signature")
		}
	}

	project := testprogram.New(t, map[string]string{file: "with (scope) { client(1); }"})
	for _, node := range tsx.Preorder(project.File(t, file)) {
		if ast.IsCallExpression(node) {
			if _, known := directCallDeclaration(node, project.Checker); known {
				t.Fatal("a with statement cannot establish the callee type")
			}
			return
		}
	}
	t.Fatal("missing with-statement call")
}

// A checker memoizes resolved signatures by call node. Use fresh checkers to
// measure first visits and exclude parsing and binding from the timed section.
func BenchmarkServiceSignatureDeclarationCold(b *testing.B) {
	const file = "/repo/calls.ts"
	const calls = 128
	for _, sample := range []struct{ name, declaration string }{
		{"unresolved", "declare const client: MissingClient;"},
		{"any", "declare const client: any;"},
		{"typed", "declare function client(value: { where: { id: number } }): void;"},
		{"overload", "declare function client(value: string): void; declare function client(value: { where: { id: number } }): void;"},
	} {
		b.Run(sample.name, func(b *testing.B) {
			source := sample.declaration + strings.Repeat("\nclient({ where: { id: 42 } });", calls)
			config := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{file},
				tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
			b.ReportAllocs()
			for b.Loop() {
				b.StopTimer()
				files := vfstest.FromMap(map[string]string{file: source}, true)
				program := compiler.NewProgram(compiler.ProgramOptions{
					Config: config, Host: compiler.NewCompilerHost("/repo", files, "/lib", nil, nil), SingleThreaded: core.TSTrue,
				})
				program.BindSourceFiles()
				typeChecker, release := program.GetTypeChecker(b.Context())
				var sites []*ast.Node
				for _, node := range tsx.Preorder(program.GetSourceFile(file)) {
					if ast.IsCallExpression(node) {
						sites = append(sites, node)
					}
				}
				if len(sites) != calls {
					b.Fatalf("got %d calls, want %d", len(sites), calls)
				}
				b.StartTimer()
				for _, site := range sites {
					if ServiceSignatureDeclaration(site, typeChecker) == nil {
						b.Fatal("missing client declaration")
					}
				}
				b.StopTimer()
				release()
				b.StartTimer()
			}
		})
	}
}
