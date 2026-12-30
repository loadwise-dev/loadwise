package ormtypeorm

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func pageSizeTestFile(source string) *ast.SourceFile {
	const name = "/service.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, source, core.ScriptKindTS)
}

func TestPageSizeProjectMethodPaths(t *testing.T) {
	for _, example := range []struct {
		path       string
		dependency bool
	}{
		{"/repo/node_modules/service/index.ts", true},
		{`C:\repo\node_modules\service\index.ts`, true},
		{"/repo/old_node_modules/service.ts", false},
		{"/repo/node_modules.ts", false},
	} {
		if pageSizeNodeModules.Test(example.path) != example.dependency {
			t.Errorf("dependency path %q, want %t", example.path, example.dependency)
		}
	}
}

func TestPageSizeOptionValue(t *testing.T) {
	for _, example := range []struct {
		options, want string
		unknown       bool
	}{
		{"{}", "", false},
		{"options", "", true},
		{"{take: 1, take: 0}", "0", false},
		{"{take: first, ...dynamic}", "", true},
		{"{...dynamic, take}", "take", false},
		{"({ ...{ take: pageSize } } as const)", "pageSize", false},
		{"{get take() { return 1 }}", "", true},
		{"{take: fallback, [key]: 1}", "", true},
	} {
		file := pageSizeTestFile("query(" + example.options + ");")
		value, unknown := optionValue(astkit.Argument(file.Statements.Nodes[0].Expression(), 0), "take")
		got := ""
		if value != nil {
			got = tsx.Text(file, value)
		}
		if got != example.want || unknown != example.unknown {
			t.Errorf("optionValue(%s) = (%q, %t), want (%q, %t)", example.options, got, unknown, example.want, example.unknown)
		}
	}
}

func TestPageSizeCursorLimit(t *testing.T) {
	for _, example := range []struct {
		source string
		want   bool
	}{
		{"(db.find()).sort().limit(size)", true},
		{"db.find().limit", false},
		{"other.limit(db.find())", false},
		{"db.find()['limit'](size)", false},
		{"db.find().skip(2).toArray()", false},
	} {
		file := pageSizeTestFile(example.source)
		var find *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && tsx.Text(file, node.Expression()) == "db.find" {
				find = node
				break
			}
		}
		if find == nil || hasChainedCursorLimit(find) != example.want {
			t.Errorf("cursor limit in %q, want %t", example.source, example.want)
		}
	}
}

func TestPageSizePostgresLimit(t *testing.T) {
	const name = "/service.ts"
	const pg = "/node_modules/pg/index.d.ts"
	const source = `
		function list() {
			pool.query("SELECT * FROM rows LiMiT\t$02", [a, b]);
			pool.query("limit $0", [zero]);
			pool.query("limit $3", [first, second]);
			pool.query("limit $9999999999999999999999", [big]);
			pool.query("unlimit $1", [notLimit]);
			pool.query("limit $1 limit $2", ([c, d] as const));
			const nested = () => pool.query("limit $1", [nestedValue]);
			pool.query("limit $1", values);
			pool.query("SELECT 'LIMIT $1' FROM rows WHERE id = $1 LIMIT 4", [key]);
			pool.query("SELECT * FROM rows WHERE id = $1 /* LIMIT $1 */ LIMIT $2", [key, afterComment]);
			pool.query("SELECT * FROM rows WHERE EXISTS (SELECT 1 FROM other LIMIT $1) LIMIT $2", [inner, outer]);
			pool.query("SELECT * FROM rows WHERE EXISTS (SELECT 1 FROM other LIMIT $1) LIMIT 5", [inner]);
			pool.query("SELECT * FROM rows LIMIT /* size */ $1", [beforeSpread, ...more]);
			pool.query("SELECT * FROM rows LIMIT $2", [...keys, ambiguous]);
			pool.query("SELECT * FROM rows LIMIT $1", [...sizes]);
			pool.query("SELECT * FROM rows LIMIT $1", [,]);
			pool.query("SELECT * FROM rows LIMIT $1 % 10", [clamped]);
		}
	`
	fileSystem := vfstest.FromMap(map[string]string{
		name: source,
		pg:   "declare class Pool { query(sql: string, params: any): any; } declare const pool: Pool;",
	}, true)
	options := &core.CompilerOptions{NoLib: core.TSTrue}
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, []string{name, pg}, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
		Host:           compiler.NewCompilerHost("/", fileSystem, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	file := program.GetSourceFile(name)
	loadwiseProgram := &rule.Program{Checker: typeChecker, TS: program, FS: fileSystem}
	defer loadwiseProgram.Track()()
	context := rule.NewContext(&rule.Scan{}, loadwiseProgram, file, "perf")
	method := file.Statements.Nodes[0]
	sites := limitCallsIn(method, context)
	wantValues := []string{"b", "c", "afterComment", "outer", "beforeSpread"}
	if len(sites) != len(wantValues) {
		t.Fatalf("got %d PostgreSQL page sizes, want %d", len(sites), len(wantValues))
	}
	for i, want := range wantValues {
		if got := tsx.Text(file, sites[i].value); got != want {
			t.Errorf("page size %d = %q, want %q", i, got, want)
		}
	}
}
