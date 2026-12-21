package fixkit

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestNameTaken(t *testing.T) {
	for _, test := range []struct {
		text, name string
		taken      bool
	}{
		{"const rows = 1;", "rows", true},
		{"const rowsById = 1;", "rows", false},
		{"const text = 'rows'; // rows", "rows", false},
		{`const r\u006fws = 1;`, "rows", true},
		{`const other = '\u006f';`, "rows", false},
	} {
		if taken := NameTaken(sitefix.Parse("/a.ts", test.text, core.ScriptKindTS), test.name); taken != test.taken {
			t.Errorf("%s: %s taken = %v, want %v", test.text, test.name, taken, test.taken)
		}
	}
}

func TestNewImportGoesAfterTheCommentOnTheLastLine(t *testing.T) {
	for _, test := range []struct{ before, after string }{
		{"import a from 'a'; // eslint-disable-line", "\nrun(a);\n"},
		{"import a from 'a'; /* keep */", "\nrun(a);\n"},
		{"'use client'; // keep", "\nrun();\n"},
		{"'use strict'; /* keep */", "\nrun();\n"},
		{"import a from 'a'; // eslint-disable-line", "\r\nrun(a);\r\n"},
		{"'use client'; /* keep */", "\r\nrun();\r\n"},
	} {
		text := test.before + test.after
		source := sitefix.Parse("C:/scratch/file.ts", text, core.ScriptKindTS)
		var imports []*ast.Node
		for _, statement := range tsx.Statements(source.AsNode()) {
			if ast.IsImportDeclaration(statement) {
				imports = append(imports, statement)
			}
		}
		edit := NewImportInsertion(text, source, imports, []string{"import x from 'x';"})
		if edit.Start != len(test.before) {
			t.Errorf("%q: inserted at %d, want %d", text, edit.Start, len(test.before))
		}
	}
}
