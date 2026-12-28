package frontendfrontend

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestComponentKeptFromTheFirstRender(t *testing.T) {
	for _, example := range []struct {
		name, usage string
		stable      bool
	}{
		{"renderers in a constant memo", "const columns = useMemo(() => [{cell: () => <Row/>, header: function render() { return <Row/> }}], []); return <Table columns={columns}/>", true},
		{"namespace", "const columns = React.useMemo(() => [{cell: () => <Row/>}], []); return <Table columns={columns}/>", true},
		{"dependency", "const columns = useMemo(() => [{cell: () => <Row/>}], [rows]); return <Table columns={columns}/>", false},
		{"no dependency list", "const columns = useMemo(() => [{cell: () => <Row/>}]); return <Table columns={columns}/>", false},
		{"second use outside", "const columns = useMemo(() => [{cell: () => <Row/>}], []); return <><Table columns={columns}/><Row/></>", false},
		{"passed on outside", "const columns = useMemo(() => [{cell: () => <Row/>}], []); return <Table columns={columns} row={Row}/>", false},
		{"other callback", "const columns = build(() => [{cell: () => <Row/>}], []); return <Table columns={columns}/>", false},
	} {
		t.Run(example.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{"panel.tsx": `import React, {useMemo} from "react";
function Panel({rows}) { function Row() { return <input/>; } ` + example.usage + " }"})
			row := testprogram.Find(project.File(t, "panel.tsx"), func(node *ast.Node) bool {
				return ast.IsFunctionDeclaration(node) && node.Name().Text() == "Row"
			})
			if got := firstRenderReason(row, enclosingFunction(row), project.Checker) != ""; got != example.stable {
				t.Errorf("stable = %v, want %v", got, example.stable)
			}
		})
	}
}
