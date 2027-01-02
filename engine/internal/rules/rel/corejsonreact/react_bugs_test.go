package corejsonreact

import (
	"math"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseReactSource(source string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/component.tsx", Path: "/component.tsx"}, source, core.ScriptKindTSX)
}

func TestReactFindingOrderAndPositions(t *testing.T) {
	const source = `"use client";
import { useEffect, useState } from "react";
function Component(rows: any) {
  const [item, setItem] = useState({ count: 0 });
  item.count++;
  setItem(item);
  useEffect(() => setItem({ count: 0 }));
  useEffect(async () => {}, []);
  const label = "🙂" + process.env.PRIVATE_LABEL;
  return rows.map(row => row ? <Item /> : <Item key={row.id} />);
}`
	context := reactTestContext(t, "/component.tsx", source)
	type location struct {
		ruleID       string
		line, column int
	}
	var got []location
	for _, finding := range checkReactBugs(context, "component.tsx", "") {
		got = append(got, location{finding.RuleID(), finding.Line(), finding.Column()})
	}
	// The checks append in dispatch order, even when their locations run backwards.
	want := []location{
		{"next-server-env-in-client", 9, 24},
		{"react-async-effect-callback", 8, 13},
		{"react-effect-sets-state-every-render", 7, 19},
		{"react-state-mutated-in-place", 6, 3},
		{"react-list-missing-key", 10, 32},
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestAsyncInsertionEffectBindings(t *testing.T) {
	const source = `import React, { useInsertionEffect as insert, useState } from "react";
import { useInsertionEffect as unrelated } from "./other";
function Component() {
  const [item, setItem] = useState({});
  insert(async () => {}, []);
  React.useInsertionEffect(async () => {}, []);
  insert(() => { const load = async () => {}; void load(); }, []);
  insert(() => setItem({}));
  unrelated(async () => {}, []);
  function nested(insert: any) { insert(async () => {}, []); }
}`
	context := reactTestContext(t, "/component.tsx", source)
	var lines []int
	for _, finding := range checkReactBugs(context, "component.tsx", "") {
		if finding.RuleID() != "react-async-effect-callback" {
			t.Errorf("unexpected %s at line %d", finding.RuleID(), finding.Line())
		}
		lines = append(lines, finding.Line())
	}
	if want := []int{5, 6}; !slices.Equal(lines, want) {
		t.Errorf("async insertion effects at lines %v, want %v", lines, want)
	}
}

func TestListKeysForIndexedChildren(t *testing.T) {
	const source = `
import { Grid } from './grid';
export function Demo(groups: any, options: any) {
  return <Grid records={groups.map(group => ({
    id: group.id,
    parts: options.map(option => option.hidden ? null : <Icon />),
  }))} />;
}`
	const keyed = "<li key={choice.id}>{entry.parts[index] ?? <Placeholder />}</li>"
	for _, example := range []struct {
		render     string
		contextual bool
	}{
		{keyed, true},
		{"<li>{entry.parts[index]}</li>", false},
		{"<li key={choice.id}>{entry.parts}</li>", false},
		{keyed + "<li>{entry.parts}</li>", false},
		{keyed + "<li>{entry[field]}</li>", false},
		{keyed + "<Other value={entry} />", false},
		{keyed + "<li>{records.flatMap(item => item.parts)}</li>", false},
	} {
		grid := `export function Grid({records}) {
			  return records.map(entry => <ul key={entry.id}>
			    {choices.map((choice, index) => <>` + example.render + `</>)}
			  </ul>);
			}`
		if matches := listKeyContextFlags(t, source, grid); !slices.Equal(matches, []bool{example.contextual}) {
			t.Errorf("for %s got contextual flags %v, want [%v]", example.render, matches, example.contextual)
		}
	}
}

func TestListKeysForWrappedChildren(t *testing.T) {
	const wrapped = "cells.map((cell, index) => <li key={index}>{cell}</li>)"
	for _, example := range []struct {
		render, extra string
		contextual    bool
	}{
		{wrapped, "", true},
		{"cells", "", false},
		{"cells.map(cell => <li>{cell}</li>)", "", false},
		{"cells.map(cell => <li key={id}>{cells}</li>)", "", false},
		{"cells.map(cell => <Other key={id} value={cell} />)", "", false},
		{"cells.map((cell, index, all) => <li key={index}>{cell}{all}</li>)", "", false},
		{"cells.map((cell, ...args) => <li key={args[0]}>{cell}{args[1]}</li>)", "", false},
		{wrapped + "}{cells", "", false},
		{wrapped, "{icons}", false},
		{wrapped, "<Other {...{icons}} />", false},
		{wrapped, "<Other items={icons} />", false},
	} {
		source := `import { Grid } from './grid';
export function Demo(rows: any) {
  const icons = rows.filter(Boolean).map(row => <Icon value={row} />);
  return <>{icons.length > 0 && <Grid cells={icons} />}` + example.extra + `</>;
}`
		grid := `export const Grid = ({cells}: {cells: any[]}) => <ul>{` + example.render + `}</ul>;`
		if matches := listKeyContextFlags(t, source, grid); !slices.Equal(matches, []bool{example.contextual}) {
			t.Errorf("for %s and %s got contextual flags %v, want [%v]", example.render, example.extra, matches, example.contextual)
		}
	}
}

func listKeyContextFlags(t *testing.T, source, grid string) []bool {
	t.Helper()
	const filename = "/demo.tsx"
	files := vfstest.FromMap(map[string]string{
		filename:    source,
		"/grid.tsx": grid,
	}, true)
	options := &core.CompilerOptions{NoLib: core.TSTrue, Jsx: core.JsxEmitReact}
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, []string{filename}, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
		Host:           compiler.NewCompilerHost("/", files, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	job := &rule.Program{TS: program, Checker: typeChecker, Options: options, FS: files}
	t.Cleanup(job.Track())
	context := rule.NewContext(nil, job, program.GetSourceFile(filename), "rel")
	var matches []bool
	for _, finding := range checkReactBugs(context, "demo.tsx", "") {
		if finding.RuleID() == "react-list-missing-key" {
			matches = append(matches, finding.String("contextualReason") != "")
		}
	}
	return matches
}

func TestReactLiteralNumber(t *testing.T) {
	file := parseReactSource("-0; +5; -0x20_0000_0000_0001n; +2n; -(3);")
	statements := file.Statements.Nodes
	if got := literalNumber(statements[0].Expression()); got == nil || !math.Signbit(got.number) || got.number != 0 {
		t.Errorf("lost signed zero: %v", got)
	}
	if got := literalNumber(statements[1].Expression()); got == nil || got.number != 5 {
		t.Errorf("unexpected unary plus: %v", got)
	}
	if got := literalNumber(statements[2].Expression()); got == nil || got.integer.String() != "-9007199254740993" {
		t.Errorf("expected exact negative bigint, got %v", got)
	}
	for _, statement := range statements[3:] {
		if got := literalNumber(statement.Expression()); got != nil {
			t.Errorf("%s should give undefined, got %v", tsx.Text(file, statement), got)
		}
	}
}

func TestReactNumberChanges(t *testing.T) {
	if sameNumber(0, math.Copysign(0, -1)) || !sameNumber(math.NaN(), math.NaN()) {
		t.Error("Object.is must distinguish signed zeros and match NaNs")
	}
	if alternates(nil, 1) || !alternates(&numericLiteral{number: 1}, 3) ||
		alternates(&numericLiteral{number: 1}, 2) || alternates(&numericLiteral{number: -math.MaxFloat64}, math.MaxFloat64) {
		t.Error("only distinct finite alternating values should count")
	}
	file := parseReactSource("'value'; '\u00a0'; 'Infinity'; '0x10';")
	for index, want := range []bool{true, false, true, false} {
		initial := file.Statements.Nodes[index].Expression()
		if settlesOnNonfinite(initial, ast.KindMinusToken, nil) != want || settlesOnNonfinite(initial, ast.KindPlusToken, nil) {
			t.Errorf("unexpected coercion for %q", initial.Text())
		}
	}
}

func TestReactStateShifts(t *testing.T) {
	const filename = "/component.ts"
	const source = `
		declare const state: any;
		check(state + 1, 9007199254740992);
		check(state + 1n, 9007199254740992n);
		check(state + 1, 9007199254740992n);
		check(8n - state, 4n);
		check(8n - state, 3n);
		check(2 - state, 1);
		check(2 - state, 0);
		check(state - 2, "foo");
		check("" + state);
		check(state + "🙂");
	`
	files := vfstest.FromMap(map[string]string{filename: source}, true)
	options := &core.CompilerOptions{NoLib: core.TSTrue}
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, []string{filename}, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
		Host:           compiler.NewCompilerHost("/", files, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	file := program.GetSourceFile(filename)
	calls := file.Statements.Nodes[1:]
	state := tsx.Arguments(calls[0].Expression())[0].AsBinaryExpression().Left
	symbol := typeChecker.GetSymbolAtLocation(state)
	for index, want := range []bool{false, true, false, false, true, false, true, false, false, true} {
		arguments := tsx.Arguments(calls[index].Expression())
		var initial *ast.Node
		if len(arguments) > 1 {
			initial = arguments[1]
		}
		if got := shiftsState(arguments[0], symbol, initial, typeChecker); got != want {
			t.Errorf("%s = %t, want %t", tsx.Text(file, calls[index]), got, want)
		}
	}
}

func TestReactDirectivesAndRuntime(t *testing.T) {
	for _, test := range []struct {
		source, project string
		client, keyless bool
	}{
		{"'use strict'; 'use client';", "solid-js", true, true},
		{"doWork(); 'use client';", "react", false, false},
		{"/** @jsxImportSource react */ 'use client';", "vue", true, false},
		{"/** @jsxImportSource\u00a0@builder.io/qwik */", "react", false, true},
		{"import x from '@vue/runtime';", "react", false, true},
		{"/** @jsxImportSource solid-js */\nconst text = 0;", "react", false, true},
		{"/** @jsxImportSource solid-js */\n/** @jsxImportSource react */", "solid-js", false, false},
		{"const text = '@jsxImportSource solid-js';", "react", false, false},
		{"const text = 0; /* @jsxImportSource solid-js */", "react", false, false},
		{"// @jsxImportSource solid-js\nconst text = 0;", "react", false, false},
		{"import type { Component } from 'solid-js';", "react", false, false},
		{"import { type Component } from 'solid-js';", "react", false, false},
		{"import { type Component, createSignal } from 'solid-js';", "react", false, true},
	} {
		file := parseReactSource(test.source)
		if isClientComponent(file) != test.client || usesKeylessJsx(file, test.project) != test.keyless {
			t.Errorf("unexpected directive or JSX runtime for %s", test.source)
		}
	}
}

func TestReactReturnedRoots(t *testing.T) {
	file := parseReactSource(`() => {
        function nested() { return <Ignored /> }
        if (ok) return ready && <A key={id} />;
        return test ? <><B /></> : <C {...props}></C>;
    }`)
	roots := returnedFrom(file.Statements.Nodes[0].Expression())
	if len(roots) != 3 {
		t.Fatalf("got %d roots, want 3", len(roots))
	}
	for index, want := range []string{"<A key={id} />", "<><B /></>", "<C {...props}></C>"} {
		if tsx.Text(file, roots[index]) != want || hasKeyOrSpread(roots[index], nil) != (index != 1) {
			t.Errorf("unexpected root or attributes at position %d", index)
		}
	}
}

func TestReactServerBranchGuards(t *testing.T) {
	file := parseReactSource("isServer ? a : b; !ctx.isServer || c; (isServer as boolean) && d; import.meta.env.SSR && e;")
	statements := file.Statements.Nodes
	conditional := statements[0].Expression().AsConditionalExpression()
	if !isGuardedForServer(conditional.WhenTrue, nil) || isGuardedForServer(conditional.WhenFalse, nil) {
		t.Error("ternary server branch reversed")
	}
	for index, want := range []bool{true, false, true} {
		expression := statements[index+1].Expression()
		if isGuardedForServer(expression.AsBinaryExpression().Right, nil) != want {
			t.Errorf("unexpected guard for %s", tsx.Text(file, expression))
		}
	}
}

func TestEnvironmentReadOrderAndGuards(t *testing.T) {
	const filename = "/component.ts"
	const source = `
		const { ONE: alias, [computed]: other, '': empty, ...rest } = process.env
		process.env.TWO = 'assigned'
		process.env['THREE']
		process.env[computed]
		if (typeof window === 'undefined') process.env.SERVER
		else process.env.CLIENT
		function shadow(process: any) { return process.env.LOCAL }
		function check(window: any) { if (typeof window === 'undefined') return process.env.SHADOWED }
	`
	files := vfstest.FromMap(map[string]string{filename: source}, true)
	options := &core.CompilerOptions{NoLib: core.TSTrue}
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, []string{filename}, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
		Host:           compiler.NewCompilerHost("/", files, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	var names []string
	relmisc.WalkNodes(program.GetSourceFile(filename).AsNode(), func(node *ast.Node) bool {
		for _, read := range environmentReadsIn(node, typeChecker) {
			if isGuardedForServer(read.at, typeChecker) {
				continue
			}
			name := "<computed>"
			if read.name != nil {
				name = *read.name
			}
			names = append(names, name)
		}
		return false
	}, nil)
	want := []string{"ONE", "<computed>", "", "THREE", "<computed>", "CLIENT", "SHADOWED"}
	if !slices.Equal(names, want) {
		t.Errorf("client reads = %q, want %q", names, want)
	}
}

// The direct calls here read manifests and Next config files outside the TypeScript program, including a nested
// package.
func TestNextClientEnvironmentInProject(t *testing.T) {
	const client = "src/client.ts"
	const nested = "nested/src/client.ts"
	const reads = `'use client';
const available = process.env.apiUrl;
const missing = process.env.missing;
const maybe = process.env.maybe;
const secret = process.env.apiSecret;
const indirectSecret = process.env.looksPublic;
const reserved = process.env.NODE_REDIRECT;
const bracket = process.env['apiUrl'];
const { apiUrl } = process.env;`
	const endpoint = `'use client';
const endpoint = process.env.apiUrl;`
	const configured = `module.exports = { env: {
  apiUrl: '', maybe: process.env.MAYBE, apiSecret: 'placeholder',
  looksPublic: process.env.PRIVATE_KEY || '', NODE_REDIRECT: '/',
} };`
	const wrapped = `import createNextIntlPlugin from 'next-intl/plugin';
const withIntl = createNextIntlPlugin();
const apiUrl = process.env.API_URL || '';
export default withIntl({ env: { apiUrl } });`
	for _, test := range []struct {
		name, file, source, configFile, config string
		lines                                  []int
	}{
		{"published dot read", client, reads, "next.config.js", configured, []int{3, 4, 5, 6, 7, 8, 9}},
		{"nested package", nested, reads, "next.config.js", configured, []int{2, 3, 4, 5, 6, 7, 8, 9}},
		{"undefined", client, reads, "next.config.js", "module.exports = { env: { apiUrl: undefined } };", []int{2, 3, 4, 5, 6, 7, 8, 9}},
		{"next-intl", client, endpoint, "next.config.ts", wrapped, nil},
		{"custom wrapper", client, endpoint, "next.config.ts", "import custom from './custom.js'; export default custom({ env: { apiUrl: '' } });", []int{2}},
		{"config binding", client, endpoint, "next.config.ts", "const config = { env: { apiUrl: '' } }; export default config;", nil},
		{"unknown spread", client, endpoint, "next.config.ts", "export default { env: { apiUrl: '', ...unknown } };", []int{2}},
	} {
		t.Run(test.name, func(t *testing.T) {
			const root = "/project/"
			context := reactProjectContext(t, root+test.file, map[string]string{
				root + "package.json":        "{}",
				root + "nested/package.json": "{}",
				root + test.file:             test.source,
				root + test.configFile:       test.config,
			})
			var lines []int
			for _, finding := range checkReactBugs(context, test.file, "") {
				if finding.RuleID() != "next-server-env-in-client" || finding.File() != test.file {
					t.Fatalf("unexpected %s in %s", finding.RuleID(), finding.File())
				}
				lines = append(lines, finding.Line())
			}
			if !slices.Equal(lines, test.lines) {
				t.Errorf("reported lines %v, want %v", lines, test.lines)
			}
		})
	}
}

func reactRuleIDs(t *testing.T, source string) []string {
	t.Helper()
	context := reactTestContext(t, "/component.tsx", source)
	var ids []string
	for _, finding := range checkReactBugs(context, "component.tsx", "") {
		ids = append(ids, finding.RuleID())
	}
	return ids
}

func TestReactDestructuredHooks(t *testing.T) {
	const component = `
export function View() {
  const [item, setItem] = useState({ count: 0 });
  useEffect(() => { setItem({ count: 1 }); });
  function add() { item.count++; setItem(item); }
  return null;
}`
	both := []string{"react-effect-sets-state-every-render", "react-state-mutated-in-place"}
	for _, test := range []struct {
		name, hooks string
		want        []string
	}{
		{"namespace", "import * as React from 'react';\nconst { useEffect, useState } = React;", both},
		{"default", "import React from 'react';\nconst { useEffect, useState } = React;", both},
		{"renamed", "import * as React from 'react';\nconst { useEffect: useEffect, 'useState': useState } = React;", both},
		{"let", "import * as React from 'react';\nlet { useEffect, useState } = React;", nil},
		{"non-React module", "import * as Hooks from './hooks';\nconst { useEffect, useState } = Hooks;", nil},
		{"local functions", "function useEffect(run: () => void) {}\nfunction useState(value: any): any { return [value, run]; }", nil},
		{"shadowed namespace", "import * as React from 'react';\ndeclare const fake: any;\nnamespace Inner { const React = fake; }\nconst { useEffect, useState } = fake;", nil},
	} {
		got := reactRuleIDs(t, test.hooks+component)
		slices.Sort(got)
		if !slices.Equal(got, test.want) {
			t.Errorf("%s: got %v, want %v", test.name, got, test.want)
		}
	}
	shadowed := "import * as React from 'react';\nconst { useEffect, useState } = React;\ndeclare const fake: any;\n" +
		"function Outer() { const React = fake; const { useEffect, useState } = React;" + component + "}"
	if got := reactRuleIDs(t, shadowed); got != nil {
		t.Errorf("shadowed hooks: got %v", got)
	}
}

func TestReactUpdaterReturningAssertedValue(t *testing.T) {
	const imports = "import { useEffect, useState } from 'react';\n"
	for _, test := range []struct {
		updater string
		reports bool
	}{
		{"previous => [...previous, 1] as number[]", true},
		{"previous => [...previous, 1] satisfies number[]", true},
		{"previous => { return [...previous, 1]!; }", true},
		{"previous => previous as number[]", false},
		{"previous => { return previous!; }", false},
	} {
		source := imports + "export function View() { const [, setItems] = useState<number[]>([]); useEffect(() => { setItems(" +
			test.updater + "); }); return null; }"
		if got := len(reactRuleIDs(t, source)) == 1; got != test.reports {
			t.Errorf("%s: reported %v, want %v", test.updater, got, test.reports)
		}
	}
}
