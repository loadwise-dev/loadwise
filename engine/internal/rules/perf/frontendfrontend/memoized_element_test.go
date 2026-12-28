package frontendfrontend

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestMemoizedNestedElement(t *testing.T) {
	const setup = `import React, {useMemo, useMemo as cache} from "react";
    import {Counter, Badge} from "./parts";
    function Local() { const [open] = React.useState(false); return <b>{open}</b>; }
    function Panel({done, ...rest}: {done: boolean}) {
        const active = useMemo(() => !done, [done]);
        function Row() { `
	for _, example := range []struct {
		name, child, usage string
		report             bool
	}{
		{"memoized status", "", "const status = useMemo(() => { if (active && !done) return <Row/>; if (done) return <Row/>; return null }, [active, done]); return <div>{status}</div>", false},
		{"namespace", "", "return React.useMemo(() => <Row/>, [])", false},
		{"alias", "", "return cache(() => <Row/>, [])", false},
		{"shadowed", "", "function cache(fn) {return fn()} return cache(() => <Row/>, [])", true},
		{"no dependencies", "", "return useMemo(() => <Row/>)", true},
		{"fresh literal", "", "return useMemo(() => <Row/>, [{}])", true},
		{"fresh binding", "", "const options = {}; return useMemo(() => <Row/>, [options])", true},
		{"fresh rest", "", "return useMemo(() => <Row/>, [rest])", true},
		{"form control", "if (done) return <input/>;", "return useMemo(() => <Row/>, [done])", true},
		{"mixed use", "", "const cached = useMemo(() => <Row/>, []); return <div>{cached}<Row/></div>", true},
		{"stateful", "React.useState(0);", "return useMemo(() => <Row/>, [done])", true},
		{"stateful child", "if (done) return <div><Local/></div>;", "return useMemo(() => <Row/>, [done])", true},
		{"imported stateful child", "if (done) return <Badge><Counter/></Badge>;", "return useMemo(() => <Row/>, [done])", true},
		{"imported plain child", "if (done) return <Badge>Done</Badge>;", "return useMemo(() => <Row/>, [done])", false},
		{"another callback", "", "return <div>{cache(() => () => <Row/>, [])()}</div>", true},
		{"shared module", "", "return <Row/>", true},
	} {
		t.Run(example.name, func(t *testing.T) {
			source := setup + example.child + "return <span/>; } " + example.usage + " }"
			project := testprogram.New(t, map[string]string{
				"panel.tsx": source,
				"parts.tsx": `import {useState} from "react";
export function Counter() { const [count] = useState(0); return <i>{count}</i>; }
export function Badge({children}) { return <b>{children}</b>; }`,
			})
			file := project.File(t, "panel.tsx")
			row := testprogram.Find(file, func(node *ast.Node) bool {
				return ast.IsFunctionDeclaration(node) && node.Name() != nil && node.Name().Text() == "Row"
			})
			if row == nil {
				t.Fatal("missing nested component")
			}
			rendered := collectRenderedComponents(enclosingFunction(row), project.Checker)
			if rendered[row] != example.report {
				t.Errorf("Row reported = %t, want %t", rendered[row], example.report)
			}
		})
	}
}
