package checkrun

import (
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func TestPureJSPasswordHashReportsTheLiteralBcryptjsCost(t *testing.T) {
	findings := previewedFindings(t, "password-hash-pure-js", map[string]string{
		"src/save.ts":                        "import { hash } from 'bcryptjs';\nexport async function save(p: string) { return hash(p, 12); }\n",
		"node_modules/bcryptjs/package.json": `{"name":"bcryptjs","types":"index.d.ts"}`,
		"node_modules/bcryptjs/index.d.ts": "export declare function hash(s: string, salt: number | string): Promise<string>;\n" +
			"export declare function compare(s: string, hash: string): Promise<boolean>;",
	})
	if len(findings) != 1 || !strings.Contains(findings[0].Message, "at cost 12 burns") {
		t.Errorf("%+v", findings)
	}
}

func TestEffectListenersAreLeftToTheMissingCleanupRule(t *testing.T) {
	files := map[string]string{
		"package.json": `{"dependencies":{"react":"^18.0.0"}}`,
		"src/a.ts": "import { useEffect } from 'react';\n" +
			"export function A() { useEffect(() => { window.addEventListener('keydown', () => {}); }, []); return null; }\n",
		"node_modules/react/index.d.ts": "export declare function useEffect(effect: () => void | (() => void), deps?: unknown[]): void;",
	}
	if found := previewedFindings(t, "dom-listener-without-cleanup", files); len(found) != 0 {
		t.Errorf("dom listener: %+v", found)
	}
	if found := previewedFindings(t, "react-missing-cleanup", files); len(found) != 1 {
		t.Errorf("missing cleanup: %+v", found)
	}
}

// Without cached walks these inputs double the work at every level, so they never finish.
const exponentialDepth = 60

func aliasChain(source string) string {
	declarations := []string{"const f0 = { status: 'open' };"}
	for index := 1; index <= exponentialDepth; index++ {
		previous := "f" + strconv.Itoa(index-1)
		declarations = append(declarations, "const f"+strconv.Itoa(index)+" = { $and: ["+previous+", "+previous+"] };")
	}
	return "import type { Collection } from 'mongodb';\n" + strings.Join(declarations, "\n") + "\n" + source
}

func TestAliasAndConditionalChainsAreAnalysedInLinearTime(t *testing.T) {
	deepest := "f" + strconv.Itoa(exponentialDepth)
	conditional := "settings"
	for range exponentialDepth {
		conditional = "(flag ? " + conditional + " : {})"
	}
	const orders = "declare const orders: Collection<{ status: string; total: number }>;\n"
	mongodb := "export declare class FindCursor<T> { toArray(): Promise<T[]>; }\n" +
		"export declare class Collection<T> { find(filter?: object): FindCursor<T>; countDocuments(filter?: object): Promise<number>; }"
	cases := []struct{ name, rule, source string }{
		{"repeated alias", "orm-count-materialization", aliasChain(orders +
			"export async function reads() {\n  const rows = (await orders.find(" + deepest + ").toArray()).length;\n}\n")},
		{"cyclic alias graph", "orm-count-materialization", aliasChain("const cyclicHead = { $and: [cyclicTail, " + deepest + "] };\n" +
			"const cyclicTail = { $and: [cyclicHead, " + deepest + "] };\nconst root = { $and: [cyclicHead, cyclicHead] };\n" + orders +
			"export async function reads() {\n  const rows = (await orders.find(root).toArray()).length;\n}\n")},
		{"nested conditionals", "json-stringify-in-loop", "export function run(items: unknown[], settings: object, flag: boolean) {\n" +
			"  const out: string[] = [];\n  for (const item of items) {\n    const value = " + conditional + ";\n" +
			"    out.push(JSON.stringify(value));\n  }\n  return out;\n}\n"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var findings []previewedFinding
			jsretest.FinishesSoon(t, func() {
				findings = previewedFindings(t, test.rule, map[string]string{
					"src/a.ts":                          test.source,
					"node_modules/mongodb/index.d.ts":   mongodb,
					"node_modules/mongodb/package.json": `{"name":"mongodb","types":"index.d.ts"}`,
				})
			})
			if len(findings) != 1 {
				t.Errorf("%+v", findings)
			}
		})
	}
}
