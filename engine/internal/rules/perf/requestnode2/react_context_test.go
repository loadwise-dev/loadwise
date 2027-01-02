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
	import React, {createContext, forwardRef, useId, useCallback as memoize} from 'react';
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
	export const Flags = ({ children, active: selection = null }) =>
		<Theme.Provider value={{selection, ready: !!(selection as unknown), empty: !selection}}>{children}</Theme.Provider>;
	export const Dynamic = ({ children, active = read() }) =>
		<Theme.Provider value={{ready: !!active}}>{children}</Theme.Provider>;
	export const Getter = ({ children, options }) =>
		<Theme.Provider value={{ready: !!options.active}}>{children}</Theme.Provider>;
	export const Increment = ({ children, counter }) =>
		<Theme.Provider value={{next: ++counter}}>{children}</Theme.Provider>;
	export const Stable = ({children}) => {
		const add = React.useCallback(() => 1, []);
		const remove = memoize(function () {}, [] as const);
		return <Theme value={{add, remove}}><Child>{children}</Child></Theme>;
	};
	export const Varying = ({children, value}) => {
		const read = React.useCallback(() => value, [value]);
		return <Theme value={{read}}>{children}</Theme>;
	};
	export const Local = ({children, memoize}) => {
		const read = memoize(() => 1, []);
		return <Theme value={{read}}>{children}</Theme>;
	};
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
		{false, false, []bool{true, true, false, false, false, true, false, false, false, true, false, false}},
		{true, false, []bool{true, true, true, true}},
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

func TestReactContextConfirmsUnreadRenderTriggers(t *testing.T) {
	const source = `
	import {createContext, useCallback, useEffect, useState} from 'react';
	import {useLocation} from 'react-router';
	const Theme = createContext(null);
	declare function useBoard(): { data: string; isFetching: boolean; t: (key: string) => string };
	export function Fetching({children}) {
		const {data, isFetching} = useBoard();
		return <Theme.Provider value={{a, reload}}>{children}</Theme.Provider>;
	}
	export function Navigating({children}) {
		const location = useLocation();
		return <Theme.Provider value={{a, b}}>{children}</Theme.Provider>;
	}
	export function Refreshing({children, initial}) {
		const [rows, setRows] = useState(initial);
		const route = useLocation();
		const reload = useCallback(async () => setRows(await load()), []);
		useEffect(() => { void reload(); }, [route.pathname]);
		return <Theme.Provider value={{data: rows, reload}}>{children}</Theme.Provider>;
	}
	export function FixedKey({children}) {
		const route = useLocation(); const [rows, setRows] = useState([]);
		const reload = useCallback(() => setRows(load()), []);
		useEffect(() => { reload(); }, [route.pathname]);
		return <Theme.Provider key={"rows"} value={{rows, reload}}>{children}</Theme.Provider>;
	}
	export function Typing({children}) {
		const [search, setSearch] = useState("");
		const [mode, setMode] = useState("");
		return <Theme.Provider value={{mode, setMode}}><input onChange={setSearch} />{children}</Theme.Provider>;
	}
	export function Register({children}) {
		const [ids, setIds] = useState<string[]>([]);
		const toggle = useCallback((key, active) => {
			setIds(previous => {
				if (active && !previous.includes(key)) { return [...previous, key]; }
				if (!active) return previous.filter(value => value !== key);
				return previous;
			});
		}, []);
		return <Theme.Provider value={{active: ids.length > 0, toggle}}>{children}</Theme.Provider>;
	}
	export function Append({children}) {
		const [items, setItems] = useState([]);
		const append = useCallback(item => setItems(old => [...old, item]), []);
		return <Theme value={{add: append, ready: items.length > 0}}>{children}</Theme>;
	}
	export function AllRead({children}) {
		const [email, setEmail] = useState("");
		const submit = () => email;
		const {t} = useBoard();
		return <Theme.Provider value={{submit, setEmail}}>{children}</Theme.Provider>;
	}
	export function NeverSet({children}) {
		const [client, setClient] = useState(create);
		return <Theme.Provider value={{a, b}}>{children}</Theme.Provider>;
	}
	export function Narrow({children}) {
		const [search, setSearch] = useState("");
		setSearch("");
		return <Theme.Provider value={{open}}>{children}</Theme.Provider>;
	}
	export function Inline() {
		const [search, setSearch] = useState("");
		return <Theme.Provider value={{a, b}}><input onChange={setSearch} /></Theme.Provider>;
	}
	`
	project := testprogram.New(t, map[string]string{"provider.tsx": source})
	file := project.File(t, "provider.tsx")
	const provider = "react-context-value-recreated"
	for _, example := range []struct {
		onlyProof bool
		expected  []bool
	}{
		{false, []bool{true, true, true, true, true, true, true, false, false, false, false}},
		{true, []bool{true, true, true, true, true, true, true}},
	} {
		scan := project.Engine.Scan
		scan.ProofOnlyRules = map[string]bool{provider: example.onlyProof}
		context := rule.NewContext(scan, project.Engine, file, "perf")
		var confirmations []bool
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			confirmations = append(confirmations, report.Details != nil && report.Details.String("confidenceReason") == evidence.FreshProviderValue)
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsJsxOpeningElement(node) {
				checkReactContextValueRecreated(node, context)
			}
		})
		if !slices.Equal(confirmations, example.expected) {
			t.Errorf("onlyProof=%v got %v want %v", example.onlyProof, confirmations, example.expected)
		}
	}
}

// Each provider's value really can change with the binding that looks unread.
func TestReactContextRejectsInputsThatReachTheValue(t *testing.T) {
	for name, component := range map[string]string{
		"navigation used in render": `const route = useLocation(); const [path, setPath] = useState("");
			if (route.pathname !== path) setPath(route.pathname);
			useEffect(() => setPath(route.pathname), [route.pathname]);
			return <Theme.Provider value={{path, setPath}}>{children}</Theme.Provider>;`,
		"route remount": `const route = useLocation(); const [rows, setRows] = useState([]);
			const reload = useCallback(() => setRows(load()), []);
			useEffect(() => { reload(); }, [route.pathname]);
			return <Theme.Provider key={window.location.pathname} value={{rows, reload}}>{children}</Theme.Provider>;`,
		"spread route key": `const route = useLocation(); const [rows, setRows] = useState([]);
			const reload = useCallback(() => setRows(load()), []);
			useEffect(() => { reload(); }, [route.pathname]);
			return <Theme.Provider {...{key: window.location.pathname}} value={{rows, reload}}>{children}</Theme.Provider>;`,
		"unmemoized refresh": `const route = useLocation(); const [rows, setRows] = useState([]);
			const reload = () => setRows(load());
			useEffect(() => { reload(); }, [route.pathname]);
			return <Theme.Provider value={{rows, reload}}>{children}</Theme.Provider>;`,
		"changing refresh": `const route = useLocation(); const [rows, setRows] = useState([]);
			const reload = useCallback(() => setRows(load()), [current]);
			useEffect(() => { reload(); }, [route.pathname]);
			return <Theme.Provider value={{rows, reload}}>{children}</Theme.Provider>;`,
		"no navigation subscription": `const [rows, setRows] = useState([]);
			const reload = useCallback(() => setRows(load()), []);
			useEffect(() => { reload(); }, [url]);
			return <Theme.Provider value={{rows, reload}}>{children}</Theme.Provider>;`,
		"object pattern": `const [page, setPage] = useState(1); setPage(2); const {data, refetch} = useRows(['rows', page]);
			return <Theme.Provider value={{data, refetch}}>{children}</Theme.Provider>;`,
		"array and nested pattern": `const [page, setPage] = useState(1); setPage(2); const [{rows: [first]}, more = page] = useRows(page);
			return <Theme.Provider value={{first, more}}>{children}</Theme.Provider>;`,
		"nested assignment": `const [filter, setFilter] = useState(""); setFilter("a"); let rows; { if (ready) rows = build(filter); }
			return <Theme.Provider value={{rows, a}}>{children}</Theme.Provider>;`,
		"controlling condition": `const [mode, setMode] = useState(""); setMode("a"); let rows; if (mode) { rows = all; }
			return <Theme.Provider value={{rows, a}}>{children}</Theme.Provider>;`,
		"mutation in a loop": `const [filter, setFilter] = useState(""); setFilter("a"); const rows = []; for (const row of pick(filter)) rows.push(row);
			return <Theme.Provider value={{rows, a}}>{children}</Theme.Provider>;`,
		"state copied by an effect": `const [query, setQuery] = useState(""); setQuery("a"); const [rows, setRows] = useState([]);
			useEffect(() => setRows(pick(all, query)), [query]);
			return <Theme.Provider value={{rows, a}}>{children}</Theme.Provider>;`,
		"state copied through a helper": `const [query, setQuery] = useState(""); setQuery("a"); const [rows, setRows] = useState([]);
			const load = () => setRows(pick(query)); useEffect(() => { load(); });
			return <Theme.Provider value={{rows, a}}>{children}</Theme.Provider>;`,
		"state set together": `const [busy, setBusy] = useState(false); const [rows, setRows] = useState([]);
			useEffect(() => { setBusy(false); setRows(all); }, [all]);
			return <Theme.Provider value={{rows, a}}>{children}</Theme.Provider>;`,
		"flag beside read data": `const {data, isFetching} = useBoard();
			return <Theme.Provider value={{data, a}}>{children}</Theme.Provider>;`,
		"flag of unknown type": `const {isOpen} = useUnknown();
			return <Theme.Provider value={{a, b}}>{children}</Theme.Provider>;`,
		"single selection": `const [items, setItems] = useState([]);
			const add = useCallback(item => setItems(old => { if (!old.length) return [...old, item]; return old; }), []);
			return <Theme value={{ready: items.length > 0, add}}>{children}</Theme>;`,
		"boolean guards its own insertion": `const [items, setItems] = useState<boolean[]>([]);
			const add = useCallback((enabled: boolean) => setItems(old => {
				if (enabled && !old.includes(enabled)) return [...old, enabled];
				return old;
			}), []);
			return <Theme value={{ready: items.length > 0, add}}>{children}</Theme>;`,
		"list size exposed": `const [items, setItems] = useState([]);
			const add = useCallback(item => setItems(old => [...old, item]), []);
			return <Theme value={{size: items.length, add}}>{children}</Theme>;`,
		"callback depends on list": `const [items, setItems] = useState([]);
			const add = useCallback(item => setItems(old => [...old, item]), [items]);
			return <Theme value={{ready: items.length > 0, add}}>{children}</Theme>;`,
		"list also exposed": `const [items, setItems] = useState([]);
			const add = useCallback(item => setItems(old => [...old, item]), []);
			return <Theme value={{ready: items.length > 0, items, add}}>{children}</Theme>;`,
	} {
		t.Run(name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{"provider.tsx": `
				import {createContext, useState, useEffect, useCallback} from 'react';
				import {useLocation} from 'react-router';
				const Theme = createContext(null);
				declare function useBoard(): { data: string; isFetching: boolean };
				export function Provider({children}) {` + component + `}`})
			file := project.File(t, "provider.tsx")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
			var reports int
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				reports++
				if report.Details != nil {
					t.Error("confirmed a value that can change")
				}
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsJsxOpeningElement(node) {
					checkReactContextValueRecreated(node, context)
				}
			})
			if reports != 1 {
				t.Errorf("reports = %d, want 1", reports)
			}
		})
	}
}

func TestReactContextLeavesCompiledPackagesUnconfirmed(t *testing.T) {
	const source = `
	import {createContext} from 'react';
	const Theme = createContext(null);
	export function Provider({children, mode}) { return <Theme.Provider value={{mode}}>{children}</Theme.Provider>; }
	`
	for name, example := range map[string]struct {
		file, content string
		confirmed     bool
	}{
		"next option":     {"next.config.mjs", "export default { reactCompiler: true };", false},
		"babel plugin":    {"babel.config.js", "module.exports = { plugins: ['babel-plugin-react-compiler'] };", false},
		"runtime":         {"package.json", `{"dependencies":{"react-compiler-runtime":"1.0.0"}}`, false},
		"after a comment": {"babel.config.js", "// the plugin runs first\nmodule.exports = { plugins: ['babel-plugin-react-compiler'] };", false},
		"disabled":        {"next.config.mjs", "export default { reactCompiler: false };", true},
		"commented out":   {"next.config.mjs", "export default {\n// reactCompiler: true,\n};", true},
		"only installed":  {"package.json", `{"devDependencies":{"babel-plugin-react-compiler":"1.0.0"}}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"package.json": "{}", "web/provider.tsx": source}
			files[example.file] = example.content
			project := testprogram.New(t, files)
			file := project.File(t, "web/provider.tsx")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
			var confirmed []bool
			context.Reporter = func(_ *rule.Context, report rule.Report) { confirmed = append(confirmed, report.Details != nil) }
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsJsxOpeningElement(node) {
					checkReactContextValueRecreated(node, context)
				}
			})
			if !slices.Equal(confirmed, []bool{example.confirmed}) {
				t.Errorf("confirmed = %v, want %v", confirmed, example.confirmed)
			}
		})
	}
}
