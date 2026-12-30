package orminstance

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestOffsetPlaceholderIndex(test *testing.T) {
	cases := []struct {
		sql   string
		mysql bool
		want  int
		ok    bool
	}{
		{"SELECT ? LIMIT ? OFFSET ?", false, 2, true},
		{"SELECT ?? FROM ?? WHERE value = ? LIMIT ?, ?", true, 3, true},
		{"SELECT '😀?', `?`, \"?\" /* OFFSET ? */ LIMIT ? OFFSET ?", false, 1, true},
		{"SELECT ? -- OFFSET ?\n LIMIT ?3, ?4", false, 2, true},
		{"SELECT ?3 LIMIT ? OFFSET ?", false, 0, false},
		{"SELECT ?3 LIMIT ? OFFSET ?2", false, 1, true},
		{"SELECT ? LIMIT ?, ? OFFSET ?", true, 3, true},
		{"SELECT ? LIMIT 1 OFFSET ?0", false, -1, true},
		{"SELECT ? LIMIT 1 OFFSET 2", false, 0, false},
		{"SELECT `OFFSET ?` # OFFSET ?\n LIMIT ? OFFSET ?", true, 1, true},
	}
	for _, example := range cases {
		got, ok := offsetPlaceholderIndex(example.sql, example.mysql)
		if got != example.want || ok != example.ok {
			test.Errorf("offsetPlaceholderIndex(%q, %v) = %d, %v; want %d, %v", example.sql, example.mysql, got, ok, example.want, example.ok)
		}
	}
}

func TestPGOffsetBindings(test *testing.T) {
	file := parseORMPattern("[first,,third,...others,last]")
	elements := file.Statements.Nodes[0].Expression().Elements()
	// Source order, repeated placeholders, holes, casts, arithmetic, comments and spreads.
	sql := "SELECT 'OFFSET $1' OFFSET ($3::int8)::bigint ROWS; OFFSET $2; OFFSET $3; OFFSET $1; OFFSET $4; OFFSET $5; OFFSET $999"
	if got := PostgresOffsetBindings(sql, elements); !slices.Equal(got, []*ast.Node{elements[2], elements[0]}) {
		test.Fatalf("unexpected ordered bindings: %v", got)
	}
	if got := PostgresOffsetBindings("OFFSET $1 + 2; OFFSET $3::text; /* OFFSET $1 */ OFFSET $0", elements); got != nil {
		test.Fatalf("unexpected raw offsets: %v", got)
	}
}

func TestOffsetOptionsAndMessages(test *testing.T) {
	file := parseORMPattern("((model.findMany))({skip: 1, ...other, skip: (1.25e4 as number)}); model.findMany({skip: 2, ...other}); model.findMany({skip});")
	call := file.Statements.Nodes[0].Expression()
	if got := calleeText(call); got != "model.findMany" {
		test.Errorf("calleeText = %q", got)
	}
	literal := optionValue(call.Arguments()[0], "skip")
	if literal == nil {
		test.Fatal("expected final skip to win")
	}
	if value, ok := literalOffset(literal, nil); !ok || value != 12500 {
		test.Errorf("literalOffset = %v, %v", value, ok)
	}
	if got := optionValue(file.Statements.Nodes[1].Expression().Arguments()[0], "skip"); got != nil {
		test.Error("unknown spread could replace skip")
	}
	if got := optionValue(file.Statements.Nodes[2].Expression().Arguments()[0], "skip"); got == nil || !ast.IsIdentifier(got) || got.Text() != "skip" {
		test.Error("missing shorthand property")
	}
	label := offsetLabel(file.Statements.Nodes[1].Expression().Expression())
	if got := literalMessage(label, 1e21, 10000.5); got != "The offset of findMany() is 1e+21, above 10000.5, so "+skippedRows {
		test.Errorf("literalMessage = %q", got)
	}
	if got := inputMessage(label); got != "The offset of findMany() comes from request input with no upper bound, so "+skippedRows {
		test.Errorf("inputMessage = %q", got)
	}
}
