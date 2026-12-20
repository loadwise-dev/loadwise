package scanservice

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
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

func TestIsolatedCheckerTypesAFileAlone(t *testing.T) {
	scan := &rule.Scan{}
	file := parseForTest("/project/source.ts", isolatedSource)
	typeChecker := IsolatedChecker(scan, file)
	if typeChecker != IsolatedChecker(scan, file) {
		t.Fatal("the checker of a file is built once")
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
