package sitefix

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

type staticLoader struct{ file *File }

func (l staticLoader) Load(string) *File { return l.file }

func TestLocateRejectsNonPositiveColumnForNonJSFile(t *testing.T) {
	file := NewFile("query.sql", "/project/query.sql", "SELECT 1;\n", nil)
	finding := jsv.NewObject(
		jsv.Member{Key: "file", Value: "query.sql"},
		jsv.Member{Key: "line", Value: float64(1)},
		jsv.Member{Key: "column", Value: float64(0)},
	)
	if loc, ok := Locate(finding, staticLoader{file: file}); ok {
		t.Fatalf("Locate returned ok=true (%+v) for column=0, want false", loc)
	}
}

func TestHoldingStatementReturnsNilForDetachedNode(t *testing.T) {
	var factory ast.NodeFactory
	detached := factory.NewIdentifier("x")
	if got := holdingStatement(detached); got != nil {
		t.Fatalf("holdingStatement(detached) = %v, want nil", got)
	}
}

func TestCommentBlockTopWithoutColonDoesNotPanicOrMatch(t *testing.T) {
	const code = "// plain comment\nconst x = 1;\n"
	file := NewFile("a.ts", "/project/a.ts", code, nil)
	statement := file.Source.Statements.Nodes[0]
	top, present := commentBlockTop(file, statement, 1, "no colon here")
	if present {
		t.Fatal("present = true, want false when comment has no colon")
	}
	if top != 1 {
		t.Fatalf("top = %d, want 1", top)
	}
}
