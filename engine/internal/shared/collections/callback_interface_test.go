package collections_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestCallbackInterfaceMatchesResolvedDeclaration(t *testing.T) {
	const source = `
interface Deferred { map(fn: (id: number) => number): void }
interface Overloaded extends Deferred { map(fn: (id: number) => number): void; map(name: string): void }
class Rows extends Array<number> {}
declare const ids: number[], keys: ReadonlySet<number>, deferred: Deferred, custom: Overloaded
declare const inherited: Rows, maybe: readonly number[] | undefined, untyped: any
declare const mixed: number[] | Deferred
ids.map(id => id)
keys.forEach(function (id) {})
inherited.map(id => id)
deferred.map(id => id)
custom.map(id => id)
untyped.map(id => id)
maybe?.map(id => id)
ids["map"](id => id)
ids.filter(id => id > 0)
mixed.map(id => id)
if (Array.isArray(mixed)) mixed.map(id => id)
else mixed.map(id => id)
`
	files := map[string]string{"callbacks.ts": source}
	actual, reference := testprogram.New(t, files), testprogram.New(t, files)
	file := actual.File(t, "callbacks.ts")
	baseline := reference.File(t, "callbacks.ts")
	for _, call := range tsx.Preorder(file) {
		if !ast.IsCallExpression(call) {
			continue
		}
		original := testprogram.NodeAt(baseline, tsx.Start(file, call), call.End(), ast.IsCallExpression)
		if original == nil {
			t.Fatalf("missing reference call for %s", testprogram.Text(file, call))
		}
		want := ""
		if signature := reference.Checker.GetResolvedSignature(original); signature != nil && signature.Declaration() != nil {
			declaration := signature.Declaration()
			if rule.IsDefaultLibrary(reference.Checker, ast.GetSourceFileOfNode(declaration)) && ast.IsInterfaceDeclaration(declaration.Parent) {
				want = declaration.Parent.Name().Text()
			}
		}
		got, found := collections.StandardInterface(call, actual.Checker)
		if got != want || found != (want != "") {
			t.Errorf("%s got %q, %v, resolved %q", testprogram.Text(file, call), got, found, want)
		}
	}
}
