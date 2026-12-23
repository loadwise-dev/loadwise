package requestnode

import (
	stdcontext "context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfsmock"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func graphFile(text string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app/main.ts", Path: "/app/main.ts"}, text, core.ScriptKindTS)
}

func TestGraphCallSitesAndBackgroundEntries(t *testing.T) {
	source := graphFile(`
    @Processor("mail") class Delivery { @Interval(1) send() {} }
    jobs.mailQueue.process(() => run(run(1)))
    cron.scheduleJob("daily", function () { run(2) })
    new Worker("queue", () => (service.run!)(3))
    other.process(() => run(4))
    `)
	sites := newHotPathState().callSites(source)["run"]
	if len(sites) != 5 {
		t.Fatalf("expected five calls, got %d", len(sites))
	}
	for index, text := range []string{"run(run(1))", "run(1)", "run(2)", "(service.run!)(3)", "run(4)"} {
		if got := tsx.Text(source, sites[index]); got != text {
			t.Errorf("site %d = %q, want %q", index, got, text)
		}
	}
	entries := 0
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		if isBackgroundEntry(node) {
			entries++
		}
	})
	if entries != 5 {
		t.Errorf("got %d entries, want class, method and three callbacks", entries)
	}
}

func TestGraphRequireProbeOrder(t *testing.T) {
	fileSystem := &vfsmock.FSMock{FileExistsFunc: func(file string) bool {
		return file == "/app/lib.js" || file == "/app/lib/index.ts" || file == "/app/dir/index.tsx"
	}}
	context := &rule.Context{Scan: &rule.Scan{FS: fileSystem, CurrentDirectory: "/app"}}
	for _, example := range []struct{ specifier, want string }{
		{"pkg", ""}, {"./lib", "/app/lib.js"}, {"./dir", "/app/dir/index.tsx"}, {"../gone", ""},
	} {
		if got := resolveRequirePath(context, "/app/main.ts", example.specifier); got != example.want {
			t.Errorf("require(%q) = %q, want %q", example.specifier, got, example.want)
		}
	}
}

func TestGraphRenameDetection(t *testing.T) {
	for _, example := range []struct {
		name, text string
		want       bool
	}{
		{"load", "const alias: () => void = load /* saved */\n", true},
		{"load", "const alias = load\n (argument)", false},
		{"load", "const alias = load\n instanceof Function", false},
		{"load", "const alias = load\n + value", false},
		{"load", "export default loader", false},
		{"load", "import {load as fetched} from './file'", true},
		{"load", "const {['load']: fetched} = require('./file')", true},
		{"load", "const {[key]: f} = require('./file')", true},
		{"a[", "module.exports = { alias: a[ }", true},
		{"$load", "exports.alias = $load", true},
	} {
		if got := renamedPattern(example.name).Test(example.text); got != example.want {
			t.Errorf("rename of %q in %q = %t", example.name, example.text, got)
		}
	}
}

func TestGraphCallLimit(t *testing.T) {
	source := graphFile(strings.Repeat("run();", maxCallSites+1))
	state := newHotPathState()
	candidates := make([]*ast.Node, maxCallSites)
	found := state.collectCallSitesFromFiles([]*ast.SourceFile{source}, "run", &candidates, nil)
	if !found.capped || len(found.calls) != 0 || len(candidates) != maxCallSites {
		t.Error("sibling calls exceeded the project-wide cap")
	}
	if got := state.collectCallSitesFromFiles([]*ast.SourceFile{source}, "other", &candidates, nil); got.capped {
		t.Error("exact limit with no extra sites must be complete")
	}
}

func TestGraphCallerFilesExcludeTestsBeforeLimit(t *testing.T) {
	const mainFile = "/repo/main.ts"
	files := map[string]string{
		mainFile:                        "function exact() {} function over() {}",
		"/repo/extra.ts":                "// over()",
		"/repo/dependency.d.ts":         "declare function exact(): void",
		"/repo/node_modules/lib/api.ts": "exact()",
		"/repo/caller.test.ts":          "exact(); onlyInTests()",
	}
	roots := []string{mainFile, "/repo/caller.test.ts", "/repo/dependency.d.ts", "/repo/node_modules/lib/api.ts", "/repo/extra.ts"}
	want := []string{mainFile}
	for index := 1; index < maxCallerFiles; index++ {
		file := "/repo/caller" + strconv.Itoa(index) + ".ts"
		// Text matches count toward the file cap even when there are no actual call sites.
		files[file] = "// exact(); exact(); over()"
		roots = append(roots, file)
		want = append(want, file)
	}
	context := siblingTestContext(files)
	program := siblingProgramFor(context, SiblingConfigEntry{
		ConfigPath: "/repo/tsconfig.json", Options: context.Program.Options, FileNames: roots,
	})
	source := program.GetSourceFile(mainFile)
	context = rule.NewContext(context.Scan, &rule.Program{Scan: context.Scan, TS: program, FS: context.FS()}, source, "perf")
	state := hotPathStateOf(context)
	if !state.searchCallers(context, source.Statements.Nodes[0], false).complete {
		t.Fatal("test and dependency files must not push the exact limit over the cap")
	}
	var got []string
	for _, file := range state.callerFiles(context, "exact") {
		got = append(got, file.FileName())
	}
	if !slices.Equal(got, want) {
		t.Fatalf("caller files = %v, want %v", got, want)
	}
	if state.searchCallers(context, source.Statements.Nodes[1], false).complete {
		t.Fatal("one extra matching source must exceed the cap")
	}
	if len(state.callerFiles(context, "onlyInTests")) != 0 {
		t.Fatal("test-only calls must stay out of the graph")
	}
}

func TestGraphReachability(t *testing.T) {
	const fileName = "/repo/graph.ts"
	context := siblingTestContext(map[string]string{fileName: `
		function leaf() {}
		function indirect() { leaf() }
		function further() { indirect() }
		function unreachable() {}
		function first() { unreachable() }
		function second() { first() }
		function third() { second() }
		queue.process(() => leaf())
		function handle(req, res) { further(); third() }
		const renamed = leaf;
	`})
	program := siblingProgramFor(context, SiblingConfigEntry{
		ConfigPath: "/repo/tsconfig.json", Options: context.Program.Options, FileNames: []string{fileName},
	})
	typeChecker, release := program.GetTypeChecker(stdcontext.Background())
	defer release()
	source := program.GetSourceFile(fileName)
	context = rule.NewContext(context.Scan, &rule.Program{Scan: context.Scan, TS: program, FS: context.FS(), Checker: typeChecker, Options: context.Program.Options}, source, "perf")
	state := hotPathStateOf(context)
	leaf := source.Statements.Nodes[0]
	if _, complete := AllProjectCallers(context, leaf); complete || state.crossConfigCallers[leaf].complete {
		t.Error("the cached caller count must account for the alias")
	}
	for _, example := range []struct {
		index        int
		rank, reason string
	}{
		{0, "request", "reachable from a request handler in 3 calls"},
		{1, "request", "reachable from a request handler in 2 calls"},
		{2, "request", "called from a request handler"},
		{3, "", ""},
	} {
		declaration := source.Statements.Nodes[example.index]
		got := state.reachableRank(context, declaration)
		if got.Rank != example.rank || got.Reason != example.reason {
			t.Errorf("rank for %s = %+v, want %q %q", declaration.Name().Text(), got, example.rank, example.reason)
		}
	}
}
