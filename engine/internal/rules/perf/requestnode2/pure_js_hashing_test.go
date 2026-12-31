package requestnode2

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestBcryptjsProgramPaths(t *testing.T) {
	for _, test := range []struct {
		path     string
		included bool
	}{
		{`C:\app\node_modules\@types\bcryptjs\index.d.ts`, true},
		{"/app/node_modules/bcryptjs/index.ts", true},
		{"/app/node_modules/bcryptjs-extra/index.ts", false},
		{"/app/node_modules/bcrypt/index.ts", false},
	} {
		if bcryptjsPackagePath.Test(test.path) != test.included {
			t.Errorf("unexpected path match for %s", test.path)
		}
	}
}

func TestBcryptFirstCallUsesFirstKnownCost(t *testing.T) {
	const path = "/repo/src/auth.ts"
	const declarations = "/repo/node_modules/@types/bcryptjs/index.d.ts"
	fileSystem := vfstest.FromMap(map[string]string{
		path:                 `genSalt(8); const rounds = 1.25; compare("message", "hash"); hash("a", rounds); hash("b", 10);`,
		declarations:         `declare function genSalt(rounds:number):string; declare function compare(text:string, hash:string):boolean; declare function hash(text:string, rounds:number):string;`,
		"/repo/package.json": "{}",
	}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{path, declarations}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	scan := &rule.Scan{CurrentDirectory: "/repo", FS: fileSystem, Policy: &rule.Policy{}}
	job := &rule.Program{Scan: scan, TS: program, Checker: typeChecker, FS: fileSystem, Options: program.Options()}
	t.Cleanup(job.Track())
	context := rule.NewContext(scan, job, program.GetSourceFile(path), "performance")
	reports := 0
	context.Reporter = func(_ *rule.Context, reported rule.Report) {
		node, id, message := reported.Node, reported.RuleID, reported.Message
		reports++
		if node.Text() != "compare" || id != "password-hash-pure-js" || !strings.Contains(message, "at cost 1.25 burns") {
			t.Errorf("unexpected report %s at %s: %s", id, node.Text(), message)
		}
	}
	var calls []*ast.Node
	tsx.ForEachDescendant(context.File.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
			Check(node, context)
		}
	})
	if reports != 1 {
		t.Errorf("got %d reports, want one", reports)
	}

	// A cached file summary must pick the same source location regardless of hook order.
	reports = 0
	reverse := rule.NewContext(scan, job, context.File, "performance")
	reverse.Reporter = context.Reporter
	for i := len(calls) - 1; i >= 0; i-- {
		Check(calls[i], reverse)
	}
	if reports != 1 {
		t.Errorf("reverse traversal got %d reports, want one", reports)
	}
}
