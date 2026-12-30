package ormpool

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestEffectivePrismaWhere(t *testing.T) {
	const filename = "options.ts"
	project := testprogram.New(t, map[string]string{filename: `
declare const options: object, key: string, id: number;
const computed = { ["where"]: {} };
const duplicate = { where: {}, where: { id } };
const overwritten = { where: { id }, where: {} };
const spread = { where: {}, ...{ where: { id } } };
const last = { ...options, where: {} };
const unknown = { where: {}, ...options };
const unrelated = { ["data"]: {} };
const keyUnknown = { where: {}, [key]: { id } };
const implicit = { where: undefined };
const dynamicFilter = { get where() { return { id }; } };
`})
	want := map[string]bool{
		"computed": true, "duplicate": false, "overwritten": true, "spread": false, "last": true,
		"unknown": false, "unrelated": true, "keyUnknown": false, "implicit": true, "dynamicFilter": false,
	}
	for _, statement := range project.File(t, filename).Statements.Nodes {
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			name := declaration.Name().Text()
			expected, exists := want[name]
			if !exists {
				continue
			}
			for _, strict := range []bool{false, true} {
				unfiltered := expected && !(strict && name == "implicit")
				if got := lacksPrismaWhere(declaration.Initializer(), project.Checker, strict); got != unfiltered {
					t.Errorf("%s with strict=%v, got %v, want %v", name, strict, got, unfiltered)
				}
			}
			delete(want, name)
		}
	}
	if len(want) != 0 {
		t.Errorf("untested cases %v", want)
	}
}
