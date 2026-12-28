package testprogram_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// patches/0005: a name reached through an index signature has a symbol exactly where TypeScript 6.0.3 gave one. The
// rules take "no symbol" to mean that the name is not declared.
func TestIndexSymbolsMatchTypeScript6(t *testing.T) {
	cases := []struct {
		declaration string
		found       bool
	}{
		{"interface Shape { [m: string]: any }; declare const x: Shape;", true},
		{"declare const x: { [m: string]: any };", true},
		{"declare class Statics { static [m: string]: any }; const x = Statics;", true},
		{"interface Box<T> { [m: string]: T }; declare const x: Box<number>;", false},
		{"declare class Client { [m: string]: any }; declare const x: Client;", false},
		{"declare class Base { [m: string]: any } declare class Client extends Base {}; declare const x: Client;", false},
		{"interface Dict { [m: string]: string } interface Env extends Dict {}; declare const x: Env;", false},
		{"type Literal<T> = { [m: string]: T }; declare const x: Literal<string>;", false},
		{"declare const x: { [m: string]: any } & { a: 1 };", false},
		{"declare const x: Record<string, number>;", false},
	}
	for _, test := range cases {
		project := testprogram.New(t, map[string]string{"a.ts": "export {};\n" + test.declaration + " x.user;\n"})
		access := testprogram.Find(project.File(t, "a.ts"), ast.IsPropertyAccessExpression)

		if found := project.Checker.GetSymbolAtLocation(access.Name()) != nil; found != test.found {
			t.Errorf("%s: symbol found %v, want %v", test.declaration, found, test.found)
		}
	}
}
