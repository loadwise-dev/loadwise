package maint

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestAppendImportSkipsCommentCommas(t *testing.T) {
	for _, comment := range []string{"// a, b\n  ", "/* a, b */"} {
		code := "import {\n  foo " + comment + ",\n} from './shared';"
		file := sitefix.NewFile("run.ts", "/project/run.ts", code, nil)
		clause := moduleImports(file.Source)[0].AsImportDeclaration().ImportClause
		edit, ok := appendedSpecifier(code, clause.AsImportClause().NamedBindings, "bar")
		want := strings.Replace(code, ",\n}", ",\n  bar,\n}", 1)
		if got := sitefix.ApplyEdits(code, []sitefix.Edit{edit}); !ok || got != want {
			t.Errorf("append = %q, want %q", got, want)
		}
	}
}

func TestStatementEndingSkipsComments(t *testing.T) {
	for _, next := range []string{"(work())", "[1]", "`text`", "`text ${x}`", "+value", "-value", "/x/.test(value)", "/=/.test(value)", "<T>(value)", "work()"} {
		code := "function run() {\n  if (ready) {\n    start()\n  }\n  // note\n  /* more */ " + next + "\n}"
		file := sitefix.NewFile("run.ts", "/project/run.ts", code, nil)
		fn := tsx.Statements(file.Source.AsNode())[0]
		plan := extractionPlan{fn: fn, file: file, statement: tsx.Statements(fn.Body())[0]}
		if ending, ok := statementEnding(&plan); ending != "" || ok != (next == "work()") {
			t.Errorf("before %q got (%q, %v)", next, ending, ok)
		}
	}
}
