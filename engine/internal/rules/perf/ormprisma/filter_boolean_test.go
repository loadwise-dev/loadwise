package ormprisma

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestFilterBooleanExistence(t *testing.T) {
	const standard = "export function check(values: readonly string[]) { "
	const positive = "return values.filter(Boolean).length > 0; }"
	cases := []struct {
		file, source string
		report       bool
	}{
		{"positive.ts", standard + positive, true},
		{"absent.ts", standard + "return 0 === values.filter(Boolean).length; }", true},
		{"condition.ts", standard + "if (values.filter(Boolean).length) return true; }", true},
		{"count.ts", standard + "return values.filter(Boolean).length; }", false},
		{"scalar.ts", standard + "return values.filter(Boolean).length && 'yes'; }", false},
		{"shadow.ts", standard + "const Boolean = () => true; " + positive, false},
		{"direct.ts", standard + "Boolean = replacement; " + positive, false},
		{"global.ts", standard + "globalThis['Boolean'] = replacement; " + positive, false},
		{"alias.ts", standard + "const target = globalThis; target.Boolean = replacement; " + positive, false},
		{"custom.ts", "export function check(values: { filter(callback: BooleanConstructor): string[] }) { " + positive, false},
	}
	files := make(map[string]string)
	for _, test := range cases {
		files[test.file] = "declare const replacement: BooleanConstructor; " + test.source
	}
	project := testprogram.New(t, files)
	for _, test := range cases {
		file := project.File(t, test.file)
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		reported := false
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			reported = report.RuleID == "filter-for-existence"
		}
		CheckFilterExistence(testprogram.Find(file, ast.IsCallExpression), context, nil)
		if reported != test.report {
			t.Errorf("%s: reported %v, want %v", test.file, reported, test.report)
		}
	}
}
