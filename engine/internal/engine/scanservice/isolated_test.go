package scanservice

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const isolatedSource = `import { missing } from "./not-there";
export function first(values: string[], count: number) {
  const mapped = values.map((value) => value.length + count);
  return [mapped, missing];
}
`

func parseForTest(fileName string, text string) *ast.SourceFile {
	options := ast.SourceFileParseOptions{FileName: fileName, Path: tspath.ToPath(fileName, "/", true)}
	return parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(fileName))
}

func findIdentifier(node *ast.Node, name string, found **ast.Node) bool {
	if ast.IsIdentifier(node) && node.Text() == name && node.Parent != nil && ast.IsVariableDeclaration(node.Parent) {
		*found = node
		return true
	}
	return node.ForEachChild(func(child *ast.Node) bool { return findIdentifier(child, name, found) })
}

func TestIsolatedCheckerPerWorker(t *testing.T) {
	scan := &rule.Scan{}
	file := parseForTest("/project/shared.ts", isolatedSource)
	var declaration *ast.Node
	if !findIdentifier(file.AsNode(), "mapped", &declaration) {
		t.Fatal("no declaration of mapped")
	}
	results := make(chan *checker.Checker, 2)
	start := make(chan struct{})
	for range cap(results) {
		go func() {
			<-start
			getChecker := IsolatedChecker(scan, file)
			results <- getChecker()
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first == nil || second == nil || first == second {
		t.Fatal("workers sharing a parsed file must have independent checkers")
	}
	types := make(chan string, cap(results))
	for _, typeChecker := range []*checker.Checker{first, second} {
		go func() {
			types <- typeChecker.TypeToString(typeChecker.GetTypeAtLocation(declaration))
		}()
	}
	for range cap(types) {
		if got := <-types; got != "number[]" {
			t.Errorf("shared syntax produced type %q, want number[]", got)
		}
	}
}

func TestIsolatedCheckerTypesAFileAlone(t *testing.T) {
	scan := &rule.Scan{}
	file := parseForTest("/project/source.ts", isolatedSource)
	getChecker := IsolatedChecker(scan, file)
	typeChecker := getChecker()
	if typeChecker != getChecker() {
		t.Fatal("a file task should reuse its checker")
	}
	var declaration *ast.Node
	if !findIdentifier(file.AsNode(), "mapped", &declaration) {
		t.Fatal("no declaration of mapped")
	}
	if got := typeChecker.TypeToString(typeChecker.GetTypeAtLocation(declaration)); got != "number[]" {
		t.Fatalf("mapped has type %q, want number[] (the standard library resolved, imports left alone)", got)
	}
}

// On a case-insensitive file system the scan's program lower-cases file.Path(); the isolated program must key the
// file's metadata by that same path, as ts.createProgram stamps impliedNodeFormat on the file itself.
func TestIsolatedProgramKeepsTheMetadataOfACaseInsensitivePath(t *testing.T) {
	const fileName = "/Project/Source.cts"
	options := ast.SourceFileParseOptions{FileName: fileName, Path: tspath.ToPath(fileName, "/", false)}
	file := parser.ParseSourceFile(options, "export const value = 1;\n", core.GetScriptKindFromFileName(fileName))
	program := New("").isolatedProgram(file)
	if got := program.GetSourceFileMetaData(file.Path()).ImpliedNodeFormat; got != core.ResolutionModeCommonJS {
		t.Fatalf("the .cts file has implied format %v, want CommonJS", got)
	}
}
