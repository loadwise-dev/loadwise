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

func TestReactListIndexKey(t *testing.T) {
	const rows = `declare const rows: {id: string; active: boolean}[]; `
	for _, example := range []struct {
		source string
		want   bool
	}{
		{`rows.map((row, i) => <Row key={i} />)`, true},
		{`rows.map((row, i) => row.active ? <Row key={i + 1} /> : null)`, true},
		{`rows.map((row, i) => row.active && <Row key={String(i)} />)`, true},
		{`[...rows].map((row, i) => <Row key={i} />)`, true},
		{`const sorted = [...rows]; sorted.map((row, i) => <Row key={i} />)`, true},
		{`const names = ["a"]; names.push(next); names.map((row, i) => <Row key={i} />)`, true},
		{`const names = ["a", "b"]; names.reverse(); names.map((row, i) => <Row key={i} />)`, true},
		{`const names = ["a"]; names["unshift"](next); names.map((row, i) => <Row key={i} />)`, true},
		{`const names = ["a"]; names[0] = next; names.map((row, i) => <Row key={i} />)`, true},
		{`const names = ["a"]; function other(names) { names.reverse(); } names.map((row, i) => <Row key={i} />)`, false},
		{`const names = ["a"]; names.push(next); [...names].map((row, i) => <Row key={i} />)`, true},
		{`const names = ["a"]; names.map((row, i) => <Row key={i} />); names.push(next)`, false},
		{`const names = ["a"]; [...names].map((row, i) => <Row key={i} />)`, false},
		{`const names = ["a"]; names.forEach(log); names.map((row, i) => <Row key={i} />)`, false},
		{`rows["map"]((row, i) => <Row key={"row-" + i} />)`, true},
		{`rows.map((row, i) => { if (row.active) { const i = row.id; return <Row key={i} />; } return null; })`, false},
		{`rows.map((row, i) => <Row key={row.id + i} />)`, false},
		{`rows.map((row, i) => { const render = () => <Row key={i} />; return <Row key={row.id} />; })`, false},
		{`["open", "closed"].map((row, i) => <Row key={i} />)`, false},
	} {
		if found := findingState(t, "Rows.tsx", rows+example.source, "react-index-as-key") != noFinding; found != example.want {
			t.Errorf("%s: finding = %t, want %t", example.source, found, example.want)
		}
	}
}

func TestVueListKeys(t *testing.T) {
	const rows = `import { h } from "vue";
    declare const rows: string[], keyed: Record<string, {key: string}>, active: boolean;
    const field = "key"; `
	for _, example := range []struct {
		source string
		want   bool
	}{
		{`rows.map(row => h("li", null, row))`, true},
		{`rows.map(row => active ? h("li", {["class"]: "row"}, row) : null)`, true},
		{`rows.map(row => active && h("li", row))`, true},
		{`rows.map(row => h("li", {["key"]: row}, row))`, false},
		{`rows.map(row => h("li", {[field]: row}, row))`, false},
		{`rows.map(row => h("li", keyed[row], row))`, false},
		{`rows.map(row => h("li", active ? { key: row } : { key: "row-" + row }, row))`, false},
		{`rows.map(row => h("li", { ...keyed[row] }, row))`, false},
	} {
		if found := findingState(t, "Rows.ts", rows+example.source, "vue-v-for-missing-key") != noFinding; found != example.want {
			t.Errorf("%s: finding = %t, want %t", example.source, found, example.want)
		}
	}
}

func BenchmarkListCallbacks(b *testing.B) {
	const listCount = 64
	var source strings.Builder
	for i := range listCount {
		fmt.Fprintf(&source, "function render%d(rows: {id: string}[]) { return rows.map((row, index) => { const label = row.id.toUpperCase(); return <Row key={row.id} active={index === 0} label={label} />; }); }\n", i)
	}
	project := testprogram.New(b, map[string]string{"Rows.tsx": source.String()})
	file := project.File(b, "Rows.tsx")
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
			checkCall(call, context)
		}
	}
}
