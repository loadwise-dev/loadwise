package seccore

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const pgReceiverSource = `import direct from 'pg';
import * as namespace from 'pg';
import { escapeIdentifier as named } from 'pg';
import * as other from 'other';
declare function require(name: 'pg' | 'other'): any;
const required = require('pg');
const requiredOther = require('other');
declare const column: string;
direct.escapeIdentifier(column);
namespace.escapeIdentifier(column);
named(column);
required.escapeIdentifier(column);
other.escapeIdentifier(column);
requiredOther.escapeIdentifier(column);
`

func TestPgEscapeIdentifierFollowsEveryImportForm(t *testing.T) {
	const path = "/repo/main.ts"
	const declarations = "export function escapeIdentifier(text: string): string;"
	fileSystem := vfstest.FromMap(map[string]string{
		path:                                  pgReceiverSource,
		"/repo/node_modules/pg/index.d.ts":    declarations + " declare const pg: { escapeIdentifier: typeof escapeIdentifier }; export default pg;",
		"/repo/node_modules/other/index.d.ts": declarations,
	}, true)
	options := &core.CompilerOptions{NoLib: core.TSTrue}
	config := tsoptions.NewParsedCommandLine(options, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	program := compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: host, SingleThreaded: core.TSTrue})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)

	expected := map[string]bool{
		"direct": true, "namespace": true, "named": true, "required": true, "other": false, "requiredOther": false,
	}
	checked := 0
	for _, statement := range program.GetSourceFile(path).Statements.Nodes {
		if !ast.IsExpressionStatement(statement) {
			continue
		}
		call := statement.Expression()
		receiver := call.Expression()
		if ast.IsPropertyAccessExpression(receiver) {
			receiver = receiver.Expression()
		}
		name := tsx.Text(program.GetSourceFile(path), receiver)
		if actual := isPgEscapeIdentifierCall(call, typeChecker, 2); actual != expected[name] {
			t.Errorf("%s: recognised = %v, want %v", name, actual, expected[name])
		}
		checked++
	}
	if checked != len(expected) {
		t.Fatalf("checked %d calls, want %d", checked, len(expected))
	}
}
