package requestnode2

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func listenerExpression(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/listener.ts", Path: "/listener.ts"}, source, core.ScriptKindTS)
	return file.Statements.Nodes[0].Expression()
}

func TestListenerCleanupTarget(t *testing.T) {
	for _, test := range []struct {
		registration, cleanup string
		matches               bool
	}{
		{`bus.on("d\u0061ta", handle)`, "bus.off('data', (handle))", true},
		{"bus.on('🔥', handle)", "bus.removeListener(`🔥`, handle)", true},
		{"bus.on(kind.name, handle)", "bus.off((kind.name), handle)", true},
		{"bus.on('data', handle)", "bus.off('DATA', handle)", false},
		{"bus.on('data', handle)", "bus.off('data', other)", false},
		{"bus.on('data', fn.bind(this))", "bus.off('data', fn.bind(this))", false},
		{"bus.on('data', () => {})", "bus.off('data', () => {})", false},
	} {
		got := matchesCleanupTarget(listenerExpression(test.cleanup), listenerExpression(test.registration), nil, nil)
		if got != test.matches {
			t.Errorf("%s then %s: got %v", test.registration, test.cleanup, got)
		}
	}
}

func TestListenerIteration(t *testing.T) {
	for _, test := range []struct {
		source  string
		bounded bool
	}{
		{"xs.map((item, index) => item)", true},
		{"xs.map((item, index, list) => item)", false},
		{"xs.reduce((sum, item, index) => sum)", true},
		{"xs.reduce((sum, item, index, list) => sum)", false},
		{"xs.forEach((...items) => {})", false},
		{"xs.map(function(item) {})", false},
	} {
		if got := readsListByIteration(listenerExpression(test.source)); got != test.bounded {
			t.Errorf("%s: got %v", test.source, got)
		}
	}
}

func TestResolveConstAliasLimit(t *testing.T) {
	const path = "/repo/a.ts"
	const source = `
        const first = "ready";
        const second = first;
        const third = (second as string);
        const fourth = third;
        let mutable = first;
        check(third, fourth, mutable);
    `
	fileSystem := vfstest.FromMap(map[string]string{path: source}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	statements := program.GetSourceFile(path).Statements.Nodes
	arguments := statements[len(statements)-1].Expression().Arguments()
	for index, expected := range []string{"ready", "first", "mutable"} {
		if got := ResolveConstAlias(arguments[index], typeChecker).Text(); got != expected {
			t.Errorf("alias %s resolved to %q, want %q", arguments[index].Text(), got, expected)
		}
	}
}
