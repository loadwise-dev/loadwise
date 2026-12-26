package secinput

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseSource(name string, text string) *ast.SourceFile {
	options := ast.SourceFileParseOptions{FileName: "/" + name, Path: tspath.Path("/" + name)}
	return parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(name))
}

func TestParameterizedSqlKeepsOperators(t *testing.T) {
	source := parseSource("a.ts", "q(`SELECT 1 FROM t WHERE a < ${x} && b > ${y}`);")
	var template *ast.Node
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		if ast.IsTemplateExpression(node) {
			template = node
		}
	})
	sql, params, ok := parameterizeTemplate(template, source, func(int) string { return "?" })
	if !ok || len(params) != 2 || sql != `"SELECT 1 FROM t WHERE a < ? && b > ?"` {
		t.Fatalf("got %q %v %v", sql, params, ok)
	}
}

func TestPathImportEdit(t *testing.T) {
	cases := []struct {
		name, file, text string
		offered          bool
		start            int
	}{
		{"property named path", "a.ts", "export const route = { path: '/' };", false, 0},
		{"shorthand property", "a.ts", "export const route = { path };", false, 0},
		{"method named path", "a.ts", "export class A { path() {} }", false, 0},
		{"member read", "a.ts", "export const url = request.path;", true, 0},
		{"after a byte order mark and shebang", "a.ts", "\uFEFF#!/usr/bin/env node\nexport const a = 1;", true, 23},
		{"import.meta makes a module", "a.js", "const here = import.meta.url;", true, 0},
		{"script", "a.js", "const here = 1;", false, 0},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			edit, ok := pathImportEdit(parseSource(each.file, each.text))
			if ok != each.offered {
				t.Fatalf("offered %v, want %v", ok, each.offered)
			}
			if ok && edit.Start != each.start {
				t.Fatalf("start %d, want %d", edit.Start, each.start)
			}
		})
	}
}

func TestPathImportEditIgnoresJSDocStatements(t *testing.T) {
	text := "/** @typedef {string} Name */\nimport fs from 'node:fs';\nfs.x();"
	edit, ok := pathImportEdit(parseSource("a.js", text))
	if want := strings.Index(text, "\nfs.x"); !ok || edit.Start != want {
		t.Fatalf("got %+v %v, want an edit at %d", edit, ok, want)
	}
}

func TestAddedImportsKeepTheCommentOfTheLastImport(t *testing.T) {
	text := "import fs from 'node:fs'; // eslint-disable-line\r\nfs.x();\r\n"
	source := parseSource("a.ts", text)
	at := strings.Index(text, "\r\n")
	pathImport, offered := pathImportEdit(source)
	if !offered || pathImport.Start != at || pathImport.NewText != "\r\nimport path from 'node:path';" {
		t.Errorf("path: %+v %v", pathImport, offered)
	}
	_, edits, ok := randomIntBinding(source, text)
	if !ok || len(edits) != 1 || edits[0].Start != at || edits[0].NewText != "\r\n"+secureRandomImport {
		t.Errorf("randomInt: %+v %v", edits, ok)
	}
	if edit, offered := pathImportEdit(parseSource("a.ts", "import fs from 'node:fs'; fs.x();")); offered {
		t.Errorf("code on the import line: %+v", edit)
	}
}
