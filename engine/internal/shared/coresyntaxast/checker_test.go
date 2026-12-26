package coresyntaxast

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const checkerSource = `import { Pool } from 'pg';
import * as pgns from 'pg';
import def from 'pg';
const Alias = Pool;
const { Pool: Destructured } = pgns;
const process = 1;
function shadow(window: number) { return window; }
const counter = 1;
counter; counter;
Pool; pgns.Pool; def['Pool']; Alias; Destructured; process; Promise; Symbol;
const { Pool: FromDefault } = def;
FromDefault;
`

func checkerProgram(t *testing.T) (*ast.SourceFile, *checker.Checker) {
	t.Helper()
	const path = "/repo/main.ts"
	fileSystem := vfstest.FromMap(map[string]string{
		path:                               checkerSource,
		"/repo/globals.d.ts":               "declare const Promise: any; declare const window: any; declare const Symbol: any;",
		"/repo/node_modules/pg/index.d.ts": "export class Pool {} declare const pg: { Pool: typeof Pool }; export default pg;",
	}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := &core.CompilerOptions{NoLib: core.TSTrue, StrictNullChecks: core.TSTrue}
	config := tsoptions.NewParsedCommandLine(options, []string{path, "/repo/globals.d.ts"}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: host, SingleThreaded: core.TSTrue})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	return program.GetSourceFile(path), typeChecker
}

// lastUseOf is the last identifier of the given name, which is the use after the declarations.
func lastUseOf(file *ast.SourceFile, name string) *ast.Node {
	var found *ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if node.Kind == ast.KindIdentifier && node.Text() == name {
			found = node
		}
	})
	return found
}

func bindingText(binding *model.ModuleBinding) string {
	if binding == nil {
		return "undefined"
	}
	if binding.Exported == nil {
		return binding.Module + ":undefined"
	}
	return binding.Module + ":" + *binding.Exported
}

func TestCheckerBackedSemantics(test *testing.T) {
	file, typeChecker := checkerProgram(test)
	for name, expected := range map[string]bool{"Promise": true, "Symbol": true, "process": false, "window": false} {
		if actual := IsUnshadowedGlobal(lastUseOf(file, name), name, typeChecker); actual != expected {
			test.Errorf("IsUnshadowedGlobal(%s) = %v, want %v", name, actual, expected)
		}
	}
	for name, expected := range map[string]string{
		"Alias":        "pg:Pool",
		"Destructured": "pg:Pool",
		"FromDefault":  "pg:Pool",
	} {
		if actual := bindingText(ImportedMember(lastUseOf(file, name), typeChecker)); actual != expected {
			test.Errorf("ImportedMember(%s) = %s, want %s", name, actual, expected)
		}
	}
	var memberAccesses []string
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if node.Kind == ast.KindPropertyAccessExpression || node.Kind == ast.KindElementAccessExpression {
			memberAccesses = append(memberAccesses, bindingText(ImportedMember(node, typeChecker)))
		}
	})
	if len(memberAccesses) != 2 || memberAccesses[0] != "pg:Pool" || memberAccesses[1] != "pg:Pool" {
		test.Errorf("ImportedMember of member accesses = %v", memberAccesses)
	}
	var declared *ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if declared == nil && node.Kind == ast.KindVariableDeclaration && node.Name().Kind == ast.KindIdentifier && node.Name().Text() == "counter" {
			declared = node.Name()
		}
	})
	if references := ReferencesOf(declared, file.AsNode(), typeChecker); len(references) != 2 {
		test.Errorf("ReferencesOf(counter) = %d identifiers, want 2", len(references))
	}
	if references := ReferencesOf(declared, file.AsNode(), typeChecker); len(references) != 2 {
		test.Errorf("cached ReferencesOf(counter) = %d identifiers, want 2", len(references))
	}
}
