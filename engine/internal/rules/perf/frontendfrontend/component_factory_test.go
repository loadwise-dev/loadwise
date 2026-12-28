package frontendfrontend

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestComponentInsideFactory(t *testing.T) {
	const setup = `import React, {memo as wrap, forwardRef} from "react";
const Input = () => null;
`
	const body = `function Row() { return <input/>; }
const Panel = wrap(function Panel() { return <Row/>; });
return Panel;`
	const injected = `Build.deps = [Input]; export default Build;`
	for _, example := range []struct {
		name, body, uses string
		report           bool
	}{
		{"injected component definition", body, injected, false},
		{"created at module initialization", body, "const Root = Build(Input);", false},
		{"forward ref", "function Row() {return <i/>} return forwardRef((props, ref) => <Row/>);", injected, false},
		{"no stable use", body, "export default Build;", true},
		{"unresolved alias", body, injected + "const other = Build;", true},
		{"empty dependency metadata", body, "Build.deps = [];", true},
		{"render inside returned definition", "function Row() {return <i/>} const Panel = wrap(() => <Row/>); return <Panel/>;", injected, true},
		{"another component calls factory", body, injected + "function Parent(){ const Current = Build(Input); return <Current/> }", true},
		{"unknown memo", "function wrap(callback){return callback()} " + body, injected, true},
		{"mutable result", "function Row() {return <i/>} let Panel = wrap(() => <Row/>); return Panel;", injected, true},
		{"also returns JSX", "if (arg) return <Row/>;" + body, injected, true},
		{"ordinary render", "function Row() {return <i/>} return <Row/>;", injected, true},
		{"collection render", "function Row() {return <i/>} return arg.map(() => <Row/>);", injected, true},
	} {
		t.Run(example.name, func(t *testing.T) {
			source := setup + example.uses + " function Build(arg) {" + example.body + "}"
			project := testprogram.New(t, map[string]string{"panel.tsx": source})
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
