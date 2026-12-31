package exposurecors

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseFrontendSource(source string) *ast.SourceFile {
	const fileName = "/view.tsx"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, source, core.ScriptKindTSX)
}

func TestFrontendImportedModules(t *testing.T) {
	file := parseFrontendSource(`
        import "react-dom";
        import "preact/jsx-runtime";
        import type { Component } from "vue";
        import "react-dom";
        export * from "react";
        const runtime = import("solid-js");
    `)
	want := []string{"react-dom", "preact/jsx-runtime", "vue"}
	context := &rule.Context{File: file}
	if got := importedModules(file).Values(); !slices.Equal(got, want) {
		t.Fatalf("import order and duplicates: got %q, want %q", got, want)
	}
	for _, test := range []struct {
		name string
		want bool
	}{
		{"react", false}, {"react-dom", true}, {"preact", true}, {"vue", true},
		{"Vue", false}, {"pre", false}, {"solid-js", false},
	} {
		if got := importsPackage(context, file, []string{test.name}); got != test.want {
			t.Errorf("importsPackage(%q) = %t, want %t", test.name, got, test.want)
		}
	}
}

func TestFrontendHtmlProperty(t *testing.T) {
	for _, test := range []struct{ source, want string }{
		{`({ ["__html"]: computed, "__html": first, __html: second })`, `"__html": first`},
		{`({ ...other, __html, "__html": second })`, "__html"},
		{`({ get __html() { return html }, html: text })`, ""},
	} {
		file := parseFrontendSource(test.source)
		object := tsx.SkipParentheses(file.Statements.Nodes[0].Expression())
		got := ""
		if property := htmlProperty(object); property != nil {
			got = tsx.Text(file, property)
		}
		if got != test.want {
			t.Errorf("htmlProperty(%s) = %q, want %q", test.source, got, test.want)
		}
	}
}
