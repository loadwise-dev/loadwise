package ormtypeorm

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func projectionSource(source string) *ast.SourceFile {
	const path = "/repo/projection.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: path, Path: path}, source, core.ScriptKindTS)
}

func TestIsWhereOnlyOptions(t *testing.T) {
	for _, example := range []struct {
		arguments string
		want      bool
	}{
		{"", true}, {"{}", true}, {"{where}", true}, {"{'where': filter}", true},
		{"{where, where: filter}", true}, {"{['where']: filter}", false},
		{"{where, select}", false}, {"{...filter}", false}, {"{}, {}", false},
	} {
		call := projectionSource("find(" + example.arguments + ");").Statements.Nodes[0].Expression()
		if got := IsWhereOnlyOptions(call); got != example.want {
			t.Errorf("IsWhereOnlyOptions(%s) = %v", example.arguments, got)
		}
	}
}

func TestReturnedRowMap(t *testing.T) {
	for _, example := range []struct {
		body string
		want bool
	}{
		{"return ((await find())).map(fn)", true},
		{"const rows = await find(); return rows.map(fn)", true},
		{"let rows = await find(); return rows.map(fn)", false},
		{"const rows = await find(); use(rows); return rows.map(fn)", false},
		{"const rows = await find(); return other.map(fn)", false},
		{"return (await find()).map(fn, this)", false},
		{"return (await find()).filter(fn)", false},
	} {
		file := projectionSource("async function list() {" + example.body + "}")
		var awaited *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsAwaitExpression(node) {
				awaited = node
			}
		}
		if got := ReturnedRowMap(awaited) != nil; got != example.want {
			t.Errorf("ReturnedRowMap(%q) matched = %v", example.body, got)
		}
	}
}

func TestTypeormProjectionOrder(t *testing.T) {
	const path = "/repo/projection.ts"
	const decorators = "/repo/node_modules/@n8n/typeorm/index.d.ts"
	fileSystem := bundled.WrapFS(vfstest.FromMap(map[string]string{
		decorators: "declare function Column(...args: any[]): any; declare function Entity(): any; declare function PrimaryColumn(): any;",
		path: `
			class Base {
				@PrimaryColumn() id: number;
				@Column('text') legacy: string;
			}
			@Entity() class Row extends Base {
				@Column('jsonb') payload: string;
				@Column('text', {select: false}) hidden: string;
				@Column() title: string;
			}
			declare const repo: { find(): Row[] };
			function list() {
				return repo.find().map(row => ({label: row.title, key: row.id, duplicate: row.title}));
			}
		`,
	}, true))
	host := compiler.NewCompilerHost("/repo", fileSystem, bundled.LibPath(), nil, nil)
	options := tsoptions.NewParsedCommandLine(&core.CompilerOptions{Lib: []string{"lib.es5.d.ts"}}, []string{path, decorators},
		tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	file := program.GetSourceFile(path)
	rowMap := tsx.Statements(file.Statements.Nodes[3].Body())[0].Expression()
	call := rowMap.Expression().Expression()
	rowType := typeChecker.GetTypeAtLocation(tsx.Parameters(tsx.Arguments(rowMap)[0])[0].Name())
	for _, example := range []struct {
		field    string
		selected bool
	}{
		{"title", true}, {"id", true}, {"hidden", false}, {"missing", false},
	} {
		selected := TypeormReadableColumn(rowType, example.field, typeChecker)
		if selected == nil || *selected != example.selected {
			t.Errorf("expected readable column %s to be %v", example.field, example.selected)
		}
	}
	if TypeormReadableColumn(typeChecker.GetTypeAtLocation(call), "id", typeChecker) != nil {
		t.Error("array type was treated as an entity")
	}
	const expected = "Consider select: { title: true, id: true } to avoid loading unused wide columns (payload, legacy). Confirm that subscribers and loaders do not need the full entity."
	var messages []string
	loadwiseProgram := &rule.Program{TS: program, Checker: typeChecker, FS: fileSystem}
	defer loadwiseProgram.Track()()
	context := &rule.Context{File: file, Checker: typeChecker}
	context.Reporter = func(_ *rule.Context, reported rule.Report) {
		node, ruleID, message, reason, details := reported.Node, reported.RuleID, reported.Message, reported.ContextualReason, reported.Details
		if node.Text() != "find" || ruleID != "typeorm-wide-projection" || reason != "" || details != nil {
			t.Errorf("unexpected report at %s for %s", node.Text(), ruleID)
		}
		messages = append(messages, message)
	}
	CheckTypeormProjection(call, rowMap, context)
	if len(messages) != 1 || messages[0] != expected {
		t.Fatalf("got %q, want one report %q", messages, expected)
	}
}

func TestColumnOptions(t *testing.T) {
	for _, example := range []struct {
		arguments             string
		valid, selected, wide bool
	}{
		{"'text', {select: false as const}, {select: (true)}", true, true, true},
		{"'jsonb', {type: 'varchar'}", true, true, false},
		{"{type: 'longblob', select: visible}", true, false, true},
		{"{type: 'Text'}", true, true, false},
		{"{transformer: value}", false, false, false},
		{"{primary: true}", false, true, false},
		{"{nullable}", false, true, false},
		{"{select}", false, false, false},
		{"{...options}", false, false, false},
	} {
		call := projectionSource("Column(" + example.arguments + ");").Statements.Nodes[0].Expression()
		info := columnInfo(call)
		if (info != nil) != example.valid || info != nil && (info.selected != example.selected || info.wide != example.wide) {
			t.Errorf("columnInfo(%s) = %+v", example.arguments, info)
		}
		if selected := isColumnSelected(call); selected != example.selected {
			t.Errorf("isColumnSelected(%s) = %v", example.arguments, selected)
		}
	}
}
