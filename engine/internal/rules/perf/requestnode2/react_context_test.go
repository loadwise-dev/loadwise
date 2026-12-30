package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestReactContextConfirmsOnlyForwardedInputs(t *testing.T) {
	const source = `
	import {createContext as create, useId as makeId, useState} from 'react';
	const Theme = create(null);
	export function ThemeRoot({children: content, mode, enabled = true}) {
		return (<Theme.Provider value={{mode, enabled, dark: false}}>{content}</Theme.Provider>);
	}
	export const Field = ({children}) => {
		const id = makeId();
		return <Theme value={{field: id}}>{children}</Theme>;
	};
	export function Stateful({children}) {
		const [mode] = useState();
		return <Theme.Provider value={{mode}}>{children}</Theme.Provider>;
	}
	export const Child = ({mode}) => <Theme.Provider value={{mode}}><Item /></Theme.Provider>;
	export function Shadow({children, mode}) {
		if (mode) {
			const mode = getMode();
			return <Theme.Provider value={{mode}}>{children}</Theme.Provider>;
		}
	}
	export const Spread = ({children, ...rest}) => <Theme value={{...rest}}>{children}</Theme>;
	export const Dynamic = ({children, mode = getMode()}) => <Theme value={{mode}}>{children}</Theme>;
	export const Cached = ({children, mode}) => useMemo(() => <Theme value={{mode}}>{children}</Theme>, [mode]);
	`
	project := testprogram.New(t, map[string]string{"provider.tsx": source})
	main := project.File(t, "provider.tsx")
	context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
	var confirmations []bool
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		confirmations = append(confirmations, report.Details != nil &&
			report.Details.String("confidence") == "confirmed" && report.Details.String("confidenceReason") == evidence.FreshProviderValue)
	}
	tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
		if ast.IsJsxOpeningElement(node) {
			checkReactContextValueRecreated(node, context)
		}
	})
	if !slices.Equal(confirmations, []bool{true, true, false, false, false, false, false, false}) {
		t.Errorf("provider confirmations = %v", confirmations)
	}
}

func TestPhase5ProviderProofOnly(t *testing.T) {
	const source = `
	import {createContext, forwardRef, useId} from 'react';
	const Theme = createContext(null);
	export const Wrapper = ({children, mode}) => <Theme.Provider value={{mode}}><section><>{children}</></section></Theme.Provider>;
	const Input = forwardRef(({className, ...rest}, ref) => {
		const id = useId();
		return <Theme.Provider value={{id}}><div ref={ref} {...rest} /></Theme.Provider>;
	});
	export const Render = ({children, mode}) => <Theme.Provider value={{mode}}><Child render={() => children} /></Theme.Provider>;
	const Missing = forwardRef(({children: ignored, ...rest}, ref) =>
		<Theme.Provider value={{empty: false}}><div {...rest} /></Theme.Provider>);
	const Replaced = forwardRef(({...rest}, ref) =>
		<Theme.Provider value={{empty: false}}><div {...rest} children="replacement" /></Theme.Provider>);
	`
	project := testprogram.New(t, map[string]string{"provider.tsx": source})
	file := project.File(t, "provider.tsx")
	scan := project.Engine.Scan
	scan.SkipRules = map[string]bool{"unbounded-promise-all": true, "json-stringify-in-loop": true}
	const provider = "react-context-value-recreated"
	for _, example := range []struct {
		onlyProof, skip bool
		expected        []bool
	}{
		{false, false, []bool{true, true, false, false, false}},
		{true, false, []bool{true, true}},
		{false, true, nil},
	} {
		scan.ProofOnlyRules = map[string]bool{provider: example.onlyProof}
		scan.SkipRules[provider] = example.skip
		context := rule.NewContext(scan, project.Engine, file, "perf")
		var confirmations []bool
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			confirmations = append(confirmations, report.Details != nil && report.Details.String("confidenceReason") == evidence.FreshProviderValue)
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsJsxOpeningElement(node) {
				CheckPhase5PerfNode(context, node)
			}
		})
		if !slices.Equal(confirmations, example.expected) {
			t.Errorf("onlyProof=%v skip=%v got %v want %v", example.onlyProof, example.skip, confirmations, example.expected)
		}
	}
}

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
