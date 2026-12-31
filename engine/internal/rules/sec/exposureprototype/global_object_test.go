package exposureprototype

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestGlobalObjectSurvivesTypeAugmentation(t *testing.T) {
	for source, want := range map[string]bool{
		"export {}; Object.assign(a, b);": true,
		"export {}; declare global { interface Object { extra?: string } } Object.assign(a, b);": true,
		"export {}; const Object = make(); Object.assign(a, b);":                                 false,
		"import { Object } from './own'; Object.assign(a, b);":                                   false,
		"export function run(Object: any) { Object.assign(a, b); }":                              false,
	} {
		project := testprogram.New(t, map[string]string{"main.ts": source, "own.ts": "export const Object = { assign() {} };"})
		receiver := testprogram.Find(project.File(t, "main.ts"), func(node *ast.Node) bool {
			return ast.IsIdentifier(node) && node.Text() == "Object" && ast.IsPropertyAccessExpression(node.Parent)
		})
		if got := isGlobalObject(receiver, project.Checker); got != want {
			t.Errorf("%s: got %v, want %v", source, got, want)
		}
	}
}
