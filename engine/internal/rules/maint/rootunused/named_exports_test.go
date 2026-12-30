package rootunused

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// The expected values were recorded from the TypeScript engine on the same source.
const namedExportsSource = "const a = 1, b = 2, c = 3; const s = '😀'; export { a, b as bb, c, };\r\nexport {\n x, y };\nlet x = 1, y = 2;\nexport { x, y }; export { a as z }; module.exports = { p: 1, 'q': 2, ...r, [s]: 3, m() {} }; exports.k = 1; module.exports.w = 2;\n"

func TestRecordLocalNamedExportFixesMatchesTheTypeScript(t *testing.T) {
	sourceFile := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.ts", Path: tspath.Path("/a.ts")}, namedExportsSource, core.ScriptKindTS)
	declarationByLocal := jskit.NewMap[string, LocalDeclaration]()
	namedExports := RecordLocalNamedExports(sourceFile.Statements.Nodes, declarationByLocal)
	if got := namedExports.Names.Values(); !reflect.DeepEqual(got, []string{"a", "c", "x", "y"}) {
		t.Fatalf("names = %v", got)
	}
	exports := []model.ExportedName{}
	for index, name := range []string{"a", "b", "c", "x", "y", "z"} {
		exports = append(exports, model.ExportedName{Name: name, Line: 1, Column: index})
	}
	used := jskit.NewSet("a", "b", "c", "x", "y")
	RecordLocalNamedExportFixes(sourceFile, "a.ts", namedExports, used, exports)

	firstLine := "const a = 1, b = 2, c = 3; const s = '😀'; export { a, b as bb, c, };"
	lastLine := "export { x, y }; export { a as z }; module.exports = { p: 1, 'q': 2, ...r, [s]: 3, m() {} }; exports.k = 1; module.exports.w = 2;"
	want := []model.ExportedName{
		{Name: "a", Line: 1, Column: 0, Runtime: true,
			MakePrivate: &model.FixChange{File: "a.ts", Line: 1, Before: firstLine, After: "const a = 1, b = 2, c = 3; const s = '😀'; export { b as bb, c, };"},
			NamedList:   &model.NamedExportListEntry{Spans: [][2]int{{52, 53}, {55, 62}, {64, 65}}, Index: 0}},
		{Name: "b", Line: 1, Column: 1},
		{Name: "c", Line: 1, Column: 2, Runtime: true,
			MakePrivate: &model.FixChange{File: "a.ts", Line: 1, Before: firstLine, After: "const a = 1, b = 2, c = 3; const s = '😀'; export { a, b as bb, };"},
			NamedList:   &model.NamedExportListEntry{Spans: [][2]int{{52, 53}, {55, 62}, {64, 65}}, Index: 2}},
		{Name: "x", Line: 1, Column: 3, Runtime: true,
			MakePrivate: &model.FixChange{File: "a.ts", Line: 5, Before: lastLine, After: "export { y }; export { a as z }; module.exports = { p: 1, 'q': 2, ...r, [s]: 3, m() {} }; exports.k = 1; module.exports.w = 2;"},
			NamedList:   &model.NamedExportListEntry{Spans: [][2]int{{9, 10}, {12, 13}}, Index: 0}},
		{Name: "y", Line: 1, Column: 4, Runtime: true,
			MakePrivate: &model.FixChange{File: "a.ts", Line: 5, Before: lastLine, After: "export { x }; export { a as z }; module.exports = { p: 1, 'q': 2, ...r, [s]: 3, m() {} }; exports.k = 1; module.exports.w = 2;"},
			NamedList:   &model.NamedExportListEntry{Spans: [][2]int{{9, 10}, {12, 13}}, Index: 1}},
		{Name: "z", Line: 1, Column: 5},
	}
	if !reflect.DeepEqual(exports, want) {
		t.Fatalf("exports = %+v\nwant     %+v", exports, want)
	}
}

func TestCommonJsExportNamesMatchesTheTypeScript(t *testing.T) {
	sourceFile := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.ts", Path: tspath.Path("/a.ts")}, namedExportsSource, core.ScriptKindTS)
	got := [][]string{}
	for _, statement := range sourceFile.Statements.Nodes {
		names := []string{}
		for _, name := range CommonJsExportNames(statement) {
			names = append(names, name.Text())
		}
		if len(names) > 0 {
			got = append(got, names)
		}
	}
	want := [][]string{{"p", "q", "m"}, {"k"}, {"w"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("names = %v, want %v", got, want)
	}
}

func TestLiteralCommonJsExportKeys(t *testing.T) {
	for _, sample := range []struct {
		source string
		names  []string
	}{
		{"exports['read-count'] = read;", []string{"read-count"}},
		{"module.exports['write'] = write;", []string{"write"}},
		{"module['exports'] = { create, remove };", []string{"create", "remove"}},
		{"module['exports'].load = load;", []string{"load"}},
		{"module.exports[key] = load;", nil},
		{"module[key].load = load;", nil},
		{"const exports = {}; exports['read'] = read;", nil},
		{"const module = {}; module['exports'] = { create };", nil},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/lib.cjs", Path: "/lib.cjs"}, sample.source, core.ScriptKindJS)
		var names []string
		for _, statement := range file.Statements.Nodes {
			for _, name := range CommonJsExportNames(statement) {
				names = append(names, name.Text())
			}
		}
		if !reflect.DeepEqual(names, sample.names) {
			t.Errorf("%s: exports %v, want %v", sample.source, names, sample.names)
		}
	}
}

func TestWithoutListEntriesMatchesTheTypeScript(t *testing.T) {
	spans := [][2]int{{9, 10}, {12, 13}, {15, 16}}
	if got, ok := WithoutListEntries("export { a, b, c };", spans, jskit.NewSet(0, 2)); !ok || got != "export { b };" {
		t.Errorf("got %q %v", got, ok)
	}
	if got, ok := WithoutListEntries("export { a, b, c, } /* x */;", spans, jskit.NewSet(0, 1, 2)); !ok || got != "export {  } /* x */;" {
		t.Errorf("got %q %v", got, ok)
	}
}
