package frontendfrontend2

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestListProjectionCandidates(t *testing.T) {
	const setup = `import { h as render } from "vue";
		declare const rows: string[];
		declare function h(value: string): string;
	`
	for _, sample := range []struct {
		source, ruleID string
		want           bool
	}{
		{`rows.map(row => h(row))`, "vue-v-for-missing-key", false},
		{`rows.map(row => row ? String(row) : render("li", null, row))`, "vue-v-for-missing-key", true},
		{`rows.map(row => render("li", {key: row}, row))`, "vue-v-for-missing-key", false},
		{`["fixed"].map(row => render("li", null, row))`, "vue-v-for-missing-key", false},
		{`rows.map((row, i) => row ? h(row) : <Row key={i} />)`, "react-index-as-key", true},
		{`rows.map((row, i) => row ? h(row) : <Row key={row} />)`, "react-index-as-key", false},
	} {
		if got := findingState(t, "Rows.tsx", setup+sample.source, sample.ruleID) != noFinding; got != sample.want {
			t.Errorf("%s: finding = %t, want %t", sample.source, got, sample.want)
		}
	}
}

func BenchmarkListProjections(b *testing.B) {
	for _, sample := range []struct{ name, setup, expression string }{
		{"backend", "declare function normalize(row: string): string;", "normalize(row)"},
		{"vue", `import { h as render } from "vue";`, `render("li", {key: row}, row)`},
	} {
		b.Run(sample.name, func(b *testing.B) {
			var source strings.Builder
			source.WriteString(sample.setup)
			const projections = 128
			for index := range projections {
				fmt.Fprintf(&source, "function project%d(rows: string[]) { return rows.filter(Boolean).map(row => %s); }\n", index, sample.expression)
			}
			project := testprogram.New(b, map[string]string{"rows.ts": source.String()})
			file := project.File(b, "rows.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			var calls []*ast.Node
			for _, node := range tsx.Preorder(file) {
				if ast.IsCallExpression(node) {
					calls = append(calls, node)
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				for _, call := range calls {
					checkListKeys(call, context)
				}
			}
		})
	}
}
