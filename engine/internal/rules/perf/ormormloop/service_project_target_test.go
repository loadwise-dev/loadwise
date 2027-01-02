package ormormloop

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const libraryDeclarations = `
	export interface Library {
		load<T>(id: string, fallback?: T): T;
		load<T extends { id: number }>(options: { where: T }): T;
	}
	export interface Single { load<T>(options: {where: T}): T }
	export interface Other { alternate: true; load: Library["load"] }
`

const projectImplementations = `
	export class Local {
		load(id: string): Promise<string>;
		load(options: {where: {id: number}}): Promise<number>;
		async load(value: string | {where: {id: number}}) {
			return typeof value === "string" ? value : value.where.id;
		}
	}
	export class Second {
		async load(options: {where: {id: number}}) { return options.where.id; }
	}
`

const serviceImports = `
	import type { Library, Single, Other } from "./library";
	import { Local, Second } from "./services";
`

func resolvedProjectFunction(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	target := ServiceSignatureDeclaration(call, typeChecker)
	if IsProjectFunction(target) {
		return target
	}
	return nil
}

func TestProjectServiceFunction(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"library.d.ts": libraryDeclarations,
		"services.ts":  projectImplementations,
		"main.ts": serviceImports + `
			declare const library: Library, local: Local, single: Single;
			declare const externalUnion: Library | Other, localUnion: Local | Second;
			declare const missing: Missing, optional: Library | undefined;
			declare const localBinding: { load: Library["load"] };
			library.load({where:{id:1}});
			library.load("id");
			local.load("id");
			local.load({where:{id:1}});
			localUnion.load({where:{id:1}});
			externalUnion.load({where:{id:1}});
			single.load({where:{id:1}});
			missing.load({where:{id:1}});
			optional?.load({where:{id:1}});
			localBinding.load("id");
		`,
	})
	check := project.Checker
	var calls, shortcuts, bodies int
	for _, call := range tsx.Preorder(project.File(t, "main.ts")) {
		if !ast.IsCallExpression(call) {
			continue
		}
		calls++
		got := ProjectServiceFunction(call, check)
		want := resolvedProjectFunction(call, check)
		if got != want {
			t.Errorf("call %d: project target differs from full resolution", calls)
		}
		if got != nil {
			bodies++
		}
		_, normal := directCallDeclaration(call, check)
		_, fast := directCallTarget(call, check, true)
		if fast && !normal {
			shortcuts++
			if call.Expression().Expression().Text() != "library" {
				t.Errorf("call %d incorrectly skipped resolution", calls)
			}
		}
	}
	if calls != 10 || shortcuts != 2 || bodies != 3 {
		t.Fatalf("got %d calls, %d shortcuts, %d project bodies", calls, shortcuts, bodies)
	}
}

// Fresh checker per iteration. Compare the same post-prefilter loop sites
// and perform the same project-target accounting on both paths.
func BenchmarkProjectServiceFunction(b *testing.B) {
	const file = "/repo/main.ts"
	const calls = 128
	const statement = "await service.load({where:{id:row.id}});\n"
	for _, sample := range []struct {
		name, receiver string
		bodies         int
	}{
		{"library", "Library", 0},
		{"single", "Single", 0},
		{"external-union", "Library | Other", 0},
		{"async-overload", "Local", calls},
		{"project-union", "Local | Second", calls},
		{"unresolved", "MissingClient", 0},
	} {
		source := serviceImports + "async function run(service: " + sample.receiver +
			", rows: {id:number}[]) { for (const row of rows) {\n" + strings.Repeat(statement, calls) + "} }"
		files := vfstest.FromMap(map[string]string{
			file: source, "/repo/library.d.ts": libraryDeclarations, "/repo/services.ts": projectImplementations,
		}, true)
		config := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{file, "/repo/library.d.ts", "/repo/services.ts"},
			tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
		for _, mode := range []struct {
			name    string
			resolve func(*ast.Node, *checker.Checker) *ast.Node
		}{
			{"resolve", resolvedProjectFunction},
			{"shortcut", ProjectServiceFunction},
		} {
			b.Run(sample.name+"/"+mode.name, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					b.StopTimer()
					program := compiler.NewProgram(compiler.ProgramOptions{
						Config: config, Host: compiler.NewCompilerHost("/repo", files, "/lib", nil, nil), SingleThreaded: core.TSTrue,
					})
					program.BindSourceFiles()
					check, release := program.GetTypeChecker(b.Context())
					var sites []*ast.Node
					for _, node := range tsx.Preorder(program.GetSourceFile(file)) {
						if ast.IsCallExpression(node) {
							sites = append(sites, node)
						}
					}
					bodies := 0
					b.StartTimer()
					for _, site := range sites {
						if mode.resolve(site, check) != nil {
							bodies++
						}
					}
					b.StopTimer()
					release()
					if len(sites) != calls || bodies != sample.bodies {
						b.Fatalf("got %d sites and %d bodies", len(sites), bodies)
					}
					b.StartTimer()
				}
			})
		}
	}
}
