package injectionrequestforgery

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A JSDoc `@satisfies` tag does not type the value, where a `@type` cast does.
func TestUntypedKnexMemberThroughParentheses(t *testing.T) {
	for receiver, want := range map[string]bool{
		"db.knex":                               true,
		"(db).knex":                             true,
		"((db).knex)":                           true,
		"/** @satisfies {any} */ (db).knex":     true,
		"(/** @satisfies {any} */ (db)).knex":   true,
		"/** @satisfies {any} */ ((db).knex)":   true,
		"/** @type {any} */ (db).knex":          false,
		"(/** @type {any} */ (db)).knex":        false,
		"/** @type {any} */ (db.knex)":          false,
		"/** @satisfies {any} */ (db.queries)":  false,
		"/** @satisfies {any} */ (db).knex.raw": false,
	} {
		fileSystem := bundled.WrapFS(vfstest.FromMap(map[string]string{
			"/repo/query.js": "function load(db) { " + receiver + "; }\n",
		}, true))
		options := tsoptions.NewParsedCommandLine(
			&core.CompilerOptions{Lib: []string{"lib.es2022.d.ts"}, AllowJs: core.TSTrue}, []string{"/repo/query.js"},
			tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"},
		)
		host := compiler.NewCompilerHost("/repo", fileSystem, bundled.LibPath(), nil, nil)
		program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
		program.BindSourceFiles()
		typeChecker, release := program.GetTypeChecker(t.Context())
		function := tsx.Statements(program.GetSourceFile("/repo/query.js").AsNode())[0]
		expression := tsx.Statements(function.Body())[0].Expression()
		if got := isUntypedKnexMember(expression, &model.SecurityRuleContext{Context: &rule.Context{Checker: typeChecker}}); got != want {
			t.Errorf("%s: got %t, want %t", receiver, got, want)
		}
		release()
	}
}
