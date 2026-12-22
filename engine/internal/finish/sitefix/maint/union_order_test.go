package maint

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

const unionsSource = `interface Foo { a: number }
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
type Def = { a: 1 } | { b: 2 };
type Steps = Array<ReadonlyArray<Def> | Def>;
declare const steps: Steps;
const element = steps[0];
declare const direct: Def | ReadonlyArray<Def>;
declare const picked: Pick<Foo & Bar, 'b' | 'a'>;
declare const action: 'create' | 'edit' | 'create-template';
declare const loose: { f: (...args: any[]) => void } | 'any' | null;
`

// unionsTypeScript is what TypeScript 6 prints for each variable of unionsSource (typeToString with
// extractionTypeFormat). Where it lists a union in creation order, another query history can print it in another.
var unionsTypeScript = map[string]string{
	"v1": "string | undefined", "v2": "number | null", "v3": "string | number", "v4": "boolean | undefined",
	"v5": "string | null | undefined", "v6": `"y" | "x"`, "v7": "Foo | Bar | undefined", "v8": "2 | 1 | undefined",
	"v9": "Color | undefined", "v10": "(() => void) | undefined", "v11": "{ a: number; } | undefined",
	"v12": "string | number | boolean | null | undefined", "v13": "string | Promise<string>",
	"v14": "boolean | symbol", "v15": `boolean | "a"`, "v16": "boolean | Foo | null",
	"v17": `number | "a" | undefined`, "v18": "(string | number)[] | undefined", "v19": "string | void",
	"v20": "Record<string, Foo> | null | undefined", "z": `1 | "a"`,
	"n1": "{ a: string | null; b?: Foo | null; }", "n2": "(pos: number) => number | undefined",
	"n3": "{ id: number; d: string | null; }[]", "n4": `Map<string, "a" | "b">`,
	"n5": "{ x?: { y: boolean | null; } | null; } | undefined", "n6": "Promise<Foo | undefined>",
	"steps": "Steps", "element": "readonly Def[] | Def", "direct": "Def | readonly Def[]",
	"picked": `Pick<Foo & Bar, "a" | "b">`, "action": `"create" | "edit" | "create-template"`,
	"loose": `{ f: (...args: any[]) => void; } | "any" | null`,
}

// forEachUnionsVariable calls visit with each variable of unionsSource, its type text and whether orderedTypeText
// decides its order.
func forEachUnionsVariable(t *testing.T, visit func(name string, text string, ordered bool)) {
	t.Helper()
	source := sitefix.Parse("C:/scratch/unions.ts", unionsSource, core.ScriptKindTS)
	program := programFor(source)
	var walk func(node *ast.Node) bool
	walk = func(node *ast.Node) bool {
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) {
			typ := program.checker.GetTypeAtLocation(node.Name())
			text, ordered := orderedTypeText(program.checker, typ, node, extractionTypeFormat)
			visit(node.Name().Text(), text, ordered)
		}
		node.ForEachChild(walk)
		return false
	}
	source.AsNode().ForEachChild(walk)
}

// TestUnionOrderAgreesWithTypeScript checks unionOrderAgrees against what TypeScript 6 prints for each variable of an
// isolated program; a union TypeScript orders differently must not agree.
func TestUnionOrderAgreesWithTypeScript(t *testing.T) {
	mustAgree := map[string]bool{"v1": true, "v2": true, "v3": true, "v4": true, "v5": true, "v10": true, "v11": true,
		"v12": true, "v13": true, "v16": true, "v17": true, "v20": true, "n1": true, "n2": true, "n3": true, "n5": true,
		"n6": true, "steps": true}
	// element prints `readonly Def[] | Def` only while nothing resolved Def before the array type, and direct, picked
	// and action follow the order their literal and named types were first created in.
	mustNotAgree := map[string]bool{"element": true, "direct": true, "picked": true, "action": true}
	forEachUnionsVariable(t, func(name string, text string, ordered bool) {
		if ordered && text != unionsTypeScript[name] {
			t.Errorf("%s: agrees, but typescript-go prints %q and TypeScript %q", name, text, unionsTypeScript[name])
		}
		if mustAgree[name] && !ordered {
			t.Errorf("%s: %q should agree", name, text)
		}
		if mustNotAgree[name] && ordered {
			t.Errorf("%s: %q should not agree", name, text)
		}
	})
}

// TestUndecidedOrderKeepsLengthAndPrintability: where the union order is undecided, the two texts still have the same
// length and lines, and unprintableType matches both or neither, so a fix refused for those reasons is refused by
// TypeScript too.
func TestUndecidedOrderKeepsLengthAndPrintability(t *testing.T) {
	seen := 0
	forEachUnionsVariable(t, func(name string, text string, ordered bool) {
		typeScript, known := unionsTypeScript[name]
		if !known {
			t.Fatalf("%s: no TypeScript text", name)
		}
		seen++
		if jskit.Length(text) != jskit.Length(typeScript) || strings.Count(text, "\n") != strings.Count(typeScript, "\n") {
			t.Errorf("%s: %q and TypeScript's %q differ in length or lines", name, text, typeScript)
		}
		if unprintableType.MatchString(text) != unprintableType.MatchString(typeScript) {
			t.Errorf("%s: unprintableType decides %q and TypeScript's %q differently", name, text, typeScript)
		}
	})
	if seen != len(unionsTypeScript) {
		t.Errorf("visited %d variables, want %d", seen, len(unionsTypeScript))
	}
}

// TestWrittenTypeTextTakesTheDeclaredOrder: an undecided union is listed as its declaration writes it, with the
// checker's quotes; a type the declaration does not write stays as printed.
func TestWrittenTypeTextTakesTheDeclaredOrder(t *testing.T) {
	source := sitefix.Parse("C:/scratch/written.ts", "function f(mode?: 'b' | 'a', row: Row) {}\n", core.ScriptKindTS)
	var parameters []*ast.Node
	source.AsNode().ForEachChild(func(node *ast.Node) bool {
		if ast.IsFunctionDeclaration(node) {
			parameters = node.Parameters()
		}
		return false
	})
	for _, expectation := range []struct {
		printed   string
		parameter int
		want      string
	}{
		{`"a" | "b" | undefined`, 0, `"b" | "a" | undefined`},
		{`"a" | "c"`, 0, `"a" | "c"`},
		{"Cell | Row", 1, "Cell | Row"},
	} {
		if got := writtenTypeText(expectation.printed, parameters[expectation.parameter]); got != expectation.want {
			t.Errorf("writtenTypeText(%q) = %q, want %q", expectation.printed, got, expectation.want)
		}
	}
}

// The JavaScript resolves nothing an imported file imports.
func TestWithoutImportsResolvesNoneOfAFilesModules(t *testing.T) {
	source := sitefix.Parse("C:/scratch/row.ts", "import { Col } from './col';\nexport * from \"./cell\";\nexport type Row = Col;\n", core.ScriptKindTS)
	want := "import { Col } from '?????';\nexport * from \"??????\";\nexport type Row = Col;\n"
	if got := withoutImports(source).Text(); got != want {
		t.Errorf("withoutImports = %q, want %q", got, want)
	}
}
