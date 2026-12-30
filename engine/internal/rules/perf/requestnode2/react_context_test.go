package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestReactContextUsesEffectiveValue(t *testing.T) {
	const source = `
	import { createContext as makeContext, useMemo as memoize, useState as state } from 'react';
	import * as React from 'react';
	import { createContext } from './local';
	const Local = createContext();
	const Theme = React.createContext(null);
	const Color = makeContext(null);
	const moduleElement = <Theme.Provider value={{ module: true }} />;
	function App(stable, props) {
		const createContext = () => ({});
		const Fake = createContext();
		const factory = { createContext() { return {}; } };
		const Custom = factory.createContext();
		const useMemo = (render, deps) => render();
		const useState = (render) => render();
		const value = stable;
		return <>
			<Theme.Provider value={{ overwritten: true }} {...{ value: stable }}/>
			<Theme.Provider value={{ duplicate: true }} value={stable}/>
			<Theme.Provider value={stable} value={[real]}/>
			<Theme.Provider value={{ kept: true }} {...{ alt: true }}/>
			<Theme.Provider {...props} value={{ last: true }}/>
			<Theme.Provider value={{ uncertain: true }} {...props}/>
			<Theme.Provider value={{ ignored: true }} {...{ value }}/>
			<Theme.Provider value={{ replaced: true }} {...{ ...{ ['value']: stable } }}/>
			<Theme.Provider {...{ value: { fresh: true } }}/>
			<Color value={{ aliased: true }}/>
			<Fake.Provider value={{ local: true }}/>
			<Custom.Provider value={{ custom: true }}/>
			<Local.Provider value={{ imported: true }}/>
			{memoize(() => <Theme.Provider value={{ cached: true }}/>, [])}
			{React.useMemo(() => <Theme.Provider value={{ unbound: true }}/>)}
			{useMemo(() => <Theme.Provider value={{ localMemo: true }}/>, [])}
			{React.useMemo(() => <Theme.Provider value={{ dynamic: true }}/>, [props])}
			{React.useMemo(() => () => <Theme.Provider value={{ deferred: true }}/>, [])}
			{state(() => <Theme.Provider value={{ lazy: true }}/>)}
			{React.useReducer(reducer, null, () => <Theme.Provider value={{ initial: true }}/>)}
			{useState(() => <Theme.Provider value={{ localState: true }}/>)}
			{React.useState(<Theme.Provider value={{ eager: true }}/>)}
			{React.useReducer(() => <Theme.Provider value={{ reduced: true }}/>, null)}
			{state(() => () => <Theme.Provider value={{ later: true }}/>)}
		</>;
	}
	`
	project := testprogram.New(t, map[string]string{
		"view.tsx": source,
		"local.ts": "export function createContext() { return { Provider: () => null }; }",
	})
	main := project.File(t, "view.tsx")
	context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
	var reports []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reports = append(reports, tsx.Text(main, report.Node))
	}
	tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
		if ast.IsJsxSelfClosingElement(node) {
			checkReactContextValueRecreated(node, context)
		}
	})
	want := []string{
		"value={[real]}", "value={{ kept: true }}", "value={{ last: true }}",
		"value: { fresh: true }", "value={{ aliased: true }}", "value={{ unbound: true }}",
		"value={{ localMemo: true }}", "value={{ dynamic: true }}", "value={{ deferred: true }}",
		"value={{ localState: true }}", "value={{ eager: true }}", "value={{ reduced: true }}", "value={{ later: true }}",
	}
	if !slices.Equal(reports, want) {
		t.Errorf("provider value reports = %q, want %q", reports, want)
	}
}
