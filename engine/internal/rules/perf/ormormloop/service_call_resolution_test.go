package ormormloop

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSignatureDeclarationMatchesChecker(t *testing.T) {
	const source = "/repo/calls.ts"
	const library = "/repo/service.ts"
	files := vfstest.FromMap(map[string]string{
		library: "export function load<T>(value: T) { return value }",
		source: `
			import { load as renamed } from "./service";
			const key = "lookup" as const;
			const store = { [key]: renamed };
			const { lookup: alias } = store;
			renamed(1);
			store.lookup("row");
			store[key](true);
			alias({ id: 1 });

			function choose(id: number): number;
			function choose(id: string): string;
			function choose(id: number | string) { return id }
			choose(1);
			choose("row");
			declare const dynamic: any;
			dynamic(1);
			dynamic.lookup("row");
		`,
	}, true)
	config := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{source, library},
		tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config: config, Host: compiler.NewCompilerHost("/repo", files, "/lib", nil, nil), SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	var singleCalls, overloads, dynamicCalls int
	for _, call := range tsx.Preorder(program.GetSourceFile(source)) {
		if !ast.IsCallExpression(call) {
			continue
		}
		label := scanner.GetTextOfNode(call)
		got := SignatureDeclaration(call, typeChecker)
		direct, known := directCallDeclaration(call, typeChecker)
		resolved := typeChecker.GetResolvedSignature(call)
		if label == "dynamic(1)" || label == `dynamic.lookup("row")` {
			dynamicCalls++
			if !known || direct != got || resolved != nil && resolved.Declaration() != nil {
				t.Errorf("%s should bypass argument checking for a declarationless signature", label)
			}
			if label == "dynamic(1)" && (got == nil || !ast.IsVariableDeclaration(got)) {
				t.Error("untyped call should fall back to the variable symbol")
			}
			if label == `dynamic.lookup("row")` && got != nil {
				t.Error("untyped member should have no declaration")
			}
			continue
		}
		if resolved == nil || got == nil || got != resolved.Declaration() {
			t.Fatalf("%s did not match the checker's declaration", label)
		}
		switch got.Name().Text() {
		case "load":
			singleCalls++
			if !known || direct != got {
				t.Errorf("%s missed the single signature", label)
			}
		case "choose":
			overloads++
			implementation := ServiceSignatureDeclaration(call, typeChecker)
			if known || got.Body() != nil || !IsProjectFunction(implementation) {
				t.Errorf("%s should resolve the overload then select its implementation", label)
			}
		}
	}
	if singleCalls != 4 || overloads != 2 || dynamicCalls != 2 {
		t.Fatalf("checked %d single, %d overloaded and %d untyped calls", singleCalls, overloads, dynamicCalls)
	}
}

// unionOrderCase is one union-order program; js holds what the JS checker reports.
type unionOrderCase struct {
	Name  string
	Files map[string]string
	Main  string
	JS    []string
}

// Both checkers report the union member method that comes first by file and
// position, whatever order each compiler gives the union's members.
func TestServiceMethodMatchesJSUnionOrder(t *testing.T) {
	raw, err := os.ReadFile("testdata/service-union-order.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []unionOrderCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range cases {
		t.Run(scenario.Name, func(t *testing.T) {
			if got := unionRunSites(t, scenario); !slices.Equal(got, scenario.JS) {
				t.Errorf("selected %v, want %v", got, scenario.JS)
			}
		})
	}
}

// unionRunSites returns file:line of the declaration selected for every run call
// in main.ts, using the compiler options of the JS performance test helper.
func unionRunSites(t *testing.T, scenario unionOrderCase) []string {
	t.Helper()
	const root = "/repo"
	sources := map[string]string{
		root + "/main.ts":                         scenario.Main,
		root + "/node_modules/typeorm/index.d.ts": "export declare class Runner { query(sql: string): void }",
	}
	names := []string{root + "/main.ts"}
	for _, name := range slices.Sorted(maps.Keys(scenario.Files)) {
		sources[root+"/"+name] = scenario.Files[name]
		names = append(names, root+"/"+name)
	}
	options := &core.CompilerOptions{
		Target: core.ScriptTargetES2022, Module: core.ModuleKindNodeNext, ModuleResolution: core.ModuleResolutionKindNodeNext,
		Strict: core.TSTrue, AllowJs: core.TSTrue, SkipLibCheck: core.TSTrue, Types: []string{}, Lib: []string{"lib.es2022.d.ts"},
	}
	config := tsoptions.NewParsedCommandLine(options, names, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: root})
	files := bundled.WrapFS(vfstest.FromMap(sources, true))
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config: config, Host: compiler.NewCompilerHost(root, files, bundled.LibPath(), nil, nil), SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	var sites []string
	// Resolve every call in order, as the rule does, since lookups create types.
	for _, call := range tsx.Preorder(program.GetSourceFile(root + "/main.ts")) {
		if !ast.IsCallExpression(call) {
			continue
		}
		method := ServiceSignatureDeclaration(call, typeChecker)
		property := tsx.Unreparse(call.Expression())
		if !ast.IsPropertyAccessExpression(property) || property.Name().Text() != "run" {
			continue
		}
		if method == nil {
			t.Fatalf("%s did not resolve", scanner.GetTextOfNode(call))
		}
		file := ast.GetSourceFileOfNode(method)
		line := scanner.GetECMALineOfPosition(file, scanner.SkipTrivia(file.Text(), method.Pos())) + 1
		sites = append(sites, fmt.Sprintf("%s:%d", path.Base(file.FileName()), line))
	}
	return sites
}
