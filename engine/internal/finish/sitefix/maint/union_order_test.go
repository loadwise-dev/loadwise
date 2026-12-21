package maint

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

// TestUnionOrderAgreesWithTypeScript checks unionOrderAgrees against what TypeScript 6 prints for each variable of an
// isolated program (typeToString with extractionTypeFormat); a union TypeScript orders differently must not agree.
func TestUnionOrderAgreesWithTypeScript(t *testing.T) {
	source := sitefix.Parse("C:/scratch/unions.ts", `interface Foo { a: number }
interface Bar { b: string }
enum Color { Red, Green }
declare const v1: string | undefined;
declare const v2: number | null;
declare const v3: number | string;
declare const v4: boolean | undefined;
declare const v5: null | string | undefined;
declare const v6: 'y' | 'x';
declare const v7: Bar | Foo | undefined;
declare const v8: 2 | 1 | undefined;
declare const v9: Color | undefined;
declare const v10: (() => void) | undefined;
declare const v11: { a: number } | undefined;
declare const v12: string | number | boolean | null | undefined;
declare const v13: Promise<string> | string;
declare const v14: symbol | boolean;
declare const v15: 'a' | boolean;
declare const v16: Foo | boolean | null;
declare const v17: 'a' | number | undefined;
declare const v18: Array<string | number> | undefined;
declare const v19: void | string;
declare const v20: Record<string, Foo> | undefined | null;
const z = Math.random() > 0.5 ? 'a' : 1;
declare const n1: { a: string | null; b?: Foo | null };
declare const n2: (pos: number) => number | undefined;
declare const n3: { id: number; d: string | null }[];
declare const n4: Map<string, 'b' | 'a'>;
declare const n5: { x?: { y: boolean | null } | null } | undefined;
declare const n6: Promise<Foo | undefined>;
`, core.ScriptKindTS)
	typeScript := map[string]string{
		"v1": "string | undefined", "v2": "number | null", "v3": "string | number", "v4": "boolean | undefined",
		"v5": "string | null | undefined", "v6": `"x" | "y"`, "v7": "Foo | Bar | undefined", "v8": "2 | 1 | undefined",
		"v9": "Color | undefined", "v10": "(() => void) | undefined", "v11": "{ a: number; } | undefined",
		"v12": "string | number | boolean | null | undefined", "v13": "string | Promise<string>",
		"v14": "boolean | symbol", "v15": `boolean | "a"`, "v16": "boolean | Foo | null",
		"v17": `number | "a" | undefined`, "v18": "(string | number)[] | undefined", "v19": "string | void",
		"v20": "Record<string, Foo> | null | undefined", "z": `1 | "a"`,
		"n1": "{ a: string | null; b?: Foo | null; }", "n2": "(pos: number) => number | undefined",
		"n3": "{ id: number; d: string | null; }[]", "n4": `Map<string, "b" | "a">`,
		"n5": "{ x?: { y: boolean | null; } | null; } | undefined", "n6": "Promise<Foo | undefined>",
	}
	mustAgree := map[string]bool{"v1": true, "v2": true, "v3": true, "v4": true, "v5": true, "v10": true, "v11": true,
		"v12": true, "v13": true, "v16": true, "v17": true, "v20": true, "n1": true, "n2": true, "n3": true, "n5": true,
		"n6": true}
	program := programFor(source)
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) {
			name := node.Name().Text()
			typ := program.checker.GetTypeAtLocation(node.Name())
			text := program.checker.TypeToStringEx(typ, node, extractionTypeFormat, nil)
			agrees := (&unionOrder{program.checker, node, extractionTypeFormat}).agrees(typ, text, 0)
			if agrees && text != typeScript[name] {
				t.Errorf("%s: agrees, but typescript-go prints %q and TypeScript %q", name, text, typeScript[name])
			}
			if mustAgree[name] && !agrees {
				t.Errorf("%s: %q should agree", name, text)
			}
		}
		node.ForEachChild(visit)
		return false
	}
	source.AsNode().ForEachChild(visit)
}
