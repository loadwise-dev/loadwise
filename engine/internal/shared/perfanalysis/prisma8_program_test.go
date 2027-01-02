package perfanalysis

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSparsePrismaCallsUseNormalResolutionUntilLookup(t *testing.T) {
	files := make(map[string]string)
	for index := range prismaFilesPerCall {
		files[fmt.Sprintf("module%d.ts", index)] = "export const value = 1"
	}
	project := testprogram.New(t, files)
	program := project.Engine
	warmup := len(program.TS.SourceFiles()) / prismaFilesPerCall
	if warmup < 1 {
		t.Fatal("expected enough modules to defer the package lookup")
	}
	for range warmup {
		if !mayHavePrisma8SQL(program) {
			t.Fatal("skipped resolution before checking the program")
		}
	}
	for range 2 {
		if mayHavePrisma8SQL(program) {
			t.Fatal("expected the absent package to remain cached")
		}
	}
}

func TestPrisma8ProgramDeclarations(t *testing.T) {
	const declarations = "export interface RuntimeScope { execute(plan: string): Promise<void> }"
	for _, sample := range []struct {
		module string
		prisma bool
	}{
		{"local-db", false},
		{"@prisma/orm-family-sql", true},
		{"@prisma/client", false},
	} {
		t.Run(sample.module, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/wrapper/node_modules/" + sample.module + "/index.d.ts": declarations,
				"node_modules/wrapper/index.d.ts":                                    "import { RuntimeScope } from '" + sample.module + "'; export declare const db: RuntimeScope;",
				"main.ts": `import {db} from "wrapper";
					declare const cache: { execute(plan: string): void };
					db.execute("a"); cache.execute("b");`,
			})
			file := project.File(t, "main.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			if mayHavePrisma8SQL(project.Engine) != sample.prisma {
				t.Fatal("unexpected program declaration availability")
			}
			calls := 0
			for _, call := range tsx.Preorder(file) {
				if !ast.IsCallExpression(call) {
					continue
				}
				actual, found := Prisma8CallInContext(call, context)
				expected, resolved := Prisma8Call(call, project.Checker)
				if expected != actual || found != resolved || found != (sample.prisma && calls == 0) {
					t.Errorf("mismatched classification for %s: found=%v resolved=%v", tsx.Text(file, call), found, resolved)
				}
				calls++
			}
			if calls != 2 {
				t.Fatalf("got %d calls, want 2", calls)
			}
		})
	}
}

// Include the first program lookup and cold symbol resolution, but exclude
// parsing and binding. Use a fixed iteration count (e.g. -benchtime=20x).
func BenchmarkPrisma8ProgramCalls(b *testing.B) {
	const file = "/repo/main.ts"
	const groups = 256
	const source = "declare const db: RuntimeScope;\n"
	const calls = "db.execute('plan'); db.connect(); db.close();\n"
	for _, module := range []string{"local-db", "@prisma/orm-family-sql"} {
		declaration := "/repo/node_modules/" + module + "/index.d.ts"
		files := vfstest.FromMap(map[string]string{
			declaration: "interface RuntimeScope { execute(plan: string): void; connect(): void; close(): void }",
			file:        source + strings.Repeat(calls, groups),
		}, true)
		config := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{file, declaration},
			tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
		want := 0
		if module == "@prisma/orm-family-sql" {
			want = groups
		}
		for _, mode := range []string{"resolve", "program"} {
			b.Run(module+"/"+mode, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					b.StopTimer()
					program := compiler.NewProgram(compiler.ProgramOptions{
						Config: config, Host: compiler.NewCompilerHost("/repo", files, "/lib", nil, nil), SingleThreaded: core.TSTrue,
					})
					program.BindSourceFiles()
					typeChecker, release := program.GetTypeChecker(b.Context())
					main := program.GetSourceFile(file)
					context := rule.NewContext(nil, &rule.Program{TS: program, Checker: typeChecker}, main, "performance")
					var sites []*ast.Node
					for _, node := range tsx.Preorder(main) {
						if ast.IsCallExpression(node) {
							sites = append(sites, node)
						}
					}
					if len(sites) != 3*groups {
						b.Fatalf("unexpected call count: %d", len(sites))
					}
					found := 0
					b.StartTimer()
					for _, site := range sites {
						var recognized bool
						if mode == "program" {
							_, recognized = Prisma8CallInContext(site, context)
						} else {
							_, recognized = Prisma8Call(site, typeChecker)
						}
						if recognized {
							found++
						}
					}
					b.StopTimer()
					release()
					if found != want {
						b.Fatalf("resolved %d Prisma calls, want %d", found, want)
					}
					b.StartTimer()
				}
			})
		}
	}
}
