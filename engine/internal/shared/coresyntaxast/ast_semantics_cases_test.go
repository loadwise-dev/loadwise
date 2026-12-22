package coresyntaxast_test

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Cases of test/shared/analysis/ast-semantics.test.ts.

type fixture struct {
	*testprogram.Project
	file *ast.SourceFile
}

func load(t *testing.T, source string, extras ...map[string]string) fixture {
	t.Helper()
	files := map[string]string{
		"main.ts":                        source,
		"node_modules/pg/index.d.ts":     "export declare class Pool {}\nexport declare class Client {}\n",
		"node_modules/openai/index.d.ts": "export default class OpenAI {}\n",
	}
	for _, extra := range extras {
		for name, text := range extra {
			files[name] = text
		}
	}
	project := testprogram.New(t, files)
	return fixture{project, project.File(t, "main.ts")}
}

func (f fixture) all(accept func(*ast.Node) bool) []*ast.Node {
	found := []*ast.Node{}
	tsx.ForEachDescendant(f.file.AsNode(), func(node *ast.Node) {
		if accept(node) {
			found = append(found, node)
		}
	})
	return found
}

func (f fixture) identifiers(name string) []*ast.Node {
	return f.all(func(node *ast.Node) bool { return ast.IsIdentifier(node) && node.Text() == name })
}

func (f fixture) last(t *testing.T, name string) *ast.Node {
	t.Helper()
	found := f.identifiers(name)
	if len(found) == 0 {
		t.Fatalf("the fixture should use %s", name)
	}
	return found[len(found)-1]
}

// value is the initializer of `const value = ...`, the fixture's expression under test.
func (f fixture) value(t *testing.T) *ast.Node {
	return f.last(t, "value").Parent.Initializer()
}

func TestResolveImportedBindingFollowsImportsAndConstAliases(t *testing.T) {
	for _, test := range []struct{ source, name, binding string }{
		{"import { Pool as PgPool } from 'pg';\nexport const pool = new PgPool();", "PgPool", "pg Pool"},
		{"import { test as nodeTest } from 'node:test';\nnodeTest('runs', () => {});", "nodeTest", "test test"},
		{"import { default as OpenAI } from 'openai';\nexport const client = new OpenAI();", "OpenAI", "openai default"},
		{"import OpenAI from 'openai';\nexport const client = new OpenAI();", "OpenAI", "openai default"},
		{"import * as pg from 'pg';\nexport const pool = new pg.Pool();", "pg", "pg *"},
		{"import pg = require('pg');\nexport const pool = new pg.Pool();", "pg", "pg *"},
		{"const { Pool } = require('pg');\nexport const pool = new Pool();", "Pool", "pg Pool"},
		{"const pg = require('pg');\nexport const pool = new pg.Pool();", "pg", "pg *"},
		{"const pg = require('pg');\nconst Pool = pg.Pool;\nexport const pool = new Pool();", "Pool", "pg Pool"},
		{"const Pool = require('pg').Pool;\nexport const pool = new Pool();", "Pool", "pg Pool"},
		{"using pg = require('pg');\nexport const db = pg;", "pg", "pg *"},
		{"await using pg = require('pg');\nexport const db = pg;", "pg", "pg *"},
		{"import { Pool } from 'pg';\nconst P = Pool;\nconst Q = (P);\nexport const pool = new Q();", "Q", "pg Pool"},
		{"import * as pg from 'pg';\nconst { Pool } = pg;\nexport const pool = new Pool();", "Pool", "pg Pool"},
		{"import * as pg from 'pg';\nconst { Pool: Connections } = pg;\nexport const pool = new Connections();", "Connections", "pg Pool"},
		{"import * as pg from 'pg';\nconst P = pg['Pool'];\nexport const pool = new P();", "P", "pg Pool"},
		{"import * as pg from 'pg';\nconst db = pg;\nconst { Pool } = db;\nexport const pool = new Pool();", "Pool", "pg Pool"},
		{"class Pool {}\nexport const pool = new Pool();", "Pool", ""},
		{"import { Pool } from 'pg';\nlet P = Pool;\nexport const pool = new P();", "P", ""},
		{"let pg = require('pg');\npg = {};\nexport const db = pg;", "pg", ""},
		{"let { Pool } = require('pg');\nPool = class {};\nexport const pool = new Pool();", "Pool", ""},
		{"const { ...rest } = require('pg');\nexport const db = rest;", "rest", ""},
		{"const { Pool = LocalPool } = require('pg');\nexport const pool = new Pool();", "Pool", ""},
		{"const pg = await require('pg');\nexport const db = pg;", "pg", ""},
		{"function require(name: string) { return {}; }\nconst pg = require('pg');\nexport const db = pg;", "pg", ""},
		{"export function outer(require: (name: string) => any) { const Pool = require('pg').Pool; return Pool; }", "Pool", ""},
		{"// @ts-nocheck\nconst a = b;\nconst b = a;\nexport const value = a;", "a", ""},
		{"// @ts-nocheck\nconst c = c;\nexport const value = c;", "c", ""},
		{"import * as pg from 'pg';\nconst key = 'Pool';\nconst P = pg[key];\nexport const pool = new P();", "P", ""},
	} {
		f := load(t, test.source)
		got := ""
		if binding := coresyntaxast.ResolveImportedBinding(f.last(t, test.name), f.Checker, nil); binding != nil {
			got = binding.Module + " " + *binding.Exported
		}
		if got != test.binding {
			t.Errorf("%s: %q, want %q", test.source, got, test.binding)
		}
	}
}

func TestUnshadowedGlobalsRejectShadowedNames(t *testing.T) {
	number := map[string]string{"number.ts": "export default function Number(value: string) { return value; }\n"}
	for _, test := range []struct {
		source, name string
		global       bool
	}{
		{"process.exitCode = 1;", "process", true},
		{"const process = { exitCode: 0 };\nprocess.exitCode = 1;", "process", false},
		{"export const value = undefined;", "undefined", true},
		{"const undefined = [];\nexport const value = undefined;", "undefined", false},
		{"export const value = window.location;", "window", true},
		{"export function read(window: { location: string }) {\n  return window.location;\n}", "window", false},
		{"export const value = Number('1');", "Number", true},
		{"import Number from './number.js';\nexport const value = Number('1');", "Number", false},
		{"export const value = { undefined };", "undefined", true},
		{"const undefined = 1;\nexport const value = { undefined };", "undefined", false},
		{"try {\n  run();\n} catch (process) {\n  process.exit(1);\n}\ndeclare function run(): void;", "process", false},
	} {
		f := load(t, test.source, number)
		if got := coresyntaxast.IsUnshadowedGlobal(f.last(t, test.name), test.name, f.Checker); got != test.global {
			t.Errorf("%s: %v", test.source, got)
		}
	}
	f := load(t, "export const value = process;")
	if coresyntaxast.IsUnshadowedGlobal(f.last(t, "process"), "window", f.Checker) {
		t.Error("another name is not the global")
	}
	reused := load(t, strings.Join([]string{"try {", "  run();", "} catch (process) {", "  report(process);", "}",
		"process.exitCode = 1;", "declare const state: any;", "state.exitCode = 1;", "state.process.exitCode = 1;",
		"declare function run(): void;", "declare function report(error: unknown): void;"}, "\n"))
	uses := []bool{}
	for _, use := range reused.identifiers("process") {
		uses = append(uses, coresyntaxast.IsUnshadowedGlobal(use, "process", reused.Checker))
	}
	if !slices.Equal(uses, []bool{false, false, true, false}) {
		t.Errorf("uses %v", uses)
	}
	writes := reused.all(func(node *ast.Node) bool {
		name, ok := coresyntaxast.StaticMemberName(node)
		return ok && name == "exitCode"
	})
	fromProcess := 0
	for _, write := range writes {
		if ast.IsPropertyAccessExpression(write) &&
			coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(write.Expression()), "process", reused.Checker) {
			fromProcess++
		}
	}
	if len(writes) != 3 || fromProcess != 1 {
		t.Errorf("%d writes, %d of process", len(writes), fromProcess)
	}
}

// walkedReferences is every identifier under the scope, in source order, with the same symbol.
func walkedReferences(f fixture, identifier, scope *ast.Node) []*ast.Node {
	symbol := f.Checker.GetSymbolAtLocation(identifier)
	return f.all(func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) || node == identifier || node.Text() != identifier.Text() ||
			node.Pos() < scope.Pos() || node.End() > scope.End() {
			return false
		}
		if ast.IsShorthandPropertyAssignment(node.Parent) {
			return f.Checker.GetShorthandAssignmentValueSymbol(node.Parent) == symbol
		}
		return f.Checker.GetSymbolAtLocation(node) == symbol
	})
}

func TestReferencesOfMatchesAWalkThroughShadowingAndShorthands(t *testing.T) {
	f := load(t, strings.Join([]string{"const value = 1;", "const holder = { value };", "function outer(value: number) {",
		"  const inner = () => ({ value, next: value + 1 });", "  return { value, inner };", "}",
		"export const total = value + holder.value + outer(value).value;"}, "\n"))
	values := f.identifiers("value")
	if got := coresyntaxast.ReferencesOf(values[0], f.file.AsNode(), f.Checker); len(got) != 3 {
		t.Errorf("%d references of the module value", len(got))
	}
	for _, scope := range []*ast.Node{f.file.AsNode(), f.all(ast.IsFunctionDeclaration)[0], f.all(ast.IsArrowFunction)[0]} {
		for _, identifier := range values {
			got := coresyntaxast.ReferencesOf(identifier, scope, f.Checker)
			if want := walkedReferences(f, identifier, scope); !slices.Equal(got, want) {
				t.Errorf("%d in %d: %d references, walked %d", identifier.Pos(), scope.Pos(), len(got), len(want))
			}
		}
	}
}

func TestReferencesOfDefaultsExportsAndUnresolvedNames(t *testing.T) {
	f := load(t, "const opts = {}; let key; ({ key = opts } = input); export { opts }; missing(); missing();")
	opts := f.identifiers("opts")
	if got := coresyntaxast.ReferencesOf(opts[0], f.file.AsNode(), f.Checker); !slices.Equal(got, opts[1:]) {
		t.Errorf("%d references", len(got))
	}
	if got := coresyntaxast.ReferencesOf(f.identifiers("missing")[0], f.file.AsNode(), f.Checker); len(got) != 0 {
		t.Errorf("%d references of an unresolved name", len(got))
	}
}

func TestSeparatelyExportedConstIsNotAStablePrivateValue(t *testing.T) {
	f := load(t, "const opts = {}; inspect(opts); export { opts };")
	if got := maintanalysis.StableConstValue(f.identifiers("opts")[1], f.Checker, nil); got != nil {
		t.Errorf("%v", got.Kind)
	}
}

func TestUnwrapExpressionStripsWrappersButKeepsAwait(t *testing.T) {
	for _, source := range []string{
		"declare const x: unknown;\nexport const value = (x);",
		"declare const x: unknown;\nexport const value = ((x as string));",
		"declare const x: unknown;\nexport const value = x satisfies unknown;",
		"declare const x: string | null;\nexport const value = x!;",
		"declare const x: unknown;\nexport const value = <string>x;",
		"declare const x: unknown;\nexport const value = (<string>(x as unknown)!) satisfies string;",
	} {
		unwrapped := sharedmisc.UnwrapExpression(load(t, source).value(t))
		if !ast.IsIdentifier(unwrapped) || unwrapped.Text() != "x" {
			t.Errorf("%s: %v", source, unwrapped.Kind)
		}
	}
	awaited := load(t, "declare const x: Promise<number>;\nexport const value = (await x);")
	if !ast.IsAwaitExpression(sharedmisc.UnwrapExpression(awaited.value(t))) {
		t.Error("await is kept")
	}
}

func TestStaticNamesOfKeysAndMembers(t *testing.T) {
	f := load(t, strings.Join([]string{"declare const key: string;", "export const value = {", "  plain: 1,",
		"  'connectionTimeoutMillis': 2,", "  ['only']: 3,", "  [`template`]: 4,", "  1_000: 5,", "  0x10: 6,",
		"  1e3: 7,", "  [42]: 8,", "  [-0]: 8,", "  [-0x10]: 8,", "  [0x20n]: 8,", "  [-0b10n]: 8,",
		"  [('wrapped')]: 9,", "  [key]: 10,", "};", "export class Holder {", "  #secret = 1;", "}"}, "\n"))
	names := []string{}
	add := func(name string, ok bool) {
		if !ok {
			name = "-"
		}
		names = append(names, name)
	}
	for _, property := range f.value(t).Properties() {
		add(coresyntaxast.StaticPropertyName(property.Name(), nil))
	}
	add(coresyntaxast.StaticPropertyName(f.all(ast.IsClassDeclaration)[0].Members()[0].Name(), nil))
	add(coresyntaxast.StaticPropertyName(nil, nil))
	want := []string{"plain", "connectionTimeoutMillis", "only", "template", "1000", "16", "1000", "42", "0", "-16", "32",
		"-2", "wrapped", "-", "-", "-"}
	if !slices.Equal(names, want) {
		t.Errorf("property names %q", names)
	}

	members := load(t, strings.Join([]string{"declare const location: { hash: string };", "declare const it: { only(): void };",
		"declare const list: string[];", "declare const key: string;", "declare const record: Record<string, string>;",
		"export const value = [location['hash'], location.hash, it['only'], record[`x`], list[0], record[('p')], record[key], location];",
		"export class Holder {", "  #secret = 1;", "  read() {", "    return this.#secret;", "  }", "}"}, "\n"))
	names = []string{}
	for _, element := range members.value(t).Elements() {
		add(coresyntaxast.StaticMemberName(element))
	}
	accesses := members.all(ast.IsPropertyAccessExpression)
	add(coresyntaxast.StaticMemberName(accesses[len(accesses)-1]))
	if want := []string{"hash", "hash", "only", "x", "0", "p", "-", "-", "-"}; !slices.Equal(names, want) {
		t.Errorf("member names %q", names)
	}
}

func executedCalls(t *testing.T, source []string) []string {
	t.Helper()
	f := load(t, strings.Join(source, "\n"))
	calls := []string{}
	coresyntaxast.ForEachExecutedNode(f.last(t, "outer").Parent, func(node *ast.Node) {
		if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) {
			calls = append(calls, node.Expression().Text())
		}
	})
	return calls
}

func TestExecutedNodesOfAFunctionBody(t *testing.T) {
	for _, test := range []struct {
		name   string
		source []string
		calls  string
	}{
		{"eager class expressions and IIFEs", []string{
			"declare function call(name: string): void;",
			"declare function mixin(base: new () => object): new () => object;",
			"class Base {}",
			"export function outer() {",
			"  before();",
			"  function nested() { insideDeclaration(); }",
			"  const arrow = () => insideArrow();",
			"  const expression = function () { insideExpression(); };",
			"  (function () { insideIife(); })();",
			"  (() => insideArrowIife())();",
			"  ((async () => { await insideAsyncIife(); }))();",
			"  (function* (parameter = insideGeneratorDefault()) { insideGenerator(); })();",
			"  (async function* () { insideAsyncGenerator(); })();",
			"  class Local extends mixin(Base) {",
			"    [fieldName()] = insideField();",
			"    accessor instance = insideAccessor();",
			"    static field = insideStaticField();",
			"    static accessor eager = insideStaticAccessor();",
			"    static { insideStatic(); }",
			"    constructor() { super(); insideConstructor(); }",
			"    [methodName()](parameter = insideDefault()) { insideMethod(); }",
			"  }",
			"  const object = { [objectMethodName()]() { insideObjectMethod(); }, get value() { return insideGetter(); } };",
			"  after();",
			"}",
		}, "before insideIife insideArrowIife insideAsyncIife insideGeneratorDefault mixin fieldName insideStaticField " +
			"insideStaticAccessor insideStatic methodName objectMethodName after"},
		{"an unawaited async IIFE stops at its first suspension", []string{
			"export async function outer() {",
			"  (async () => { before(); await operand(); after(); (() => nested())(); })();",
			"  (async () => { assigned(await argument()); })();",
			"  (async () => { for await (const item of iterable()) each(item); })();",
			"  (async () => { if (flag) { await taken(); skipped(); } else { other(); await later(); skipped(); } skipped(); })();",
			"  await (async () => { await first(); awaited(); })();",
			"  (async () => { await (async () => { await inner(); detached(); })(); })();",
			"  (async () => { const later = async () => { await uncalled(); }; stillImmediate(); })();",
			"  last();",
			"}",
		}, "before operand argument iterable taken other later first awaited inner stillImmediate last"},
		{"legacy parameter decorators", []string{
			"export function outer() {",
			"  class Local { method(@decorate() parameter = insideDefault()) { insideMethod(); } }",
			"}",
		}, "decorate"},
		{"wrapped IIFEs and constructed expressions", []string{
			"export function outer() {",
			"  ((() => wrapped()) as () => void)();",
			"  ((function () { asserted(); })!)();",
			"  ((() => satisfied()) satisfies () => void)();",
			"  new (function () { functionConstructor(); });",
			"  new (class {",
			"    field = instanceField();",
			"    accessor value = instanceAccessor();",
			"    constructor() { classConstructor(); }",
			"    method() { deferredMethod(); }",
			"  })();",
			"}",
		}, "wrapped asserted satisfied functionConstructor instanceField instanceAccessor classConstructor"},
		{"defaults of supplied arguments", []string{
			"export function outer() {",
			"  ((parameter = skipped()) => eagerBody())(0);",
			"  ((parameter = suppliedUndefined()) => {})((void 0));",
			"  ((parameter = unknownArgument()) => {})(candidate);",
			"  ((first = spreadFirst(), second = spreadSecond()) => {})(...values, 0);",
			"  (({ field = nestedDefault() } = skippedObject()) => {})({});",
			"}",
		}, "eagerBody suppliedUndefined unknownArgument spreadFirst spreadSecond nestedDefault"},
	} {
		if got := executedCalls(t, test.source); !slices.Equal(got, strings.Fields(test.calls)) {
			t.Errorf("%s: %q", test.name, got)
		}
	}
}

func TestExecutedNodesEnterTheRootButNotNestedFunctions(t *testing.T) {
	f := load(t, strings.Join([]string{"export const run = (parameter = rootDefault()) => {", "  first();",
		"  const later = () => second();", "  return later;", "};", "declare function first(): void;",
		"declare function second(): void;"}, "\n"))
	visited := []string{}
	coresyntaxast.ForEachExecutedNode(f.last(t, "run").Parent.Initializer(), func(node *ast.Node) {
		if ast.IsArrowFunction(node) {
			visited = append(visited, "arrow")
		}
		if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) {
			visited = append(visited, node.Expression().Text())
		}
	})
	if !slices.Equal(visited, []string{"arrow", "rootDefault", "first", "arrow"}) {
		t.Errorf("%q", visited)
	}
}

func TestExecutedNodesOfADeepOperatorChain(t *testing.T) {
	// The Go parser does not analyze a file nested more than 3000 levels deep, so the chain stays below that.
	terms := make([]string, 2_900)
	for index := range terms {
		terms[index] = strconv.Itoa(index)
	}
	f := load(t, "export const value = "+strings.Join(terms, " + ")+";")
	literals := 0
	coresyntaxast.ForEachExecutedNode(f.file.AsNode(), func(node *ast.Node) {
		if ast.IsNumericLiteral(node) {
			literals++
		}
	})
	if literals != len(terms) {
		t.Errorf("%d literals", literals)
	}
}

func TestStaticTruthOfValuesInAProgram(t *testing.T) {
	falsy := []string{"0", "0x0", "0.0", "0n", "-0n", "-0", "+0", "NaN", "undefined", "void 0", "void call()", "false",
		"''", "``", "null", "(0 as number)", "undefined!"}
	notFalsy := []string{"1", "'0'", "1n", "-1n", "true", "`${0}`", "call()"}
	for expected, expressions := range map[bool][]string{true: falsy, false: notFalsy} {
		for _, expression := range expressions {
			f := load(t, "declare function call(): unknown;\nexport const value = "+expression+";")
			if got := coresyntaxast.StaticFalsy(f.value(t), f.Checker); got != expected {
				t.Errorf("%s: falsy %v", expression, got)
			}
		}
	}
	for _, name := range []string{"undefined", "NaN"} {
		f := load(t, "const "+name+" = 1;\nexport const value = "+name+";")
		if coresyntaxast.StaticFalsy(f.value(t), f.Checker) {
			t.Errorf("a shadowed %s is falsy", name)
		}
	}
	for expression, truthy := range map[string]bool{"+0n": false, "+(1n)": false, "+1": true, "-1n": true} {
		f := load(t, "export const value = "+expression+";")
		if coresyntaxast.StaticTruthy(f.value(t), f.Checker) != truthy || !truthy && coresyntaxast.StaticFalsy(f.value(t), f.Checker) {
			t.Errorf("%s: truthy %v", expression, !truthy)
		}
	}
}

// settings answers whether the key is effectively set, and which write decides: "-" none, "unknown", "number" or
// "other".
func settings(t *testing.T, source, key string) (string, string) {
	t.Helper()
	f := load(t, "declare const base: object;\ndeclare const dynamic: string;\n"+source)
	object := sharedmisc.UnwrapExpression(f.value(t))
	property, unknown := coresyntaxast.EffectiveProperty(object, key, nil, 0)
	deciding := "-"
	switch {
	case unknown:
		deciding = "unknown"
	case property == nil:
	case ast.IsPropertyAssignment(property) && ast.IsNumericLiteral(sharedmisc.UnwrapExpression(property.Initializer())):
		deciding = "number"
	default:
		deciding = "other"
	}
	set, known := coresyntaxast.IsEffectivelySet(object, key, f.Checker)
	if !known {
		return "unknown", deciding
	}
	return strconv.FormatBool(set), deciding
}

func TestTheLastWriteDecidesWhetherAKeyIsSet(t *testing.T) {
	for _, test := range []struct{ source, key, set, deciding string }{
		{"{ timeout: 5000 }", "timeout", "true", "number"},
		{"{ timeout: 0 }", "timeout", "false", "number"},
		{"{ timeout: undefined }", "timeout", "false", "other"},
		{"{ timeout: void 0 }", "timeout", "false", "other"},
		{"{ 'timeout': 1_000 }", "timeout", "true", "number"},
		{"{ ['timeout']: 1 }", "timeout", "true", "number"},
		{"{ max: 1 }", "timeout", "false", "-"},
		{"{ timeout: 5000, timeout: 0 }", "timeout", "false", "number"},
		{"{ timeout: 0, timeout: 5000 }", "timeout", "true", "number"},
		{"{ ...base, timeout: 0 }", "timeout", "false", "number"},
		{"{ timeout: 0, ...base }", "timeout", "unknown", "unknown"},
		{"{ timeout: 5000, ...{ timeout: undefined } }", "timeout", "false", "other"},
		{"{ timeout: 0, ...({ timeout: 5000 }) }", "timeout", "true", "number"},
		{"{ timeout: 5000, ...{ max: 1 } }", "timeout", "true", "number"},
		{"{ timeout: 0, [dynamic]: 1 }", "timeout", "unknown", "unknown"},
		{"{ [dynamic]: 1, timeout: 0 }", "timeout", "false", "number"},
		{"{ timeout }", "timeout", "true", "other"},
		{"{ timeout() { return 0; } }", "timeout", "true", "other"},
		{"{ set timeout(milliseconds: number) {} }", "timeout", "false", "other"},
		{"{ get timeout() { return 0; } }", "timeout", "false", "other"},
		{"{ get timeout() {} }", "timeout", "false", "other"},
		{"{ get timeout() { return dynamic; } }", "timeout", "true", "other"},
		{"{ get timeout() { return 1; }, set timeout(milliseconds: number) {} }", "timeout", "true", "other"},
		{"{ timeout: 1, set timeout(milliseconds: number) {} }", "timeout", "false", "other"},
		{"{ ...{ get timeout() { return 1; } }, set timeout(milliseconds: number) {} }", "timeout", "false", "other"},
		{"{ timeout: 1, ...{ timeout: 5000, timeout: 0 } }", "timeout", "false", "number"},
		{"{ timeout: 0, ...{ ...{ timeout: 5000 }, max: 1 } }", "timeout", "true", "number"},
		{"{ timeout: 5000, ...{ timeout: 0, ...base } }", "timeout", "unknown", "unknown"},
		{"{ '__proto__': {} }", "__proto__", "false", "-"},
		{"{ ...{ __proto__: {} } }", "__proto__", "false", "-"},
		{"{ ...{ ['__proto__']: 1 }, __proto__: null }", "__proto__", "true", "number"},
		{"{ __proto__ }", "__proto__", "true", "other"},
		{"{ __proto__() {} }", "__proto__", "true", "other"},
	} {
		declarations := ""
		if test.source == "{ timeout }" {
			declarations = "const timeout = 0;\n"
		}
		if test.source == "{ __proto__ }" {
			declarations = "const __proto__ = 1;\n"
		}
		set, deciding := settings(t, declarations+"export const value = "+test.source+";", test.key)
		if set != test.set || deciding != test.deciding {
			t.Errorf("%s: set %s by %s", test.source, set, deciding)
		}
	}
	if set, deciding := settings(t, "export const value = { undefined };", "undefined"); set != "false" || deciding != "other" {
		t.Errorf("global undefined shorthand: %s %s", set, deciding)
	}
	shadowed := "const undefined = 1;\nexport const value = { undefined };"
	if set, deciding := settings(t, shadowed, "undefined"); set != "true" || deciding != "other" {
		t.Errorf("shadowed undefined shorthand: %s %s", set, deciding)
	}
}

func TestAccessorsAndIteratorsFollowAPrototypeLiteral(t *testing.T) {
	for _, test := range []struct {
		source string
		want   []bool
	}{
		{"{ get timeout() { return 1; } }", []bool{true, false, false}},
		{"{ set timeout(milliseconds: number) {} }", []bool{false, true, false}},
		{"{ __proto__: { get timeout() { return 1; } } }", []bool{true, false, false}},
		{"{ __proto__: { set timeout(milliseconds: number) {} } }", []bool{false, true, false}},
		{"{ __proto__: { [Symbol.iterator]() { return [][Symbol.iterator](); } } }", []bool{false, false, true}},
		{"{ ['__proto__']: { get timeout() { return 1; } } }", []bool{false, false, false}},
		{"{ __proto__: null }", []bool{false, false, false}},
	} {
		f := load(t, "export const value = "+test.source+";")
		object := sharedmisc.UnwrapExpression(f.value(t))
		got := []bool{coresyntaxast.DeclaresGetter(object, nil), coresyntaxast.DeclaresSetter(object, nil),
			coresyntaxast.DeclaresIterator(object, f.Checker)}
		if !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: %v", test.source, got)
		}
	}
}
