package binder

import (
	"testing"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/diagnostics"
	"github.com/microsoft/typescript-go/internal/parser"
)

func TestLoadwiseBinderFailureRefusesTheFile(t *testing.T) {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.ts", Path: "/a.ts"}, "class A {}\n", core.ScriptKindTS)
	// A class without its data is no tree the parser makes, so binding it panics.
	file.Statements.Nodes[0] = &ast.Node{Kind: ast.KindClassDeclaration}
	for range 2 {
		BindSourceFile(file)
	}
	if issues := file.Diagnostics(); !file.IsBound() || len(issues) != 1 || issues[0].Code() != diagnostics.LoadwiseParserFailed.Code() {
		t.Fatalf("bound %v, issues %v", file.IsBound(), issues)
	}
	next := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/b.ts", Path: "/b.ts"}, "class B {}\n", core.ScriptKindTS)
	if BindSourceFile(next); len(next.Diagnostics()) != 0 || next.Locals["B"] == nil {
		t.Fatal("a later file was not bound after the failure")
	}
}
