import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { checkReactBugs } from '../../lib/reliability/react-bugs.js';
import { withProgram } from '../performance/helpers.js';

import { options, packages, ruleIds } from './react-bugs-fixtures.js';

const reactImport = "import { useEffect, useState } from 'react';\n";

test('effects declared in another script use the local call position and the original read text', () => {
  const source = `${reactImport}import { createEffect } from 'solid-js';
useEffect(refreshRows);
createEffect(loadUser);
createEffect(increment);`;
  const callbacks = `
    const { useState } = require('react');
    const [rows, setRows] = useState([]);
    const refreshRows = () => { setRows([1]); };
    const { createSignal } = require('solid-js');
    const [user, setUser] = createSignal(0);
    const loadUser = async () => { await work(); use(user()); };
    const increment = () => { setUser(user() + 1); };
  `;
  const findings = withProgram(
    source,
    { 'callbacks.ts': callbacks },
    (program, file) => checkReactBugs(file, 'main.ts', program.getTypeChecker()),
    { moduleDetection: ts.ModuleDetectionKind.Legacy },
  );
  assert.deepEqual(
    findings.map(({ ruleId, line, column }) => [ruleId, line, column]),
    [
      ['solid-async-effect-callback', 4, 1],
      ['solid-effect-writes-read-signal', 5, 1],
      ['react-effect-sets-state-every-render', 3, 1],
    ],
  );
  assert.match(findings[0].message, /user/);
});

test('react-effect-sets-state-every-render reports a fresh value set by an effect with no dependencies', () => {
  const source = `${reactImport}export function View() {
    const [items, setItems] = useState<number[]>([]);
    useEffect(() => {
      setItems([1, 2]);
    });
    return null;
  }`;
  assert.deepEqual(ruleIds(source), ['react-effect-sets-state-every-render']);
});

test('react-effect-sets-state-every-render ignores dependency arrays, guards and values that bail out', () => {
  const body = (effect: string) => `${reactImport}export function View() {
    const [count, setCount] = useState(0);
    const [mounted, setMounted] = useState(false);
    ${effect}
    return null;
  }`;
  assert.deepEqual(ruleIds(body('useEffect(() => { setCount((previous) => previous + 1); }, []);')), []);
  assert.deepEqual(ruleIds(body('useEffect(() => { setMounted(true); });')), []);
  assert.deepEqual(ruleIds(body('useEffect(() => { if (count < 3) setCount((previous) => previous + 1); });')), []);
  assert.deepEqual(
    ruleIds(body('useEffect(() => { if (mounted) return; setCount((previous) => previous + 1); });')),
    [],
  );
});

test('react-effect-sets-state-every-render needs the hook to come from react', () => {
  const source = `function useEffect(callback: () => void) { callback(); }
    export function View() {
      const [items, setItems] = [[], (value: unknown) => value];
      useEffect(() => { setItems([1]); });
    }`;
  assert.deepEqual(ruleIds(source), []);
});

test('react-async-effect-callback reports an async effect and accepts an inner async function', () => {
  assert.deepEqual(ruleIds(`${reactImport}useEffect(async () => { await fetch('/a'); }, []);`), [
    'react-async-effect-callback',
  ]);
  assert.deepEqual(
    ruleIds(`${reactImport}useEffect(() => { const load = async () => { await fetch('/a'); }; void load(); }, []);`),
    [],
  );
});

test('react-async-effect-callback recognizes aliased React hooks and wrapped callbacks', () => {
  const callback = '(async () => {}) as () => void';
  for (const binding of [
    "const { useEffect: effect } = require('react');",
    "import * as React from 'react'; const effect = React['useEffect'];",
    "import React from 'react'; const effect = React['useEffect'];",
    "import React from 'react'; const owner = React; const hook = owner['useEffect']; const effect = (hook as typeof hook);",
  ]) {
    assert.deepEqual(ruleIds(`${binding} effect(${callback}, []);`), ['react-async-effect-callback'], binding);
  }
  for (const binding of [
    "const { useEffect: effect } = require('./hooks');",
    "import * as React from 'react'; let effect = React['useEffect'];",
    "import React from './hooks'; const effect = React['useEffect'];",
    "import React from './hooks'; const owner = React; const hook = owner.useEffect; const effect = hook;",
    "import React from 'react'; const hook = React.useEffect; let effect = hook;",
    "import React from 'react'; const first = second; const second = first; const effect = first;",
    "function require(module: string) { return { useEffect: (callback: () => void) => callback() }; } const { useEffect: effect } = require('react');",
  ]) {
    assert.deepEqual(ruleIds(`${binding} effect(${callback}, []);`), [], binding);
  }
});

test('react-effect-sets-state-every-render recognizes a static React member and wrapped setter values', () => {
  const view = (statement: string) => `import * as React from 'react';
    export function View() {
      const [items, setItems] = React.useState<number[]>([]);
      ${statement}
      return null;
    }`;
  assert.deepEqual(ruleIds(view("React['useEffect'](() => { setItems([1] as number[]); });")), [
    'react-effect-sets-state-every-render',
  ]);
  assert.deepEqual(ruleIds(view("React['useEffect'](() => { setItems(items as number[]); });")), []);
  assert.deepEqual(ruleIds(view("React['useEffect'](() => { setItems([1] as number[]); }, []);")), []);
});

test('react-effect-sets-state-every-render follows a default React member through a const alias', () => {
  const source = (module: string) => `
    import React from '${module}';
    import { useState } from 'react';
    const first = React['useEffect'];
    const effect = first;
    export function View() {
      const [, setItems] = useState<number[]>([]);
      effect(() => { setItems([1]); });
      return null;
    }`;
  assert.deepEqual(ruleIds(source('react')), ['react-effect-sets-state-every-render']);
  assert.deepEqual(ruleIds(source('./hooks')), []);
});

test('react-state-mutated-in-place reports a mutation passed to its own setter', () => {
  const source = (statements: string) => `${reactImport}export function View() {
    const [items, setItems] = useState<number[]>([]);
    function add(item: number) {
      ${statements}
    }
    return null;
  }`;
  assert.deepEqual(ruleIds(source('items.push(item); setItems(items);')), ['react-state-mutated-in-place']);
  assert.deepEqual(ruleIds(source('items.sort(); setItems(items);')), ['react-state-mutated-in-place']);
  assert.deepEqual(ruleIds(source('items[0] = item; setItems(items);')), ['react-state-mutated-in-place']);
  assert.deepEqual(ruleIds(source('const next = [...items]; next.push(item); setItems(next);')), []);
  assert.deepEqual(ruleIds(source('setItems([...items, item]);')), []);
  assert.deepEqual(ruleIds(source('items.push(item);')), []);
});

test('react-list-missing-key reports elements and fragments without a key', () => {
  const source = (item: string) => `export function List({ rows }: { rows: string[] }) {
    return <ul>{rows.map((row) => ${item})}</ul>;
  }`;
  assert.deepEqual(ruleIds(source('<li>{row}</li>')), ['react-list-missing-key']);
  assert.deepEqual(ruleIds(source('<><li>{row}</li></>')), ['react-list-missing-key']);
  assert.deepEqual(ruleIds(source('<li key={row}>{row}</li>')), []);
  assert.deepEqual(ruleIds(source('<li {...{ key: row }}>{row}</li>')), []);
  assert.deepEqual(ruleIds(source('row.length')), []);
});

test('react-list-missing-key skips Children.map, non-array receivers and non-React JSX', () => {
  const children = `import { Children } from 'react';
    export const View = ({ children }: { children: unknown }) => <div>{Children.map(children, (child) => <b>{child}</b>)}</div>;`;
  assert.deepEqual(ruleIds(children), []);
  const solid = `import { For } from 'solid-js';
    export const View = ({ rows }: { rows: string[] }) => <ul>{rows.map((row) => <li>{row}</li>)}</ul>;`;
  assert.deepEqual(ruleIds(solid), []);
  const collection = `declare const list: { map(callback: (value: string) => unknown): unknown };
    export const View = () => <ul>{list.map((row) => <li>{row}</li>)}</ul>;`;
  assert.deepEqual(ruleIds(collection), []);
});

const stateView = (effect: string) => `${reactImport}export function View() {
    const [items, setItems] = useState<number[]>([]);
    const [ready, setReady] = useState(false);
    const [count, setCount] = useState(0);
    ${effect}
    return null;
  }`;
const loopRule = ['react-effect-sets-state-every-render'];

test('react-effect-sets-state-every-render covers expression bodies, returns, undefined dependencies and block updaters', () => {
  assert.deepEqual(ruleIds(stateView('useEffect(() => setItems([]));')), loopRule);
  assert.deepEqual(ruleIds(stateView('useEffect(() => { return setItems([1]); });')), loopRule);
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setItems([1]); }, undefined);')), loopRule);
  assert.deepEqual(
    ruleIds(stateView('useEffect(() => { setCount((previous) => { return previous + 1; }); });')),
    loopRule,
  );
});

test('react-effect-sets-state-every-render reports the current state shifted by a computed number', () => {
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setCount(count + 1); });')), loopRule);
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setCount(count + 0); });')), []);
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setCount(count - count); });')), []);
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setCount(count + NaN); });')), []);
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setCount(previous => previous - previous); });')), []);
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setCount(count - 1); });')), loopRule);
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setCount(1 + count); });')), loopRule);
  const midpoint = stateView('useEffect(() => { setCount(2 - count); });').replace('useState(0)', 'useState(1)');
  assert.deepEqual(ruleIds(midpoint), []);
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setCount(count + 1); }, [count]);')), []);
  assert.deepEqual(
    ruleIds(stateView('const [total, setTotal] = useState(0); useEffect(() => { setTotal(count + 1); });')),
    [],
  );
});

test('react-effect-sets-state-every-render keeps BigInt steps and reflected values exact', () => {
  const update = (initial: string, expression: string) =>
    ruleIds(stateView(`useEffect(() => setCount(${expression}));`).replace('useState(0)', `useState(${initial})`));
  assert.deepEqual(update('0n', 'count + 1n'), loopRule);
  assert.deepEqual(update('-1n', 'previous => previous - 1n'), loopRule);
  assert.deepEqual(update('1n', '-0x2n + count'), loopRule);
  assert.deepEqual(update('1n', 'count + 0n'), []);
  assert.deepEqual(update('1n', 'previous => previous - (-0n)'), []);
  assert.deepEqual(update('9007199254740992n', '18014398509481984n - count'), []);
  assert.deepEqual(update('9007199254740992n', '18014398509481985n - count'), loopRule);
  assert.deepEqual(update('0n', 'count + 1'), []);
  assert.deepEqual(update('0', 'count + 1n'), []);
});

test('react-effect-sets-state-every-render respects nonfinite arithmetic and string coercion', () => {
  const update = (initial: string, expression: string) =>
    ruleIds(stateView(`useEffect(() => setCount(${expression}));`).replace('useState(0)', `useState(${initial})`));
  assert.deepEqual(update('0', '2 - count'), loopRule);
  assert.deepEqual(update('2', 'previous => 0 - previous'), loopRule);
  assert.deepEqual(update('1', 'previous => 2 - previous'), []);
  assert.deepEqual(update('1e30', 'count + 1'), []);
  assert.deepEqual(update('1e30', 'previous => previous - 1'), []);
  assert.deepEqual(update('undefined', 'count + 1'), []);
  assert.deepEqual(update('void 0', 'previous => previous - 1'), []);
  assert.deepEqual(update('null', 'count + 1'), loopRule);
  const numericInput = stateView('useEffect(() => setCount(count + 1));')
    .replace('View()', 'View(initial: number)')
    .replace('useState(0)', 'useState(initial)');
  assert.deepEqual(ruleIds(numericInput), loopRule);
  assert.deepEqual(ruleIds(numericInput.replaceAll('initial', 'undefined')), loopRule);
  assert.deepEqual(update('NaN', 'count + 1'), []);
  assert.deepEqual(update('Infinity', 'previous => previous + 1'), []);
  assert.deepEqual(update('-Infinity', 'count - 1'), []);
  assert.deepEqual(update('Number.NaN', 'count + 1'), []);
  assert.deepEqual(update('Number.POSITIVE_INFINITY', 'previous => previous + 1'), []);
  assert.deepEqual(update("Number['NEGATIVE_INFINITY']", 'count - 1'), []);
  assert.deepEqual(update('Number.NaN', "count + 'x'"), loopRule);
  const shadowed = numericInput
    .replace('initial: number', 'Number: { NaN: number }')
    .replace('useState(initial)', 'useState(Number.NaN)');
  assert.deepEqual(ruleIds(shadowed), loopRule);
  assert.deepEqual(update("'text'", 'count - 1'), []);
  assert.deepEqual(update("'12'", 'count - 1'), loopRule);
  assert.deepEqual(update("'text'", 'count + 1'), loopRule);
});

test('react-effect-sets-state-every-render ignores a shadowed updater parameter', () => {
  const effect = 'useEffect(() => { setReady((previous) => { { const previous = true; return !previous; } }); });';
  assert.deepEqual(ruleIds(stateView(effect)), []);
});

test('react-effect-sets-state-every-render ignores updaters that settle on the current value', () => {
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setReady((previous) => previous || true); });')), []);
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setCount((previous) => previous + 0); });')), []);
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setCount((previous) => previous * 1); });')), []);
  assert.deepEqual(
    ruleIds(
      stateView('const [label, setLabel] = useState(""); useEffect(() => { setLabel((previous) => previous + ""); });'),
    ),
    [],
  );
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setReady((previous) => !!previous); });')), []);
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setReady((previous) => !true); });')), []);
  const toggleSource = stateView('useEffect(() => { setReady((previous) => !previous); });');
  const toggleLine = toggleSource.split('\n').findIndex((text) => text.includes('setReady((previous)'));
  const toggleFindings = withProgram(
    'export {};',
    { ...packages, 'view.tsx': toggleSource },
    (program) => {
      assert.ok(program.getSourceFiles);
      const sourceFile = program.getSourceFiles().find((file) => file.fileName.endsWith('view.tsx'));
      assert.ok(sourceFile);
      return checkReactBugs(sourceFile, 'view.tsx', program.getTypeChecker());
    },
    options,
  );
  assert.deepEqual(
    toggleFindings.map(({ ruleId, line, column }) => ({ ruleId, line, column })),
    [
      {
        ruleId: loopRule[0],
        line: toggleLine + 1,
        column: toggleSource.split('\n')[toggleLine].indexOf('setReady') + 1,
      },
    ],
  );
  assert.deepEqual(ruleIds(stateView('useEffect(() => { setReady((previous) => !previous); }, [ready]);')), []);
});

test('react-async-effect-callback resolves an effect callback passed by name', () => {
  const declared = `${reactImport}async function load() { await fetch('/a'); }
    useEffect(load, []);`;
  assert.deepEqual(ruleIds(declared), ['react-async-effect-callback']);
  const assigned = `${reactImport}const load = async () => { await fetch('/a'); };
    useEffect(load, []);`;
  assert.deepEqual(ruleIds(assigned), ['react-async-effect-callback']);
});

test('react-state-mutated-in-place sees compound writes, collections, aliases and nested state', () => {
  const view = (statements: string) => `${reactImport}export function View() {
    const [items, setItems] = useState<number[]>([]);
    const [state, setState] = useState<{ count: number; items: number[] }>({ count: 0, items: [] });
    const [seen, setSeen] = useState(new Set<number>());
    const [lookup, setLookup] = useState(new Map<number, number>());
    function update(item: number) {
      ${statements}
    }
    return null;
  }`;
  const flagged = ['react-state-mutated-in-place'];
  assert.deepEqual(ruleIds(view('state.count += 1; setState(state);')), flagged);
  assert.deepEqual(ruleIds(view('state.count++; setState(state);')), flagged);
  assert.deepEqual(ruleIds(view('state.items.push(item); setState(state);')), flagged);
  assert.deepEqual(ruleIds(view('seen.add(item); setSeen(seen);')), flagged);
  assert.deepEqual(ruleIds(view('lookup.delete(item); setLookup(lookup);')), flagged);
  assert.deepEqual(ruleIds(view('const alias = items; alias.push(item); setItems(items);')), flagged);
  assert.deepEqual(ruleIds(view('const next = [...items]; next.push(item); setItems(next);')), []);
  assert.deepEqual(ruleIds(view('items.map((value) => value).sort(); setItems(items);')), []);
  assert.deepEqual(ruleIds(view('const helper = () => { items.push(item); }; setItems(items);')), []);
  assert.deepEqual(ruleIds(view('[1].forEach((value) => items.push(value)); setItems(items);')), flagged);
});

test('react-state-mutated-in-place follows looked-up elements and in-place sorts handed to the setter', () => {
  const view = (statements: string) => `${reactImport}export function View() {
    const [rows, setRows] = useState<{ id: number; count: number }[]>([]);
    const [tags, setTags] = useState<string[]>([]);
    function update(id: number) {
      ${statements}
    }
    return null;
  }`;
  const flagged = ['react-state-mutated-in-place'];
  const found = 'const row = rows.find((entry) => entry.id === id); if (!row) return; row.count += 1;';
  assert.deepEqual(ruleIds(view(`${found} setRows(rows);`)), flagged);
  assert.deepEqual(ruleIds(view('const row = rows[0]; row.count = id; setRows(rows);')), flagged);
  assert.deepEqual(ruleIds(view('const last = rows.at(-1); if (last) last.count++; setRows(rows);')), flagged);
  assert.deepEqual(ruleIds(view('setTags(tags.sort());')), flagged);
  assert.deepEqual(ruleIds(view('setTags(tags.reverse());')), flagged);
  assert.deepEqual(ruleIds(view(`${found} setRows([...rows]);`)), []);
  assert.deepEqual(ruleIds(view('const row = { ...rows[0] }; row.count = id; setRows(rows);')), []);
  assert.deepEqual(ruleIds(view('setTags([...tags].sort());')), []);
  assert.deepEqual(ruleIds(view('setTags(tags.toSorted());')), []);
  assert.deepEqual(ruleIds(view('setTags(tags.slice().reverse());')), []);
  const copyingGetter = `${reactImport}class Rows {
    [index: number]: { count: number };
    get 0() {
      return { count: 0 };
    }
  }
  export function View() {
    const [rows, setRows] = useState(new Rows());
    function update() {
      const row = rows[0]; row.count++; setRows(rows);
    }
    return null;
  }`;
  assert.deepEqual(ruleIds(copyingGetter), []);
  const getterList = (statements: string) => `${reactImport}class Rows extends Array<{ count: number }> {
    get 0() {
      return { count: 0 };
    }
  }
  export function View() {
    const [rows, setRows] = useState(new Rows(1));
    function update(index: number) {
      ${statements}
    }
    return null;
  }`;
  assert.deepEqual(ruleIds(getterList('const row = rows[index]; row.count++; setRows(rows);')), []);
  assert.deepEqual(ruleIds(getterList('const row = rows.at(0); if (row) row.count++; setRows(rows);')), []);
  assert.deepEqual(ruleIds(view('const row = rows[id]; row.count++; setRows(rows);')), flagged);
  const namedGetterList = (statements: string) => `${reactImport}class Rows extends Array<{ count: number }> {
    get total() {
      return this.length;
    }
    get [Symbol.toStringTag]() {
      return 'Rows';
    }
  }
  export function View() {
    const [rows, setRows] = useState(new Rows(1));
    function update(index: number) {
      ${statements}
    }
    return null;
  }`;
  assert.deepEqual(ruleIds(namedGetterList('const row = rows[index]; row.count++; setRows(rows);')), flagged);
  assert.deepEqual(ruleIds(namedGetterList('const row = rows.at(0); if (row) row.count++; setRows(rows);')), flagged);
  assert.deepEqual(
    ruleIds(getterList('const row = rows.findLast(() => true); if (row) row.count++; setRows(rows);')),
    [],
  );
  const receiver = (declarations: string, initial: string) => `${reactImport}${declarations}
  export function View() {
    const [rows, setRows] = useState(${initial});
    function update(index: number) {
      const row = rows[index]; row.count++; setRows(rows);
    }
    return null;
  }`;
  const copying = 'class Rows extends Array<{ count: number }> { get 0() { return { count: 0 }; } }';
  assert.deepEqual(
    ruleIds(receiver(`${copying} class More extends Rows {} class Most extends More {}`, 'new Most(1)')),
    [],
  );
  assert.deepEqual(
    ruleIds(receiver('type Row = { count: number }; declare const list: Row[] & { get 0(): Row };', 'list')),
    [],
  );
  const flaggedReceivers = [
    receiver('class Rows extends Array<{ count: number }> { static get 0() { return 0; } }', 'new Rows(1)'),
    receiver(
      'const key: unique symbol = Symbol(); class Rows extends Array<{ count: number }> { get [key]() { return { count: 0 }; } }',
      'new Rows(1)',
    ),
  ];
  for (const source of flaggedReceivers) assert.deepEqual(ruleIds(source), flagged);
});

test('react-state-mutated-in-place does not treat an element assigned to the state binding as the state', () => {
  const view = (statements: string) => `${reactImport}type Row = { count: number };
  export function View() {
    let [rows, setRows] = useState<Row | Row[]>([{ count: 0 }]);
    let [list, setList] = useState<Row[]>([{ count: 0 }]);
    function update() {
      ${statements}
    }
    return null;
  }`;
  assert.deepEqual(ruleIds(view('if (Array.isArray(rows)) { rows = rows[0]; rows.count++; setRows(rows); }')), []);
  assert.deepEqual(ruleIds(view('let alias: any = list; alias = alias[0]; alias.count++; setList(list);')), [
    'react-state-mutated-in-place',
  ]);
});

test('react-list-missing-key resolves named callbacks, array unions and JavaScript files', () => {
  const named = `const renderRow = (row: string) => <li>{row}</li>;
    export const List = ({ rows }: { rows: string[] }) => <ul>{rows.map(renderRow)}</ul>;`;
  assert.deepEqual(ruleIds(named), ['react-list-missing-key']);
  const union = `export const List = ({ rows }: { rows: string[] | number[] }) => <ul>{rows.map((row) => <li>{row}</li>)}</ul>;`;
  assert.deepEqual(ruleIds(union), ['react-list-missing-key']);
  assert.deepEqual(ruleIds(union.replace('string[] | number[]', '[string, number]')), ['react-list-missing-key']);
  const script = `export const List = ({ rows }) => <ul>{rows.map((row) => <li>{row}</li>)}</ul>;`;
  assert.deepEqual(ruleIds(script, 'list.js'), ['react-list-missing-key']);
});

test('react-list-missing-key skips a file that selects a keyless JSX runtime without importing it', () => {
  const solid = `/** @jsxImportSource solid-js */
    export const List = ({ rows }: { rows: string[] }) => <ul>{rows.map((row) => <li>{row}</li>)}</ul>;`;
  assert.deepEqual(ruleIds(solid), []);
});

test('react-async-effect-callback resolves an overloaded function to its async implementation', () => {
  const overloaded = `${reactImport}function load(kind: string): Promise<void>;
function load(kind: number): Promise<void>;
async function load(kind: unknown): Promise<void> { await fetch(String(kind)); }
useEffect(load, []);`;
  assert.deepEqual(ruleIds(overloaded), ['react-async-effect-callback']);
  assert.deepEqual(
    ruleIds(`${reactImport}declare function load(): void;
useEffect(load, []);`),
    [],
  );
});

test('react-list-missing-key anchors a callback from another file at the map call', () => {
  const caller = `export const List = ({ rows }: { rows: string[] }) => <ul>{rows.map(renderRow)}</ul>;`;
  const otherFile = `function renderRow(row: string) {
  return <li>{row}</li>;
}`;
  const findings = withProgram(
    'export {};',
    { ...packages, 'other.tsx': otherFile, 'view.tsx': caller },
    (program) => {
      assert.ok(program.getSourceFiles);
      const sourceFile = program.getSourceFiles().find((file) => file.fileName.endsWith('view.tsx'));
      assert.ok(sourceFile);
      return checkReactBugs(sourceFile, 'view.tsx', program.getTypeChecker());
    },
    // Legacy detection keeps a file without imports or exports a script, so its function is global.
    { ...options, moduleDetection: ts.ModuleDetectionKind.Legacy },
  );
  assert.deepEqual(
    findings.map(({ ruleId, line, column }) => ({ ruleId, line, column })),
    [{ ruleId: 'react-list-missing-key', line: 1, column: caller.indexOf('rows.map') + 1 }],
  );
});

test('react-effect-sets-state-every-render ignores an updater that can return undefined and a shadowed undefined', () => {
  const view = (effect: string) => `${reactImport}export function View() {
    const [items, setItems] = useState<number[] | undefined>(undefined);
    ${effect}
    return null;
  }`;
  const looping = view('useEffect(() => { setItems((previous) => { return [1]; }); });');
  assert.deepEqual(ruleIds(looping), ['react-effect-sets-state-every-render']);
  const bareReturn = view(
    'useEffect(() => { setItems((previous) => { if (previous === undefined) return; return []; }); });',
  );
  assert.deepEqual(ruleIds(bareReturn), []);
  const shadowed = view('const undefined: number[] = []; useEffect(() => { setItems([1]); }, undefined);');
  assert.deepEqual(ruleIds(shadowed), []);
});

test('react-state-mutated-in-place keeps the branches of one if separate', () => {
  const view = (statements: string) => `${reactImport}export function View({ editing }: { editing: boolean }) {
    const [items, setItems] = useState<number[]>([]);
    function update(item: number) {
      ${statements}
    }
    return null;
  }`;
  assert.deepEqual(ruleIds(view('if (editing) items.push(item); else setItems(items);')), []);
  assert.deepEqual(ruleIds(view('items.push(item); if (editing) setItems(items);')), ['react-state-mutated-in-place']);
  assert.deepEqual(ruleIds(view('if (editing) items.push(item); setItems(items);')), ['react-state-mutated-in-place']);
});

test('react-state-mutated-in-place ignores a mutation on a branch that returns before the setter', () => {
  const view = (statements: string) => `${reactImport}export function View({ editing }: { editing: boolean }) {
    const [items, setItems] = useState<number[]>([]);
    function update(item: number) {
      ${statements}
    }
    return null;
  }`;
  assert.deepEqual(ruleIds(view('if (editing) { items.push(item); return; } setItems(items);')), []);
  assert.deepEqual(ruleIds(view('if (editing) { items.push(item); } setItems(items);')), [
    'react-state-mutated-in-place',
  ]);
});

test('react-async-effect-callback anchors a callback from another file at the effect call', () => {
  const caller = `${reactImport}export function View() {\n  useEffect(load, []);\n  return null;\n}`;
  const otherFile = `async function load() {\n  await fetch('/a');\n}\n\n\n\n\n\n\n\n`;
  const findings = withProgram(
    'export {};',
    { ...packages, 'other.tsx': otherFile, 'view.tsx': caller },
    (program) => {
      assert.ok(program.getSourceFiles);
      const sourceFile = program.getSourceFiles().find((file) => file.fileName.endsWith('view.tsx'));
      assert.ok(sourceFile);
      return checkReactBugs(sourceFile, 'view.tsx', program.getTypeChecker());
    },
    { ...options, moduleDetection: ts.ModuleDetectionKind.Legacy },
  );
  assert.deepEqual(
    findings.map(({ ruleId, line, column }) => ({ ruleId, line, column })),
    [{ ruleId: 'react-async-effect-callback', line: 3, column: 3 }],
  );
});

test('react-effect-sets-state-every-render does not count an updater that falls through or a clock read', () => {
  const view = (effect: string) => `${reactImport}export function View() {
    const [items, setItems] = useState<number[] | undefined>(undefined);
    const [stamp, setStamp] = useState(0);
    ${effect}
    return null;
  }`;
  const fallsThrough = view(
    'useEffect(() => { setItems((previous) => { if (previous !== undefined) return []; }); });',
  );
  assert.deepEqual(ruleIds(fallsThrough), []);
  const alwaysNew = view(
    'useEffect(() => { setItems((previous) => { if (previous) { return [1]; } else { return [2]; } }); });',
  );
  assert.deepEqual(ruleIds(alwaysNew), ['react-effect-sets-state-every-render']);
  assert.deepEqual(ruleIds(view('useEffect(() => { setStamp(Date.now()); });')), []);
});

test('react-state-mutated-in-place records a mutation after its call arguments run', () => {
  const view = (statements: string) => `${reactImport}export function View() {
    const [items, setItems] = useState<number[]>([]);
    function update() {
      ${statements}
    }
    return null;
  }`;
  assert.deepEqual(ruleIds(view('items.push((setItems(items), 1));')), []);
  assert.deepEqual(ruleIds(view('items.push(1); setItems(items);')), ['react-state-mutated-in-place']);
});

test('React effect checks do not use the stale initializer of a reassigned callback', () => {
  const source = `
    import React from 'react';
    import { useEffect, useState } from 'react';
    const effect = React.useEffect;
    export function View() {
      const [, setItems] = useState<number[]>([]);
      let load: () => void = async () => {};
      load = () => {};
      let update = () => { setItems([1]); };
      update = () => {};
      useEffect(load, []);
      effect(load as () => void, []);
      effect(update);
      let stable = async () => {};
      { let stable = () => {}; stable = () => {}; }
      effect(stable, []);
      return null;
    }`;
  assert.deepEqual(ruleIds(source), ['react-async-effect-callback']);
});

test('React effect checks preserve the callback supplied before a straight-line reassignment', () => {
  const source = (placement: 'before' | 'after' | 'nested') => {
    const register = 'effect(load, []); effect(update);';
    const replace = 'load = () => {}; update = () => {};';
    const body =
      placement === 'before'
        ? replace + register
        : placement === 'after'
          ? register + replace
          : 'function enter() { ' + register + ' } ' + replace + ' enter();';
    return `
      import React, { useState } from 'react';
      const effect = React.useEffect;
      export function View() {
        const [, setItems] = useState<number[]>([]);
        let load: () => void = async () => {};
        let update = () => { setItems([1]); };
        ${body}
        return null;
      }`;
  };
  assert.deepEqual(ruleIds(source('before')), []);
  assert.deepEqual(ruleIds(source('after')), ['react-async-effect-callback', 'react-effect-sets-state-every-render']);
  assert.deepEqual(ruleIds(source('nested')), []);
});

test('React effect callback writes follow function, redeclaration and shorthand bindings', () => {
  const reports = (declaration: string, write: string, after: boolean) => {
    const register = 'effect(callback, []);';
    return ruleIds(`
      import React from 'react';
      const effect = React.useEffect;
      export function View() {
        ${declaration}
        ${after ? register + write : write + register}
        return null;
      }`);
  };
  for (const [declaration, write] of [
    ['async function callback(): Promise<void> {}', 'callback = () => Promise.resolve();'],
    ['var callback: () => void = async () => {};', 'var callback: () => void = () => {};'],
    ['let callback: () => void = async () => {};', '({ callback } = { callback: () => {} });'],
  ]) {
    assert.deepEqual(reports(declaration, write, false), [], write);
    assert.deepEqual(reports(declaration, write, true), ['react-async-effect-callback'], write);
  }
});

test('React effect checks recognize a hoisted callback before a later direct write', () => {
  const reports = (writeBefore: boolean) => {
    const write = 'callback = () => Promise.resolve();';
    const register = 'effect(callback, []);';
    return ruleIds(`
      import React from 'react';
      const effect = React.useEffect;
      export function View() {
        ${writeBefore ? write + register : register + write}
        async function callback(): Promise<void> {}
        return null;
      }`);
  };
  assert.deepEqual(reports(true), []);
  assert.deepEqual(reports(false), ['react-async-effect-callback']);
});

function mutationReports(statements: string): string[] {
  return ruleIds(`${reactImport}export function View() {
    const [items, setItems] = useState<number[]>([]);
    const [seen, setSeen] = useState(new Set<number>());
    function update(item: number, method: 'push') {
      ${statements}
    }
    return null;
  }`);
}

test('react-state-mutated-in-place sees state through type assertions and non-null assertions', () => {
  for (const statements of [
    '(items as number[]).push(item); setItems(items);',
    'items!.push(item); setItems(items);',
    '(items satisfies number[])[0] = item; setItems(items);',
    '(items![0] as number)++; setItems(items);',
    'const alias = items as number[]; alias.push(item); setItems(items);',
    'items.push(item); setItems(items as number[]);',
    'items.push(item); setItems(items!);',
    '(items.push as (value: number) => number)(item); setItems(items);',
  ])
    assert.deepEqual(mutationReports(statements), ['react-state-mutated-in-place'], statements);
  for (const statements of [
    'const next = [...items] as number[]; next.push(item); setItems(next);',
    'setItems([...(items as number[]), item]);',
  ])
    assert.deepEqual(mutationReports(statements), [], statements);
});

test('react-state-mutated-in-place reads bracket calls with literal method names only', () => {
  for (const statements of [
    "items['push'](item); setItems(items);",
    'items[`push`](item); setItems(items);',
    "items!['push' as const](item); setItems(items);",
    "seen['add'](item); setSeen(seen);",
  ])
    assert.deepEqual(mutationReports(statements), ['react-state-mutated-in-place'], statements);
  for (const statements of [
    'items[method](item); setItems(items);',
    "items['indexOf'](item); setItems(items);",
    "items['slice']()['sort'](); setItems(items);",
  ])
    assert.deepEqual(mutationReports(statements), [], statements);
});

test('react-state-mutated-in-place drops an alias once it is reassigned', () => {
  const copied = 'let alias = items as number[]; alias = [...alias]; alias.push(item); setItems(items);';
  assert.deepEqual(mutationReports(copied), []);
  const restored = 'let alias = items; alias = []; alias = items; alias.push(item); setItems(items);';
  assert.deepEqual(mutationReports(restored), ['react-state-mutated-in-place']);
});

test('react-state-mutated-in-place keeps a reassigned alias inside its branch', () => {
  const quiet = [
    'let alias = [...items]; if (item > 0) { alias = items; } else { alias.push(item); setItems(items); }',
    'let alias = [...items]; if (item > 0) { alias = items; return; } alias.push(item); setItems(items);',
    'const [others] = useState<number[]>([]); let alias; if (item > 0) { alias = items; } else { alias = others; } alias.push(item); setItems(items);',
    'let alias = [...items]; if (item > 0) { alias = items; } alias.push(item); setItems(items);',
    'let alias = [...items]; for (const step of items) { if (step > 0) { alias = items; } alias.push(item); } setItems(items);',
  ];
  for (const statements of quiet) assert.deepEqual(mutationReports(statements), [], statements);
  const flagged = [
    'let alias = [...items]; if (item > 0) { alias = items; alias.push(item); setItems(items); }',
    'let alias = [...items]; if (item > 0) { alias = items; } else { alias = items; } alias.push(item); setItems(items);',
    'const alias = items; if (item > 0) { item += 1; } alias.push(item); setItems(items);',
  ];
  for (const statements of flagged)
    assert.deepEqual(mutationReports(statements), ['react-state-mutated-in-place'], statements);
});

test('react-state-mutated-in-place keeps the receiver a call had before its arguments ran', () => {
  const copied = 'let alias = [...items]; alias.push((alias = items, item)); setItems(items);';
  assert.deepEqual(mutationReports(copied), []);
  const original = 'let alias = items; alias.push((alias = [], item)); setItems(items);';
  assert.deepEqual(mutationReports(original), ['react-state-mutated-in-place']);
});

test('react-state-mutated-in-place does not carry aliases from a loop exit into the loop body', () => {
  for (const jump of ['break', 'continue']) {
    const copied = `let alias = [...items]; for (const step of items) { if (step > 0) { alias = items; ${jump}; } alias.push(item); } setItems(items);`;
    assert.deepEqual(mutationReports(copied), [], jump);
    const mutatedBeforeExit = `for (const step of items) { if (step > 0) { items.push(item); ${jump}; } } setItems(items);`;
    assert.deepEqual(mutationReports(mutatedBeforeExit), ['react-state-mutated-in-place'], jump);
  }
});

test('react-state-mutated-in-place keeps the target a write had before its value ran', () => {
  for (const operator of ['=', '+=']) {
    const copied = `let alias = [...items]; alias[0] ${operator} (alias = items, item); setItems(items);`;
    assert.deepEqual(mutationReports(copied), [], operator);
    const original = `let alias = items; alias[0] ${operator} (alias = [], item); setItems(items);`;
    assert.deepEqual(mutationReports(original), ['react-state-mutated-in-place'], operator);
  }
});

test('react-state-mutated-in-place keeps the target a write had before its computed key ran', () => {
  const copied = 'let alias = [...items]; alias[(alias = items, 0)] = item; setItems(items);';
  assert.deepEqual(mutationReports(copied), []);
  const original = 'let alias = items; alias[(alias = [...items], 0)] = item; setItems(items);';
  assert.deepEqual(mutationReports(original), ['react-state-mutated-in-place']);
});

const mutationRule = ['react-state-mutated-in-place'];

function assertMutationReports(flagged: string[], quiet: string[]) {
  for (const statements of flagged) assert.deepEqual(mutationReports(statements), mutationRule, statements);
  for (const statements of quiet) assert.deepEqual(mutationReports(statements), [], statements);
}

function stateReports(state: string, statements: string): string[] {
  return ruleIds(`${reactImport}export function View() {
    const [items, setItems] = useState${state};
    function update(item: number) {
      ${statements}
    }
    return null;
  }`);
}

test('react-state-mutated-in-place checks the receiver of an array method name', () => {
  for (const statements of ["items['push'](item); setItems(items);", 'items.push(item); setItems(items);'])
    assert.deepEqual(stateReports('({ push: (value: number) => value })', statements), [], statements);
  for (const state of ['<[number, number]>([1, 2])', '(new Uint8Array(4))', '<number[] | undefined>([])'])
    assert.deepEqual(stateReports(state, 'items!.sort(); setItems(items);'), mutationRule, state);
  const untyped = `${reactImport}export function View() {
    const [items, setItems] = useState([]);
    function update() { items['push'](1); setItems(items); }
    return null;
  }`;
  const withoutReactTypes = withProgram(
    'export {};',
    { 'view.tsx': untyped },
    (program) => {
      const sourceFile = program.getSourceFiles?.().find((file) => file.fileName.endsWith('view.tsx'));
      assert.ok(sourceFile);
      return checkReactBugs(sourceFile, 'view.tsx', program.getTypeChecker()).map(({ ruleId }) => ruleId);
    },
    options,
  );
  assert.deepEqual(withoutReactTypes, mutationRule);
});

test('react-state-mutated-in-place resolves a wrapped bracket key on its receiver', () => {
  const call = "['push' as const](item); setItems(items);";
  const custom = '<{ [index: number]: number; push(value: number): number }>({ push: (value: number) => value })';
  assert.deepEqual(stateReports(custom, `items${call}`), []);
  assert.deepEqual(stateReports('<number[]>([])', `items${call}`), mutationRule);
  assert.deepEqual(stateReports('<number[] | undefined>([])', `items!${call}`), mutationRule);
  assert.deepEqual(stateReports('<any>(window.stream)', `items${call}`), mutationRule);
});

test('react-state-mutated-in-place counts only the argument a method calls', () => {
  const push = '(value: any) => items.push(value)';
  const noop = '() => 0';
  assertMutationReports(
    [
      `[item].reduce((total) => (items.push(total), total), 0); setItems(items);`,
      `'a'.replace('a', () => String(items.push(item))); setItems(items);`,
    ],
    [
      `[item].forEach(${noop}, ${push}); setItems(items);`,
      `[item].map(${noop}, ${push}); setItems(items);`,
      `[item].reduce(${noop}, ${push}); setItems(items);`,
      `Array.from(${push}); setItems(items);`,
      `Array.from([item], ${noop}, ${push}); setItems(items);`,
      `'a'.replace(${push}, 'b'); setItems(items);`,
      `({ forEach(now: () => void, later: () => void) { now(); queueMicrotask(later); } } as any).forEach(${noop}, ${push}); setItems(items);`,
    ],
  );
  assert.deepEqual(asyncMutationReports('await load(0).then(undefined, () => { items.push(0); });'), mutationRule);
  for (const statements of [
    'await load(0).catch(() => {}, () => { items.push(0); });',
    'await load(0).finally(() => {}, () => { items.push(0); });',
    'await load(0).then(() => {}, undefined, () => { items.push(0); });',
    'await Promise.all(ids.map((id) => id, (id: number) => load(id).then((row) => { items.push(row); })));',
  ])
    assert.deepEqual(asyncMutationReports(statements), [], statements);
});

test('react-state-mutated-in-place requires a known callback position before an argument spread', () => {
  const push = "() => items['push'](item)";
  const mapper = '(value: number) => value';
  assertMutationReports(
    [
      `Array.from([item], ${push}); setItems(items);`,
      `Array.from([item], ${push}, ...([undefined] as const)); setItems(items);`,
    ],
    [`Array.from(...([[item], ${mapper}] as const), ${push}); setItems(items);`],
  );
});

test('react-state-mutated-in-place skips a logical assignment that cannot write', () => {
  assertMutationReports(
    ['items.length ||= item; setItems(items);', 'items.length &&= item; setItems(items);'],
    ['(items as number[]).length ??= item; setItems(items);'],
  );
  const initialized = stateReports('<{ list?: number[] }>({})', 'items.list ??= []; setItems(items);');
  assert.deepEqual(initialized, mutationRule);
});

test('react-state-mutated-in-place skips length ??= only when the state is known to start as a list', () => {
  const write = 'items.length ??= 1; setItems(items);';
  for (const state of ['<number[]>([])', '([1] as number[])', '(new Uint8Array(1))', '(new Array<number>())'])
    assert.deepEqual(stateReports(state, write), [], state);
  for (const state of ["(JSON.parse('{}') as number[])", '(window.stream as unknown as number[])'])
    assert.deepEqual(stateReports(state, write), mutationRule, state);
  const replaced = `if (item) setItems(JSON.parse('{}')); ${write}`;
  assert.deepEqual(stateReports('<number[]>([])', replaced), mutationRule);
  const reprototype = (name: string) => `Object.setPrototypeOf(${name}, { length: null }); ${write}`;
  for (const statements of [reprototype('items'), `const alias = items; ${reprototype('alias')}`])
    assert.deepEqual(stateReports('(new Uint8Array(1))', statements), mutationRule, statements);
  for (const state of ['<number[]>([1])', '(new Array<number>(1))'])
    assert.deepEqual(stateReports(state, reprototype('items')), [], state);
  assert.deepEqual(stateReports('(new Uint8Array(1))', `setItems(items); items.length ??= 2; ${write}`), []);
  const shadowed = `${reactImport}declare const Array: new () => number[];
    export function View() {
      const [items, setItems] = useState(new Array());
      function update() { ${write} }
      return <button onClick={update} />;
    }`;
  assert.deepEqual(ruleIds(shadowed), mutationRule);
});

test('react-state-mutated-in-place keeps deferred callback mutations out of the caller', () => {
  assertMutationReports(
    [
      "queueMicrotask(() => { items['push'](item); setItems(items); });",
      'items.push(item); setTimeout(() => setItems(items));',
      "[item].forEach((value) => items['push'](value)); setItems(items);",
    ],
    [
      "queueMicrotask(() => { items['push'](item); }); setItems(items);",
      'setTimeout(function () { items.push(item); }, 0); setItems(items);',
      'Promise.resolve().then(() => items.push(item)); setItems(items);',
    ],
  );
});

test('react-state-mutated-in-place captures the receiver before its computed keys run', () => {
  const state = '<number[][]>([])';
  const copy = 'items.map((row) => [...row])';
  const copied = `let alias = ${copy}; alias[(alias = items, 0)]['push'](item); setItems(items);`;
  assert.deepEqual(stateReports(state, copied), []);
  const original = `let alias = items; alias[(alias = ${copy}, 0)]['push'](item); setItems(items);`;
  assert.deepEqual(stateReports(state, original), mutationRule);
});

test('react-state-mutated-in-place runs a for increment after the body', () => {
  const loop = (body: string) => `for (let i = 0; i < 1; i++, alias = items) { ${body} }`;
  assertMutationReports(
    [`let alias = items; ${loop("alias['push'](item);")} setItems(items);`],
    [
      `let alias = [...items]; ${loop("alias['push'](item);")} setItems(items);`,
      // The loop may not run, so what its increment assigns is not known afterwards.
      `let alias = [...items]; ${loop('')} alias.push(item); setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place does not trust an alias set on only one branch', () => {
  const maybe = 'let alias = [...items]; if (item > 0) alias = items;';
  assertMutationReports(
    [
      'let alias = [...items]; if (item > 0) alias = items; else alias = items; if (item <= 0) { alias.push(item); setItems(items); }',
    ],
    [
      `${maybe} alias.push(item); setItems(items);`,
      `${maybe} if (item > 1) { item += 1; } alias.push(item); setItems(items);`,
      `${maybe} if (!(item > 0)) { alias['push'](item); setItems(items); }`,
      `${maybe} if (item > 0) return; alias.push(item); setItems(items);`,
      `${maybe} const second = alias; if (item <= 0) { second.push(item); } setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place ignores a replaced state binding', () => {
  const view = (statements: string) =>
    ruleIds(`${reactImport}export function View() {
      let [items, setItems] = useState<number[]>([]);
      function update(item: number) {
        ${statements}
      }
      return null;
    }`);
  for (const statements of [
    "items['push'](item); items = [...items]; setItems(items);",
    'items = [...items]; items.push(item); setItems(items);',
    'items.push(item); if (item > 0) { items = []; } else { items = [item]; } setItems(items);',
    'items.push(item); if (item > 0) { items = []; } setItems(items);',
  ])
    assert.deepEqual(view(statements), [], statements);
  for (const statements of [
    'items.push(item); setItems(items); items = [];',
    'const original = items; items.push(item); items = []; items = original; setItems(items);',
  ])
    assert.deepEqual(view(statements), mutationRule, statements);
});

function setterReports(keyword: 'const' | 'let' | 'var', statements: string): string[] {
  return ruleIds(`${reactImport}export function View() {
    ${keyword} [items, setItems] = useState<number[]>([]);
    ${statements}
    return null;
  }`);
}

const setterUses = [
  {
    use: "function update(item: number) { items['push'](item); setItems(items); }",
    rule: 'react-state-mutated-in-place',
  },
  { use: 'useEffect(() => { setItems([]); });', rule: 'react-effect-sets-state-every-render' },
];

test('React state checks match a setter binding that is never replaced', () => {
  for (const { use, rule } of setterUses) {
    for (const keyword of ['const', 'let', 'var'] as const)
      assert.deepEqual(setterReports(keyword, use), [rule], `${keyword}: ${use}`);
    for (const unrelated of [
      'const copy = setItems;',
      'function reset(setItems: () => void) { setItems = () => {}; }',
      '{ let setItems = () => {}; setItems = () => {}; }',
    ])
      assert.deepEqual(setterReports('let', `${unrelated} ${use}`), [rule], `${unrelated} ${use}`);
  }
});

test('React state checks skip a setter binding that is replaced', () => {
  for (const { use } of setterUses) {
    for (const replacement of [
      'setItems = () => {};',
      '[setItems] = [() => {}];',
      '({ setItems } = { setItems: () => {} });',
      'for (setItems of []) {}',
      'function replace() { setItems = () => {}; }',
    ])
      assert.deepEqual(setterReports('let', `${replacement} ${use}`), [], `${replacement} ${use}`);
    assert.deepEqual(setterReports('var', `var setItems = () => {}; ${use}`), [], use);
  }
});

test('react-state-mutated-in-place keeps an assigned alias out of paths that may not run it', () => {
  const copy = 'let alias = [...items]; const ready = item > 0;';
  const use = 'alias.push(item); setItems(items);';
  assertMutationReports(
    [
      `${copy} switch (item) { case 1: alias = items; ${use} }`,
      `${copy} ready && ((alias = items), alias.push(item), setItems(items));`,
      `${copy} while (item > 5) { alias = items; ${use} item--; }`,
      `${copy} try { alias = items; alias.push(item); } finally { setItems(items); }`,
      `const alias = items; item > 0 && item--; while (item > 5) item--; ${use}`,
    ],
    [
      `${copy} switch (item) { case 1: alias = items; break; case 2: ${use} }`,
      `${copy} ready && (alias = items); if (!ready) { ${use} }`,
      `${copy} ready || (alias = items); if (ready) { ${use} }`,
      `${copy} const known = ready ? item : undefined; known ?? (alias = items); ${use}`,
      `${copy} while (item > 5) { alias = items; item--; } if (item <= 0) { ${use} }`,
      `${copy} for (; item > 5; item--) alias = items; ${use}`,
      `${copy} for (const step of items) alias = items; ${use}`,
      `${copy} try { alias = items; } catch { ${use} }`,
      `${copy} if (ready) { alias = items; { return; } } ${use}`,
      `${copy} skip: { if (ready) break skip; alias = items; } ${use}`,
      `${copy} (item as any).log?.(alias = items); ${use}`,
      `${copy} [].forEach(() => { alias = items; }); ${use}`,
    ],
  );
});

test('react-state-mutated-in-place keeps what the caller knows when a callback or loop only exits', () => {
  const twoReturns = '[item].map((value) => { if (value > 1) { return 1; } else { return 2; } });';
  const twoJumps = 'for (const step of items) { if (step > 0) { break; } else { continue; } }';
  assertMutationReports(
    [
      `const alias = items; ${twoReturns} alias.push(item); setItems(items);`,
      `items.push(item); ${twoReturns} setItems(items);`,
      `const alias = items; ${twoJumps} alias.push(item); setItems(items);`,
    ],
    [`const alias = [...items]; ${twoReturns} alias.push(item); setItems(items);`],
  );
});

test('react-state-mutated-in-place runs only callbacks of known built-in methods before the setter', () => {
  const push = '(value: any) => items.push(value)';
  assertMutationReports(
    [
      `new Set([item]).forEach(${push}); setItems(items);`,
      `Array.from([item], ${push}); setItems(items);`,
      `[item]['forEach'](${push}); setItems(items);`,
      `new Uint8Array(1).forEach(${push}); setItems(items);`,
      `'a'.replace('a', () => String(items.push(item))); setItems(items);`,
    ],
    [
      `const stream = { map(callback: (value: number) => void) { setTimeout(() => callback(1)); } }; stream.map(${push}); setItems(items);`,
      `function startTransition(callback: () => void) { setTimeout(callback); } startTransition(() => { items['push'](item); }); setItems(items);`,
      `[item].forEach(async (value) => { await null; items['push'](value); }); setItems(items);`,
      `[item].map(function* (value) { items.push(value); }); setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place never runs a callback of a method on a literal empty array', () => {
  const push = '() => { items!.push(item); }';
  assertMutationReports(
    [
      `[1].forEach(${push}); setItems(items);`,
      `[...items].forEach(${push}); setItems(items);`,
      `items.map(${push}); setItems(items);`,
      `const rows: number[] = []; rows.forEach(${push}); setItems(items);`,
      `let rows: number[] = []; rows = [1]; rows.forEach(${push}); setItems(items);`,
      // Only the callback is skipped: a computed key and the other arguments still run.
      `[][(items.push(item), 'forEach') as 'forEach'](() => {}); setItems(items);`,
      `[].reduce(() => 0, items.push(item)); setItems(items);`,
    ],
    [
      `[].forEach(${push}); setItems(items);`,
      `[].forEach(() => items!.push(item)); setItems(items);`,
      `([] as number[])['map'](${push}); setItems(items);`,
      `(([])!).some((${push}) as () => void); setItems(items);`,
      `[].reduce(${push}); setItems(items);`,
      `[].sort(${push}); setItems(items);`,
      `items.push(item); [].forEach(() => { setItems(items); });`,
    ],
  );
  assert.deepEqual(asyncMutationReports('await Promise.all([].map(async () => { items.push(0); }));'), []);
});

test('react-state-mutated-in-place trusts an iteration method name that has no declaration', () => {
  const push = '(value: any) => items.push(value)';
  assertMutationReports(
    [
      `([item] as any).forEach(${push}); setItems(items);`,
      `const rows = JSON.parse('[1]'); rows.forEach(${push}); setItems(items);`,
    ],
    [`const rows = { forEach(callback: (value: number) => void) {} }; rows.forEach(${push}); setItems(items);`],
  );
});

function asyncMutationReports(statements: string): string[] {
  return ruleIds(`${reactImport}declare function load(id: number): Promise<number>;
  export function View() {
    const [items, setItems] = useState<number[]>([]);
    async function update(ids: number[]) {
      ${statements}
      setItems(items);
    }
    return null;
  }`);
}

test('react-state-mutated-in-place counts callbacks the caller waits for', () => {
  const pushLoaded = 'async (id) => { items.push(await load(id)); }';
  const pushRow = '(row) => { items.push(row); }';
  for (const statements of [
    `await Promise.all(ids.map(${pushLoaded}));`,
    `await Promise.allSettled(ids.map(${pushLoaded}));`,
    `await Promise.all([...ids.map(${pushLoaded}), load(0)]);`,
    `await Promise.all(Array.from(ids, ${pushLoaded}));`,
    `await Promise.all(ids.map((id) => load(id).then(${pushRow})));`,
    `await Promise.all([load(0).then(${pushRow})]);`,
    `await load(0).then(${pushRow});`,
    `await (load(0).then(${pushRow}) as Promise<void>);`,
    `await load(0).then(${pushRow}).catch(() => {});`,
    `await load(0).catch(() => { items.push(0); });`,
    `await load(0).finally(async () => { items.push(await load(1)); });`,
    'await (async () => { items.push(await load(0)); })();',
    'await Promise.all(ids.map((id) => (async () => { items.push(await load(id)); })()));',
    'items.push(0); await (async () => { if (ids.length) { return; } else { return; } })();',
    `const tasks = ids.map(${pushLoaded}); await Promise.all(tasks);`,
    `const tasks = ids.map(${pushLoaded}); const rows = await Promise.all(tasks);`,
    `const tasks = ids.map(${pushLoaded}); const rows = await Promise.allSettled(tasks);`,
    `try { const tasks = ids.map(${pushLoaded}); return await Promise.allSettled(tasks); } finally { setItems(items); }`,
    `const tasks = ids.map(${pushLoaded}); await Promise.allSettled(tasks);`,
    `await load(1).then(() => load(2).then(${pushRow}));`,
  ])
    assert.deepEqual(asyncMutationReports(statements), mutationRule, statements);
});

test('react-state-mutated-in-place does not assume unawaited or ignored callbacks have finished', () => {
  const pushLoaded = 'async (id) => { items.push(await load(id)); }';
  const pushRow = '(row) => { items.push(row); }';
  for (const statements of [
    `ids.map(${pushLoaded});`,
    `await ids.map(${pushLoaded});`,
    `await ids.forEach(${pushLoaded});`,
    `Promise.all(ids.map(${pushLoaded}));`,
    `await Promise.race(ids.map(${pushLoaded}));`,
    `await Promise.all(ids.filter(${pushLoaded}));`,
    `load(0).then(${pushRow});`,
    'await setTimeout(() => { items.push(0); });',
    `const ignore = async (callback: unknown) => {}; await ignore(${pushLoaded});`,
    `const ignore = async (work: unknown) => {}; await ignore(load(0).then(${pushRow}));`,
    `const queue = { then(callback: (row: number) => void) {} }; await queue.then(${pushRow});`,
    '(async () => { items.push(await load(0)); })();',
    'await Promise.all(ids.map(async () => { setTimeout(() => items.push(0)); }));',
    `let tasks = ids.map(${pushLoaded}); await Promise.all(tasks);`,
    `const tasks = ids.map(${pushLoaded}); await load(0); await Promise.all(tasks);`,
    `const tasks = ids.map(${pushLoaded}); const first = await load(0), rows = await Promise.all(tasks);`,
    `const tasks = ids.map(${pushLoaded}); Promise.all(tasks);`,
    `const tasks = ids.map(${pushLoaded}); await Promise.race(tasks);`,
    `const tasks = ids.map(${pushLoaded}), other = load(0); await Promise.all(tasks);`,
    `load(1).then(() => load(2).then(${pushRow}));`,
    `await load(1).then(() => { load(2).then(${pushRow}); });`,
    `const retry = async (work: unknown) => {}; await retry(() => load(2).then(${pushRow}));`,
  ])
    assert.deepEqual(asyncMutationReports(statements), [], statements);
});

test('react-state-mutated-in-place keeps a setter quiet when it runs before the next statement waits', () => {
  assert.deepEqual(
    ruleIds(`${reactImport}declare function load(id: number): Promise<number>;
    export function View() {
      const [items, setItems] = useState<number[]>([]);
      async function update(ids: number[]) {
        const tasks = ids.map(async (id) => { items.push(await load(id)); });
        setItems(items);
        await Promise.all(tasks);
      }
      return null;
    }`),
    [],
  );
});

test('react-state-mutated-in-place runs callbacks of React functions imported from React', () => {
  const reports = (statement: string, leadingArguments = '') =>
    ruleIds(`import * as React from 'react';
    import { startTransition, useState, useTransition } from 'react';
    import { flushSync, unstable_batchedUpdates as batched } from 'react-dom';
    export function View() {
      const [items, setItems] = useState<number[]>([]);
      const [, start] = useTransition();
      function update(item: number) {
        ${statement}(${leadingArguments}() => { items.push(item); }); setItems(items);
      }
      return null;
    }`);
  for (const callee of ['startTransition', 'React.startTransition', 'flushSync', 'batched', 'start']) {
    assert.deepEqual(reports(callee), mutationRule, callee);
    assert.deepEqual(reports(callee, '() => {}, '), [], callee);
  }
  assert.deepEqual(reports('queueMicrotask'), []);
});

test('react-state-mutated-in-place trusts state initialized with only null or undefined', () => {
  for (const state of ['(null)', '(undefined)'])
    assert.deepEqual(stateReports(state, 'items.push(item); setItems(items);'), mutationRule, state);
});

test('react-state-mutated-in-place forgets an alias overwritten by destructuring or a compound write', () => {
  const stale = 'let alias = [...items]; alias = items;';
  const use = 'alias.push(item); setItems(items);';
  assertMutationReports(
    [
      `${stale} alias[0] += item; setItems(items);`,
      `${stale} let other; [other] = [item]; ${use}`,
      // The value is read before the name it is assigned to is forgotten.
      `${stale} alias = alias; ${use}`,
    ],
    [
      `${stale} [alias] = [[]]; ${use}`,
      `${stale} ({ list: alias } = { list: [] as number[] }); ${use}`,
      `${stale} ({ alias } = { alias: [] as number[] }); ${use}`,
      `${stale} alias &&= [...items]; ${use}`,
      // Whether `||=` and `??=` assign depends on the value, so the alias is no longer trusted.
      `${stale} alias ||= [...items]; ${use}`,
      `${stale} alias ??= [...items]; ${use}`,
      `${stale} for (alias of [[0]]) { alias.push(item); } setItems(items);`,
      `${stale} for ([alias] of [[[0]]]) { alias.push(item); } setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place does not trust an alias that another function assigns', () => {
  const stale = 'let alias = items; const reset = () => { alias = []; };';
  const use = 'alias.push(item); setItems(items);';
  assertMutationReports(
    [
      `let alias = items; const read = () => alias.length; read(); ${use}`,
      `const alias = items; const run = (work: () => void) => work(); run(() => {}); ${use}`,
      `let alias = items; { const reset = () => { let alias = [0]; alias = []; }; reset(); } ${use}`,
    ],
    [
      // Withheld whether or not the helper runs, so calls never have to be followed.
      `${stale} ${use}`,
      `${stale} alias.push(item); reset(); setItems(items);`,
      `${stale} reset(); ${use}`,
      `let alias = items; function reset() { [alias] = [[]]; } reset(); ${use}`,
      `let alias = items; const store = { reset() { alias = []; } }; store.reset(); ${use}`,
      `${stale} const run = (work: () => void) => work(); run(reset); ${use}`,
      `let alias = items; (() => { alias = []; })(); ${use}`,
    ],
  );
});

function symbolLookups(source: string): number {
  let lookups = 0;
  withProgram(
    'export {};',
    { ...packages, 'view.tsx': source },
    (program) => {
      const sourceFile = program.getSourceFiles?.().find((file) => file.fileName.endsWith('view.tsx'));
      assert.ok(sourceFile);
      const countingChecker = new Proxy(program.getTypeChecker(), {
        get(checker, property) {
          const member = Reflect.get(checker, property);
          if (typeof member !== 'function') return member;
          return (...args: unknown[]) => {
            if (property === 'getSymbolAtLocation') lookups++;
            return Reflect.apply(member, checker, args);
          };
        },
      });
      checkReactBugs(sourceFile, 'view.tsx', countingChecker);
    },
    options,
  );
  return lookups;
}

// Quadratic work would roughly quadruple the lookups when the input doubles.
function assertLinearLookups(sourceOfSize: (size: number) => string) {
  const smaller = symbolLookups(sourceOfSize(50));
  const larger = symbolLookups(sourceOfSize(100));
  assert.ok(smaller > 0);
  assert.ok(larger < smaller * 2.5, `${smaller} lookups grew to ${larger}`);
}

test('react-state-mutated-in-place resolves symbols in proportion to the number of helpers', () => {
  assertLinearLookups((helperCount) => {
    const helpers = Array.from(
      { length: helperCount },
      (_, index) => `function step${index}() { let alias = items; alias = items; step${(index + 1) % helperCount}(); }`,
    ).join('\n');
    return `${reactImport}export function View() {
      const [items, setItems] = useState<number[]>([]);
      ${helpers}
      return null;
    }`;
  });
});

test('react-state-mutated-in-place classifies each step of a promise chain once', () => {
  const sourceOfSize = (stepCount: number) => {
    // One step per line: a single very long line reads as minified, and the file would be skipped.
    const steps = '\n.then((row) => { items.push(row); return row; })'.repeat(stepCount);
    return `${reactImport}declare function load(id: number): Promise<number>;
    export function View() {
      const [items, setItems] = useState<number[]>([]);
      async function update() { await load(0)${steps}; setItems(items); }
      return null;
    }`;
  };
  assert.deepEqual(ruleIds(sourceOfSize(100)), ['react-state-mutated-in-place']);
  assertLinearLookups(sourceOfSize);
});

test('react-state-mutated-in-place carries mutations between cases only by falling through', () => {
  const inSwitch = (cases: string) => `switch (item) { ${cases} }`;
  assertMutationReports(
    [
      inSwitch('case 1: items.push(item); case 2: setItems(items);'),
      inSwitch('case 1: items.push(item); if (item > 1) break; case 2: setItems(items);'),
      inSwitch('case 1: items.push(item); setItems(items); break;'),
      `${inSwitch('case 1: items.push(item); break; default: break;')} setItems(items);`,
      `items.push(item); ${inSwitch('case 1: break; case 2: setItems(items);')}`,
    ],
    [
      inSwitch('case 1: items.push(item); break; case 2: setItems(items);'),
      inSwitch('case 1: { items.push(item); break; } default: setItems(items);'),
      inSwitch('case 1: items.push(item); return; case 2: setItems(items);'),
      inSwitch('case 1: items.push(item); if (item > 0) break; case 2: setItems(items);'),
    ],
  );
});

test('react-state-mutated-in-place carries a conditional fallthrough only when a case label allows it', () => {
  const inSwitch = (cases: string) => `switch (item) { ${cases} case 9: setItems(items); }`;
  const push = 'items.push(item);';
  assertMutationReports(
    [
      inSwitch(`case 1: ${push} if (item > 1) break;`),
      inSwitch(`case 1: case 2: ${push} if (item > 1) break;`),
      inSwitch(`case 1: ${push} if (item === 1) {} else break;`),
      inSwitch(`case 1: ${push} if (items.length > 3) break;`),
    ],
    [
      inSwitch(`case 1: ${push} if (item === 1) break;`),
      inSwitch(`case 1: ${push} if (item !== 1) {} else { break; }`),
      inSwitch(`case 1: ${push} if (item > 0) { break; } else { return; }`),
      // No label decides these, so the mutation is not carried.
      inSwitch(`default: ${push} if (item > 1) break;`),
      inSwitch(`case 1: ${push} if (item % 2) break;`),
    ],
  );
});

test('react-state-mutated-in-place follows only the switch and guard paths that can run together', () => {
  const guarded = (clauses: string) => `switch (item) { ${clauses} case 9: setItems(items); }`;
  for (const push of ['items.push(item);', "(items!['push' as const] as (value: number) => number)(item);"]) {
    const selector = `(${push.slice(0, -1)}, 1)`;
    const exits = (body: string) => `switch (item) { case 0: ${push} ${body} default: break; } setItems(items);`;
    assertMutationReports(
      [
        // A selector has run before any later body, `default` included.
        `switch (item) { case ${selector}: break; case 2: setItems(items); }`,
        `switch (item) { default: setItems(items); break; case ${selector}: break; }`,
        exits('break;'),
        exits('if (item) return; break;'),
        `try { switch (item) { case 0: ${push} return; } } finally { setItems(items); }`,
        `try { switch (item) { case 0: ${push} throw item; } } catch {} setItems(items);`,
        `items.forEach(() => { switch (item) { case 0: ${push} return; } }); setItems(items);`,
        guarded(`case 1: ${push} case 2: if (item === 2) break;`),
        guarded(`case 1: case 2: ${push} if (item === 1) break;`),
        guarded(`case 1: ${push} case 2: ${push} if (item === 1) break;`),
        `const flag = item > 0; if (flag) ${push} if (flag) setItems(items);`,
        `let flag = item > 0; if (flag) ${push} flag = false; if (!flag) setItems(items);`,
        `if (item) ${push} item.toFixed(); ${push} if (!item) setItems(items);`,
        `if (item) ${push} item.toFixed(); if (item) setItems(items);`,
        `if (item) ${push} if (!method) setItems(items);`,
        `for (const flag of [true, false]) { if (flag) ${push} if (!flag) setItems(items); }`,
      ],
      [
        `switch (0 as number) { case 0: case ${selector}: setItems(items); }`,
        exits('return;'),
        exits('case 1: return;'),
        guarded(`case 1: ${push} case 2: if (item === 1) break;`),
        guarded(`case 1: case 2: ${push} if (item === 1) break; if (item === 2) break;`),
        `if (item) ${push} if (!item) setItems(items);`,
        `if (item) ${push} item.toFixed(); if (!item) setItems(items);`,
        `if (item) ${push} setTimeout(() => { ${push} }); if (!item) setItems(items);`,
        `if (!item) { ${push} } if (item) { setItems(items); }`,
        `if (item) {} else { ${push} } if (item) setItems(items);`,
      ],
    );
  }
});

test('react-state-mutated-in-place keeps what both guard outcomes hold across three adjacent ifs', () => {
  const push = 'items.push(item);';
  assertMutationReports(
    [
      `if (item) ${push} if (!item) ${push} if (item) setItems(items);`,
      `if (item) ${push} if (!item) ${push} if (!item) setItems(items);`,
      `if (item) ${push} if (item) item.toFixed(); else ${push} if (item) setItems(items);`,
      `if (item) ${push} if (item) item.toFixed(); else ${push} if (!item) setItems(items);`,
    ],
    [
      `if (item) ${push} if (!item) item.toFixed(); if (!item) setItems(items);`,
      `if (!item) ${push} if (item) item.toFixed(); if (item) setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place does not decide a case guard from an imported binding', () => {
  const reports = (declaration: string, files?: Record<string, string>) =>
    ruleIds(
      `${reactImport}${declaration}
    export function View() {
      const [items, setItems] = useState<number[]>([]);
      function update() {
        switch (mode) { case 1: items.push(1); advance(); if (mode === 2) break; case 2: setItems(items); }
      }
      return null;
    }`,
      'view.tsx',
      files,
    );
  assert.deepEqual(reports("import { mode, advance } from './mode.js';"), []);
  const live = { 'mode.ts': 'export let mode: number = 1; export function advance(): void { mode = 2; }' };
  assert.deepEqual(reports("import { mode, advance } from './mode.js';", live), []);
  assert.deepEqual(reports('declare const mode: number; declare function advance(): void;'), mutationRule);
  const modules = {
    'mode.ts': 'export const mode: number = 1; export function advance(): void {}',
    'barrel.ts': "export { mode, advance } from './mode.js';",
  };
  for (const origin of ['./mode.js', './barrel.js'])
    assert.deepEqual(reports(`import { mode, advance } from '${origin}';`, modules), mutationRule, origin);
});

test('react-state-mutated-in-place keeps an alias assigned by a case selector that must run', () => {
  const copy = 'let alias = [...items];';
  const assigning = (label: number) => `case ((alias = items), ${label}): alias.push(item); setItems(items);`;
  assertMutationReports(
    [`${copy} switch (item) { ${assigning(1)} }`, `${copy} switch (0 as number) { case 1: break; ${assigning(0)} }`],
    [`${copy} switch (0 as number) { case 0: ${assigning(1)} }`],
  );
});

test('react-state-mutated-in-place applies awaited callback changes after the wait', () => {
  const push = "() => { items['push'](1); }";
  const later = `Promise.resolve().then(${push})`;
  for (const statements of [
    `await Promise.all([${later}]);`,
    `await load(0).then(${push}).then(() => {});`,
    `try { await Promise.all([${later}]); } catch {}`,
  ])
    assert.deepEqual(asyncMutationReports(statements), mutationRule, statements);
  // `asyncMutationReports` always ends with a setter call; these must not have that one.
  const reports = (statements: string) =>
    ruleIds(`${reactImport}declare function load(id: number): Promise<number>;
    export function View() {
      const [items, setItems] = useState<number[]>([]);
      async function update() { ${statements} }
      return null;
    }`);
  for (const statements of [
    `await Promise.all([${later}]).then(() => { setItems(items); });`,
    `try { await Promise.allSettled([${later}]); await load(0); } catch { setItems(items); }`,
    `items.push(0); try { await Promise.all([Promise.reject(0), ${later}]); } catch { setItems(items); }`,
    // The setter here runs in the step after the change, and the code after the wait has none.
    `await load(0).then(() => { items.push(0); }).then(() => { setItems(items); });`,
  ])
    assert.deepEqual(reports(statements), mutationRule, statements);
  for (const statements of [
    `await Promise.all([${later}, (setItems(items), Promise.resolve())]);`,
    `await Promise.all([${later}, load(0).then(() => { setItems(items); })]);`,
    `try { await Promise.all([Promise.reject(0), ${later}]); } catch { setItems(items); }`,
    `await Promise.all([Promise.reject(0), ${later}]).catch(() => { setItems(items); });`,
    `await Promise.all([Promise.reject(0), ${later}]).then(() => {}, () => { setItems(items); });`,
  ])
    assert.deepEqual(reports(statements), [], statements);
});

// For a function with no setter call besides those in `statements`.
function updateReports(statements: string): string[] {
  return ruleIds(`${reactImport}declare function load(id: number): Promise<number>;
  export function View() {
    const [items, setItems] = useState<number[]>([]);
    async function update() { ${statements} }
    return null;
  }`);
}

test('react-state-mutated-in-place applies what a started async callback changes before it first waits', () => {
  const inAll = (work: string) => `await Promise.all([${work}, (setItems(items), Promise.resolve())]);`;
  const mapped = (body: string) => inAll(`...[1].map(async (id) => ${body})`);
  const push = "items['push'](id);";
  for (const statements of [
    mapped(`{ ${push} await load(id); }`),
    mapped("{ const next = items['push'](id); await load(next); }"),
    mapped("items['push'](id)"),
    inAll("(async () => { items['push'](0); await load(0); })()"),
    `try { await Promise.all([Promise.reject(0), ...[1].map(async (id) => { ${push} })]); } catch { setItems(items); }`,
    // The callback's own setter call is reported once, although its change is also applied to the caller.
    `await Promise.all([1].map(async (id) => { ${push} setItems(items); await load(id); }));`,
  ])
    assert.deepEqual(updateReports(statements), mutationRule, statements);
  for (const statements of [
    mapped(`{ await load(id); ${push} }`),
    mapped("{ items['push'](await load(id)); }"),
    mapped(`{ if (id) await load(id); ${push} }`),
    mapped(`{ for (const row of [id]) await load(row); ${push} }`),
    inAll("load(0).then(async () => { items['push'](0); })"),
  ])
    assert.deepEqual(updateReports(statements), [], statements);
});

test('react-state-mutated-in-place gives a catch what has changed wherever its try can throw', () => {
  const all = 'await Promise.all([load(0).then(() => { items.push(0); })]);';
  const inTry = (work: string) => `try { ${work} } catch { setItems(items); }`;
  const afterTry = (work: string) => `try { ${work} } catch {} setItems(items);`;
  for (const statements of [
    inTry(`${all} await load(2);`),
    inTry(`if (items.length) { ${all} } else { ${all} } await load(2);`),
    inTry('await load(1).catch(() => { items.push(1); }); await load(2);'),
    inTry('await load(1).then(undefined, () => { items.push(1); }); await load(2);'),
    inTry('if (items.length) { items.push(1); throw new Error(); }'),
    inTry('for (const row of [1, 2]) { await load(row); items.push(row); }'),
    inTry('await load(1).then(() => { items.push(1); throw new Error(); });'),
    inTry(`${all} for (const row of [1]) { if (row) return; else return; } await load(2);`),
    'try { if (items.length) { items.push(1); throw new Error(); } } catch {} setItems(items);',
    inTry(`items.push(1); await load(2);`),
    inTry(`${all} items.push(1); await load(2);`),
    inTry(`items.push(1); ${all} await load(2);`),
    inTry(`${all} try { items.push(1); } finally {} await load(2);`),
    inTry(`${all} if (items.length) items.push(1); await load(2);`),
    inTry(`if (items.length) { ${all} } else { items.push(1); } await load(2);`),
    inTry(`${all} [1].forEach(() => { items.push(1); }); await load(2);`),
    inTry(`${all} await (async () => { items.push(1); await load(1); })(); await load(2);`),
    inTry(`${all} await (async () => { await load(1); items.push(1); })(); await load(2);`),
    inTry(`${all} await (async () => { await load(1); items.push(1); })(); await Promise.reject(2);`),
    inTry(`${all} await load(1).then(() => items.push(1)); await Promise.reject(2);`),
    inTry(`${all} await load(1).then(() => { items.push(1); }).then(() => {}); await load(2);`),
    inTry(`${all} await load(1).then(() => load(2).then(() => { items.push(1); })); await load(2);`),
    inTry(`${all} await (async () => { await load(1).then(() => { items.push(1); }); })(); await load(2);`),
    inTry(`${all} await (async () => { await (async () => { await load(1); items.push(1); })(); })(); await load(2);`),
    afterTry(all),
    afterTry(`if (items.length) { ${all} }`),
    // The second promise can reject, but the change made after the first wait is already certain.
    `${all} try { await Promise.all([Promise.reject(0)]); } catch {} setItems(items);`,
  ])
    assert.deepEqual(updateReports(statements), mutationRule, statements);
  for (const statements of [
    afterTry(`if (items.length) { ${all} return; }`),
    afterTry(`setTimeout(async () => { ${all} }, 10);`),
    inTry(all),
    inTry('await load(1).then(() => { items.push(1); });'),
    inTry('await load(1).catch(() => { items.push(1); });'),
    inTry(`setTimeout(() => { items.push(1); }); await load(2);`),
    inTry(`await Promise.all([Promise.reject(0), load(0).then(() => { items.push(0); })]);`),
    inTry('if (items.length) { items.push(1); return; } await load(2);'),
    inTry('load(1).then(() => { items.push(1); }); await load(2);'),
    inTry('load(1).then(() => { items.push(1); }); await Promise.reject(2);'),
    inTry('(async () => { await load(1); items.push(1); })(); await load(2);'),
    inTry('await (async () => { setTimeout(() => { items.push(1); }); await load(1); })(); await load(2);'),
    inTry('await (async () => { load(1).then(() => { items.push(1); }); })(); await load(2);'),
    inTry('await Promise.all([Promise.reject(0), load(1).then(() => { items.push(1); })]);'),
    inTry('await Promise.all([Promise.reject(0), (async () => { await load(1); items.push(1); })()]);'),
    inTry('await Promise.all([Promise.reject(0), (async () => { await load(1).then(() => { items.push(1); }); })()]);'),
    inTry('await (async () => { await Promise.all([Promise.reject(0), load(1).then(() => { items.push(1); })]); })();'),
    'try { if (items.length) { items.push(1); await load(1); return; } } catch { return; } setItems(items);',
  ])
    assert.deepEqual(updateReports(statements), [], statements);
});

test('react-state-mutated-in-place follows a wrapped first promise step into the next one', () => {
  const first = "load(0).then((() => { items['push'](1); }) as () => void)";
  const setter = '() => { setItems(items); }';
  for (const statements of [`await ${first}.then(${setter});`, `await (${first} as Promise<void>).then(${setter});`])
    assert.deepEqual(updateReports(statements), mutationRule, statements);
  for (const statements of [
    `await ${first}.catch(${setter});`,
    `await (${first} as Promise<void>).then(undefined, ${setter});`,
    `await Promise.all([${first}, load(1).then(${setter})]);`,
  ])
    assert.deepEqual(updateReports(statements), [], statements);
});

test('react-state-mutated-in-place does not trust a state binding rebound before a deferred read', () => {
  const reports = (statements: string) =>
    ruleIds(`${reactImport}export function View() {
      let [items, setItems] = useState<number[]>([]);
      function update() { ${statements} }
      return null;
    }`);
  const push = "items['push'](1);";
  const deferred = 'queueMicrotask(() => setItems(items));';
  assert.deepEqual(reports(`${push} ${deferred}`), mutationRule);
  for (const statements of [
    `${push} ${deferred} items = [];`,
    `queueMicrotask(() => { ${push} setItems(items); }); items = [];`,
    `const reset = () => { items = []; }; ${push} ${deferred} reset();`,
  ])
    assert.deepEqual(reports(statements), [], statements);
});

test('React state checks treat a later replacement in a shared loop as possibly earlier', () => {
  const body = "if (item === 1) { items['push'](1); setItems(items); }";
  for (const loop of ['for (let i = 0; i < 2; i++)', 'while (item < 2)'])
    assert.deepEqual(
      setterReports('let', `function update(item: number) { ${loop} { ${body} setItems = () => {}; } }`),
      [],
      loop,
    );
  assert.deepEqual(
    setterReports('let', `function update(item: number) { for (;;) { ${body} break; } setItems = () => {}; }`),
    mutationRule,
  );
});

test('react-state-mutated-in-place runs iteration callbacks on untyped state', () => {
  const reports = (initial: string) =>
    withProgram(
      'export {};',
      {
        'view.jsx': `import { useState } from 'react';
          export function View() {
            const [items, setItems] = useState(${initial});
            function update() { items.forEach(() => { items.push(1); }); setItems(items); }
            return null;
          }`,
      },
      (program) => {
        const sourceFile = program.getSourceFiles?.().find((file) => file.fileName.endsWith('view.jsx'));
        assert.ok(sourceFile);
        return checkReactBugs(sourceFile, 'view.jsx', program.getTypeChecker()).map(({ ruleId }) => ruleId);
      },
      options,
    );
  // The receiver needs an element, or the callback never runs.
  assert.deepEqual(reports('[1]'), mutationRule);
  assert.deepEqual(reports("JSON.parse('[1]')"), mutationRule);
  assert.deepEqual(reports('window.stream'), mutationRule);
});

test('React state checks keep a setter call that runs before a later replacement in its block', () => {
  const replace = 'setItems = () => {};';
  const update = (body: string) => `function update(item: number) { ${body} }`;
  const mutation = 'items.push(item); setItems(items);';
  assert.deepEqual(setterReports('let', update(`${mutation} ${replace}`)), mutationRule);
  assert.deepEqual(setterReports('let', update(`if (item > 0) { ${mutation} } ${replace}`)), mutationRule);
  for (const body of [
    `items.push(item); ${replace} setItems(items);`,
    `items.push(item); const later = () => setItems(items); ${replace} later();`,
    `${mutation} if (item > 0) ${replace}`,
  ])
    assert.deepEqual(setterReports('let', update(body)), [], body);
  assert.deepEqual(setterReports('let', `useEffect(() => { setItems([]); ${replace} });`), [
    'react-effect-sets-state-every-render',
  ]);
  assert.deepEqual(setterReports('let', `useEffect(() => { setItems([]); }); ${replace}`), []);
});

test('React effect checks skip a mutable callback declared in another script file', () => {
  const reports = (declaration: string) =>
    withProgram(
      'export {};',
      {
        ...packages,
        'globals.ts': declaration,
        'writer.ts': 'load = () => Promise.resolve();',
        'view.tsx': `${reactImport}useEffect(load, []);`,
      },
      (program) => {
        const sourceFile = program.getSourceFiles?.().find((file) => file.fileName.endsWith('view.tsx'));
        assert.ok(sourceFile);
        return checkReactBugs(sourceFile, 'view.tsx', program.getTypeChecker()).map(({ ruleId }) => ruleId);
      },
      { ...options, moduleDetection: ts.ModuleDetectionKind.Legacy },
    );
  assert.deepEqual(reports('var load: () => Promise<void> = async () => {};'), []);
  assert.deepEqual(reports('const load = async () => {};'), ['react-async-effect-callback']);
});

test('react-state-mutated-in-place needs a built-in array method on a numerically indexed receiver', () => {
  const custom = '<{ [index: number]: number; push: (value: number) => number }>({ push: (value) => value })';
  for (const statements of ['items.push(item); setItems(items);', "items['push'](item); setItems(items);"]) {
    assert.deepEqual(stateReports(custom, statements), [], statements);
    for (const state of ['<readonly number[] | number[]>([])', '<[number] | number[]>([1])', '<any>([])'])
      assert.deepEqual(stateReports(state, statements), mutationRule, `${state}: ${statements}`);
  }
  const mixedLists = '(Math.random() ? new Uint8Array(1) : [1])';
  assert.deepEqual(stateReports(mixedLists, 'items.sort(); setItems(items);'), mutationRule);
});

test('react-state-mutated-in-place skips a logical assignment that the initial boolean makes a no-op', () => {
  const reports = (initial: string, statement: string, type = '{ flag: boolean }') =>
    stateReports(`<${type}>(${initial})`, `${statement} setItems(items);`);
  for (const target of ['items.flag', "items['flag']", "items['flag' as const]", "items[('flag')]", "items['flag'!]"]) {
    const or = `${target} ||= true;`;
    const and = `${target} &&= false;`;
    assert.deepEqual(reports('{ flag: true }', or), [], or);
    assert.deepEqual(reports('{ flag: false }', and), [], and);
    assert.deepEqual(reports('{ flag: false }', or), mutationRule, or);
    assert.deepEqual(reports('{ flag: true }', and), mutationRule, and);
    // A declared or asserted type does not show what the state holds.
    assert.deepEqual(reports("JSON.parse('{}')", or, '{ flag: true }'), mutationRule, or);
    assert.deepEqual(reports("JSON.parse('{}') as { flag: true }", or, '{ flag: true }'), mutationRule, or);
    assert.deepEqual(reports(`JSON.parse('{"flag":true}')`, and, '{ flag: false }'), mutationRule, and);
  }
  assert.deepEqual(reports('{ flag: true }', 'items.flag ||= true; items.flag ??= true;'), []);
  // An assignment that does run ends the proof for the others.
  assert.deepEqual(reports('{ flag: true }', 'items.flag &&= false; items.flag ||= true;'), mutationRule);
  assert.deepEqual(reports('{ flag: true }', "items['other' as 'flag'] ||= true;"), mutationRule);
});

test('react-state-mutated-in-place does not trust an untyped method that the file assigns', () => {
  const push = "() => items['push'](item)";
  const queue = "const queue = JSON.parse('[1]');";
  const deferred = '(callback: () => void) => queueMicrotask(callback)';
  assertMutationReports(
    [
      `${queue} queue.forEach(${push}); setItems(items);`,
      `${queue} queue.map = ${deferred}; queue.forEach(${push}); setItems(items);`,
      `${queue} const other = JSON.parse('[]'); other.forEach = ${deferred}; queue.forEach(${push}); setItems(items);`,
      `([item] as any).forEach(${push}); setItems(items);`,
    ],
    [
      `${queue} queue.forEach = ${deferred}; queue.forEach(${push}); setItems(items);`,
      `${queue} queue['forEach'] = ${deferred}; queue['forEach'](${push}); setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place reads which logical assignment an initial literal skips', () => {
  const reports = (value: string, operator: string) =>
    stateReports(`<{ count: unknown }>({ count: ${value} })`, `items.count ${operator} item; setItems(items);`);
  const cases = [
    { operator: '||=', opposite: '&&=', values: ['1', '-1', '1n', "'done'", '`done`', 'true'] },
    { operator: '&&=', opposite: '||=', values: ['0', '-0', '0n', "''", 'false', 'null', 'undefined'] },
  ];
  for (const { operator, opposite, values } of cases) {
    for (const value of values) {
      assert.deepEqual(reports(value, operator), [], `${value} ${operator}`);
      assert.deepEqual(reports(value, opposite), mutationRule, `${value} ${opposite}`);
    }
    assert.deepEqual(reports('item', operator), mutationRule, operator);
  }
});

test('react-state-mutated-in-place follows const aliases of an object whose method the file assigns', () => {
  const push = "() => items['push'](item)";
  const names = "const queue = JSON.parse('[1]'); const alias = queue; const nested = alias;";
  const run = (name: string) => `${name}.forEach(${push}); setItems(items);`;
  const assign = (name: string) => `${name}.forEach = (callback: () => void) => queueMicrotask(callback);`;
  assertMutationReports(
    [
      `${names} ${run('nested')}`,
      `${names} const other = JSON.parse('[]'); ${assign('other')} ${run('alias')}`,
      `${names} { const alias = JSON.parse('[]'); ${assign('alias')} } ${run('queue')}`,
      `let queue = JSON.parse('{}'); const alias = queue; queue = JSON.parse('[1]'); ${assign('alias')} ${run('queue')}`,
      `const queue = JSON.parse('[1]'); let alias = queue; alias = JSON.parse('[]'); ${assign('alias')} ${run('queue')}`,
      `const first: any = second; const second: any = first; ${run('second')}`,
    ],
    [
      `${names} ${assign('alias')} ${run('queue')}`,
      `${names} ${assign('queue')} ${run('alias')}`,
      `${names} ${assign('nested')} ${run('queue')}`,
      `${names} ${assign('queue')} ${run('nested')}`,
      `const queue = JSON.parse('{}'); const alias = queue as any; ${assign('alias')} ${run('queue')}`,
      `const first: any = second; const second: any = first; ${assign('first')} ${run('first')}`,
    ],
  );
});

test('react-state-mutated-in-place skips ??= only on a literal property the state is known to hold', () => {
  const reports = (initial: string, statements = '', type = '{ count: 1 }') =>
    stateReports(`<${type}>(${initial})`, `${statements} items.count ??= 1; setItems(items);`);
  for (const value of ['1', '0', '-1', '0n', "''", "'done'", '`done`', 'true', 'false'])
    assert.deepEqual(reports(`{ count: ${value} }`, '', '{ count: unknown }'), [], value);
  for (const initial of ['{ count: null, count: 1 } as const', "{ ...JSON.parse('{}'), count: 1 }"])
    assert.deepEqual(reports(initial), [], initial);
  assert.deepEqual(stateReports('({ count: 1 })', "(items as { count: 1 })['count'] ??= 1; setItems(items!);"), []);

  for (const initial of [
    "JSON.parse('{}')",
    '{} as { count: 1 }',
    '{ count: null! }',
    '{ count: undefined! }',
    '{ count: item }',
    '{ count: 1, count: null! }',
    "{ count: 1, ...JSON.parse('{}') }",
    "{ count: 1, [String('count')]: null }",
    '{ count: 1, set count(next) {} }',
    '() => ({ count: 1 })',
  ])
    assert.deepEqual(reports(initial), mutationRule, initial);

  for (const statements of [
    "if (item) setItems(JSON.parse('{}'));",
    'setItems({ count: 1 });',
    'register(setItems);',
    'register(items);',
    'const alias = items;',
    'const box = { items };',
    'items.count = null!;',
    'delete (items as { count?: 1 }).count;',
    'Object.assign(items, patch);',
    'register(() => items);',
  ])
    assert.deepEqual(reports('{ count: 1 }', statements), mutationRule, statements);

  assert.deepEqual(stateReports('({ count: 1 })', '(items as any).other ??= 1; setItems(items);'), mutationRule);
});

test('react-state-mutated-in-place keeps a ??= proof only through reads that cannot change the property', () => {
  // The use runs after the setter, so it is reported only when it ends the proof for the next run's logical assignment.
  const reports = (state: string, use: string, write = 'items.count ??= 1;') =>
    stateReports(state, `${write} setItems(items); ${use}`);
  const data = '<{ count?: number | null }>({ count: 1 })';
  for (const read of ['const current = items.count;', "const current = items['count'];"])
    assert.deepEqual(reports(data, read), [], read);
  assert.deepEqual(stateReports(data, 'const current = items.count; items.count ??= 1; setItems(items);'), []);
  for (const use of [
    'items.count = null;',
    'delete items.count;',
    '[items.count] = [null];',
    'const clear = (value: { count?: number | null }) => { value.count = null; }; clear(items);',
  ])
    assert.deepEqual(reports(data, use), mutationRule, use);
  const rest = '[...items.count] = [item];';
  assert.deepEqual(reports('<{ count: number | number[] }>({ count: 0 })', rest, 'items.count &&= 1;'), mutationRule);
  const getter = `({
    stored: 1 as number | null,
    get count(): number | null { const next = this.stored; this.stored = null; return next; },
    set count(next: number | null) { this.stored = next; },
  })`;
  assert.deepEqual(reports(getter, 'const current = items.count;'), mutationRule);

  const typed =
    "<{ length: number | null; [index: number]: number; forEach: Uint8Array['forEach'] }>(new Uint8Array(1))";
  const write = 'items.length ??= 1;';
  const reads =
    "const size = items.length; const first = items[0]; const again = items['0']; const far = items[4294967296];";
  assert.deepEqual(reports(typed, reads, write), []);
  for (const use of [
    "Object.defineProperty(items, 'length', { value: null, writable: true });",
    'Object.setPrototypeOf(items, { length: null });',
    "items.forEach((value, index, list) => { Object.defineProperty(list, 'length', { value: null, writable: true }); });",
  ])
    assert.deepEqual(reports(typed, use, write), mutationRule, use);
});

test('react-state-mutated-in-place keeps a logical assignment proof through a primitive sibling read', () => {
  const checked = (state: string, use: string) => stateReports(state, `${use} items.count ??= 2; setItems(items);`);
  const data = '({ count: 1 as number | null, label: "ready" })';
  assert.deepEqual(checked(data, 'const label = items.label;'), []);
  assert.deepEqual(checked(data, "const label = items['label'];"), []);
  assert.deepEqual(checked(data, 'items.label = "later";'), mutationRule);
  assert.deepEqual(checked(data, 'register(items);'), mutationRule);
  const getter = '({ count: 1 as number | null, get label() { this.count = null; return "ready"; } })';
  assert.deepEqual(checked(getter, 'const label = items.label;'), mutationRule);
});

test('React state checks keep a setter that a logical assignment cannot replace', () => {
  for (const { use, rule } of setterUses) {
    for (const keyword of ['let', 'var'] as const) {
      for (const write of ['setItems ||= () => {};', 'setItems ??= () => {};', '(setItems as any) ||= () => {};'])
        assert.deepEqual(setterReports(keyword, `${write} ${use}`), [rule], `${keyword}: ${write} ${use}`);
      for (const write of [
        'setItems &&= () => {};',
        'setItems = undefined as any; setItems ||= () => {};',
        'setItems = undefined as any; setItems ??= () => {};',
      ])
        assert.deepEqual(setterReports(keyword, `${write} ${use}`), [], `${keyword}: ${write} ${use}`);
    }
  }
});

test('react-state-mutated-in-place sees a wrapped inline callback of a known method', () => {
  const push = '() => items.push(item)';
  const type = '(value: number) => void';
  for (const callback of [`(${push}) as ${type}`, `((${push}))`, `(${push})!`, `(${push}) satisfies ${type}`])
    assertMutationReports(
      [`items.forEach(${callback}); setItems(items);`],
      [`setTimeout(${callback}, 10); setItems(items);`],
    );
});

test('react-state-mutated-in-place follows a promise returned from a block-bodied callback', () => {
  const chain = 'load(id).then((row) => { items.push(row); })';
  const all = (callback: string) => `await Promise.all(ids.map(${callback}));`;
  for (const statements of [
    all(`(id) => { return ${chain}; }`),
    all(`function (id) { return (${chain}); }`),
    all(`((id: number) => { return ${chain}; }) as (id: number) => Promise<void>`),
    'await load(0).then(() => { return load(1).then((row) => { items.push(row); }); });',
  ])
    assert.deepEqual(asyncMutationReports(statements), mutationRule, statements);
  for (const statements of [
    all(`(id) => { ${chain}; }`),
    all(`(id) => { ${chain}; return load(id); }`),
    all(`(id) => { return void ${chain}; }`),
    all(`(id) => { return (${chain}, id); }`),
    all(`(id) => { return [${chain}]; }`),
    all(`(id) => { function start() { return ${chain}; } start(); }`),
    all(`function* (id) { return ${chain}; }`),
    `ids.map((id) => { return ${chain}; });`,
    `await Promise.all(ids.reduce((total, id) => { return ${chain}; }, null as any));`,
  ])
    assert.deepEqual(asyncMutationReports(statements), [], statements);
});

test('react-state-mutated-in-place gives a catch a switch arm change only when that arm can reach it', () => {
  const all = 'await Promise.all([load(0).then(() => { items.push(0); })]);';
  const choose = (clauses: string) => `switch (items.length) { ${clauses} }`;
  const inTry = (work: string) => `try { ${work} await load(2); } catch { setItems(items); }`;
  for (const statements of [
    inTry(choose(`case 1: ${all} break; default: ${all}`)),
    inTry(choose(`case 1: ${all}`)),
    inTry(choose('case 1: items.push(1); throw new Error();')),
    inTry(choose(`case 1: items.push(1); return; default: ${all}`)),
    inTry(choose(`case 1: items.push(1); break; default: ${all}`)),
    inTry(choose(`case 1: ${all} break; default: items.push(1);`)),
    inTry(`${all} ${choose('case 1: items.push(1); break;')}`),
    inTry(choose(`case 1: items.push(1); case 2: break; default: ${all}`)),
    inTry(choose(`case 1: ${all} case 2: items.push(1);`)),
    inTry(`${all} ${choose('case 1: items.push(1); if (items.length > 1) break; return;')}`),
    inTry(`for (const row of [1]) { ${all} ${choose('case 1: items.push(row); continue;')} }`),
    inTry(`items.push(1); ${choose(`default: ${all}`)}`),
    `try { ${choose(`default: ${all}`)} } catch {} setItems(items);`,
  ])
    assert.deepEqual(updateReports(statements), mutationRule, statements);
  for (const statements of [
    inTry(choose('case 1: items.push(1); return;')),
    inTry(choose('case 1: { items.push(1); return; }')),
    inTry(choose('case 1: items.push(1); case 2: return;')),
    // Nothing can throw after the first arm's change, and the other arm rejects before its sibling runs.
    `try { ${choose('case 1: items.push(1); break; default: await Promise.all([Promise.reject(0), load(1).then(() => { items.push(2); })]);')} } catch { setItems(items); }`,
  ])
    assert.deepEqual(updateReports(statements), [], statements);
});

test('react-state-mutated-in-place ignores a rebinding that follows the setter in the same deferred call', () => {
  const reports = (statements: string) =>
    ruleIds(`${reactImport}export function View() {
      let [items, setItems] = useState<number[]>([]);
      function update(item: number) { ${statements} }
      return null;
    }`);
  const mutation = 'items.push(1); setItems(items);';
  const deferred = (body: string) => `queueMicrotask(() => { ${body} });`;
  for (const statements of [
    deferred(`${mutation} items = [];`),
    deferred(`if (item > 0) { ${mutation} } items = [];`),
    deferred(`for (const row of [1, 2]) { ${mutation} } items = [];`),
  ])
    assert.deepEqual(reports(statements), mutationRule, statements);
  for (const statements of [
    deferred(`items = []; ${mutation} items = [];`),
    deferred(`${mutation} items = [];`) + ' items = [];',
    deferred('items = [];') + deferred(`${mutation} items = [];`),
    deferred(`${mutation} ${deferred('items = [];')} items = [];`),
    deferred(`for (const row of [1, 2]) { ${mutation} items = []; }`),
    `for (const row of [1, 2]) ${deferred(`${mutation} items = [];`)}`,
  ])
    assert.deepEqual(reports(statements), [], statements);
});

test('react-state-mutated-in-place follows the target of a jump inside a switch case', () => {
  // Nothing has changed the state before the switch, so only the tested jump can carry the change to the setter.
  const reports = (work: string) => updateReports(`const kind = await load(1); ${work} setItems(items);`);
  const choose = (clause: string) => `switch (kind) { case 1: items.push(1); ${clause} }`;
  const inRows = (clause: string) => `rows: for (const row of [1]) { ${choose(clause)} }`;
  for (const statements of [
    `outer: { ${choose('inner: { break outer; } return;')} }`,
    `outer: { ${choose('for (;;) { break outer; } return;')} }`,
    `outer: { ${choose('switch (kind) { default: break outer; } return;')} }`,
    `outer: ${choose('break outer;')}`,
    inRows('for (;;) { continue rows; } return;'),
    inRows('switch (row) { default: continue; } return;'),
  ])
    assert.deepEqual(reports(statements), mutationRule, statements);
  for (const statements of [
    choose('inner: { break inner; } return;'),
    choose('inner: for (;;) { switch (kind) { default: break inner; } } return;'),
    choose('for (;;) { break; } return;'),
    choose('for (const row of [1]) { continue; } return;'),
    choose('switch (kind) { default: break; } return;'),
  ])
    assert.deepEqual(reports(statements), [], statements);
});

test('react-state-mutated-in-place carries a switch change only to the catch its throw reaches', () => {
  const reports = (work: string) => updateReports(`const kind = await load(1); ${work}`);
  const failing = 'switch (kind) { case 1: items.push(1); throw new Error(); }';
  const inTry = (work: string) => `try { ${work} } catch { setItems(items); }`;
  for (const statements of [
    inTry(failing),
    `try { ${inTry(failing)} } catch {}`,
    inTry(`try { ${failing} } finally {}`),
    inTry(`try { await load(2); } catch { ${failing} }`),
    // The inner `catch` consumes the throw, but the change is still there when the later wait rejects.
    inTry(`try { ${failing} } catch {} await load(2);`),
  ])
    assert.deepEqual(reports(statements), mutationRule, statements);
  for (const statements of [
    inTry(`try { ${failing} } catch {}`),
    inTry(`try { ${failing} } catch { return; } await load(2);`),
    inTry(`setTimeout(() => { ${failing} }); await load(2);`),
    inTry('switch (kind) { case 1: if (kind) throw new Error(); items.push(1); return; }'),
    `${inTry('await load(2);')} ${failing}`,
  ])
    assert.deepEqual(reports(statements), [], statements);
});

test('react-state-mutated-in-place does not trust a typed array method that the file assigns', () => {
  const work = 'const work: number[] = [1];';
  const assign = (name: string) => `${name}.forEach = (callback: () => void) => queueMicrotask(callback);`;
  const run = "work.forEach(() => items['push'](item)); setItems(items);";
  assertMutationReports(
    [`${work} ${run}`, `${work} const other: number[] = [1]; ${assign('other')} ${run}`],
    [`${work} ${assign('work')} ${run}`, `${work} const alias = work; ${assign('alias')} ${run}`],
  );
});

test('react-state-mutated-in-place checks method overrides on the full receiver path', () => {
  const work = 'const work = { first: { rows: [1] }, second: { rows: [1] } };';
  const run = "work.first.rows.forEach(() => items['push'](item)); setItems(items);";
  assertMutationReports(
    [
      `${work} ${run}`,
      `${work} work.second.rows.forEach = () => {}; ${run}`,
      `${work} work.first.rows.forEach = () => {}; work.first.rows = [1]; ${run}`,
      `${work} const other = { first: { rows: [1] } }; other.first.rows.forEach = () => {}; ${run}`,
    ],
    [
      `${work} work.first.rows.forEach = () => {}; ${run}`,
      `${work} const alias = work; alias['first'].rows['forEach'] = () => {}; ${run}`,
    ],
  );
});

test('react-state-mutated-in-place reads the called method before assignments in its arguments', () => {
  const override = 'work.forEach = () => {}';
  const nested = 'work.rows.forEach = () => {}';
  assertMutationReports(
    [
      `const work = [1]; work.forEach(() => items.push(item), (${override})); setItems(items);`,
      `const work = { rows: [1] }; work.rows.forEach(() => {}, (${nested})); work.rows = [1];
        work.rows.forEach(() => items.push(item)); setItems(items);`,
    ],
    [
      `const work = [1]; ${override}; work.forEach(() => items.push(item), (${override})); setItems(items);`,
      `const work = [1]; work.forEach(() => {}, (${override})); work.forEach(() => items.push(item)); setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place preserves a method override across repeated calls', () => {
  const loop = (setup: string, body: string, receiver: string) => `
    ${setup}
    for (let i = 0; i < 2; i++) {
      ${body}
      ${receiver}.forEach(() => { if (i === 1) items.push(item); }, (${receiver}.forEach = () => {}));
    }
    setItems(items);
  `;
  assertMutationReports(
    [
      loop('', 'const work = [1];', 'work'),
      loop('', 'const work = { rows: [1] };', 'work.rows'),
      loop('const work = { rows: [1] };', 'work.rows = [1];', 'work.rows'),
    ],
    [loop('const work = [1];', '', 'work'), loop('const work = { rows: [1] };', '', 'work.rows')],
  );
});

test('react-state-mutated-in-place counts a mutation on the first pass before an argument override takes effect', () => {
  assert.deepEqual(
    mutationReports(
      'const work = [1]; for (let i = 0; i < 2; i++) { work.forEach(() => items.push(1), (work.forEach = () => {})); } setItems(items);',
    ),
    mutationRule,
  );
});

test('react-state-mutated-in-place orders inline receiver replacements around the method override and call', () => {
  const work = 'const work = { first: { rows: [1] } };';
  const override = 'work.first.rows.forEach = () => {};';
  const replace = 'work.first.rows = [1];';
  const run = 'work.first.rows.forEach(() => items.push(item)); setItems(items);';
  assertMutationReports(
    [`${work} ${override} ${replace} ${run}`],
    [
      `${work} ${replace} ${override} ${run}`,
      `${work} ${override} ${run} ${replace}`,
      `${work} ${override} ${replace} ${override} ${run}`,
      `${work} ${override} const restore = () => { ${replace} }; ${run}`,
    ],
  );
});

test('react-state-mutated-in-place keeps a conditional method override until a replacement is proven', () => {
  const work = 'const work = { rows: [1] };';
  const override = 'work.rows.forEach = () => {};';
  const replace = 'work.rows = [1];';
  const run = 'work.rows.forEach(() => items.push(item)); setItems(items);';
  assertMutationReports(
    [`${work} if (item) { ${override} } ${replace} ${run}`, `${work} ${override} if (item) { ${replace} ${run} }`],
    [
      `${work} ${replace} if (item) { ${override} } ${run}`,
      `${work} if (item) { ${override} } const restore = () => { ${replace} }; ${run}`,
    ],
  );
});

test('react-state-mutated-in-place keeps a ??= proof through a parenthesized setter', () => {
  const reports = (statements: string) =>
    stateReports('({ count: 1 })', `items.count ??= 1; ${statements} setItems(items);`);
  for (const call of ['(setItems)(items);', '((setItems))((items));']) assert.deepEqual(reports(call), [], call);
  assert.deepEqual(reports('(setItems)({ count: item });'), mutationRule);
  assert.deepEqual(reports('register((setItems));'), mutationRule);
});

test('react-state-mutated-in-place does not take a getter result for part of state', () => {
  const getter = '({ get rows() { return [{ id: 0 }]; } })';
  const data = '({ rows: [{ id: 0 }] })';
  for (const write of [
    "items.rows['push']({ id: item });",
    "items['rows' as const].push({ id: item });",
    'items.rows[0] = { id: item };',
    'items.rows[0].id++;',
  ]) {
    assert.deepEqual(stateReports(getter, `${write} setItems(items);`), [], write);
    assert.deepEqual(stateReports(data, `${write} setItems(items);`), mutationRule, write);
  }
  // Writing a member that has an accessor pair still changes the object that holds it.
  const accessor = '({ stored: 0, get count() { return this.stored; }, set count(next) { this.stored = next; } })';
  assert.deepEqual(stateReports(accessor, 'items.count = item; setItems(items);'), mutationRule);
});

test('react-state-mutated-in-place resolves a proven computed key before attributing a getter result', () => {
  const write = "const key = 'rows'; items[key].push(item); setItems(items);";
  assert.deepEqual(stateReports('({ get rows() { return [0]; } })', write), []);
  assert.deepEqual(stateReports('({ rows: [0] })', write), mutationRule);
  assert.deepEqual(stateReports('({ data: [0], get rows() { return this.data; } })', write), mutationRule);
  const sequence = "items[(String(item), 'rows')].push(item); setItems(items);";
  assert.deepEqual(stateReports('({ get rows() { return [0]; } })', sequence), []);
  assert.deepEqual(stateReports('({ rows: [0] })', sequence), mutationRule);
  const choose = "const key = item ? 'rows' : 'data'; items[key].push(item); setItems(items);";
  assert.deepEqual(stateReports('({ data: [0], get rows() { return [0]; } })', choose), []);
});

test('react-state-mutated-in-place follows proven computed keys through dictionary index signatures', () => {
  const reads = [
    ['<Record<string, number[]>>({ rows: [0] })', "const key = 'rows';"],
    ['<Record<number, number[]>>({ 1: [0] })', 'const key = 1;'],
  ];
  for (const [state, key] of reads)
    assert.deepEqual(stateReports(state, `${key} items[key].push(item); setItems(items);`), mutationRule, state);
});

test('react-state-mutated-in-place needs a built-in collection method', () => {
  for (const name of ['Map', 'Set', 'WeakMap', 'WeakSet']) {
    const source = (declaration: string) => `${reactImport}export function View() {
      ${declaration}
      const [items, setItems] = useState(new ${name}<any, any>());
      function update() { items['delete']({}); setItems(items); }
      return null;
    }`;
    assert.deepEqual(ruleIds(source('')), mutationRule, name);
    assert.deepEqual(ruleIds(source(`class ${name}<Key, Value> { delete(key: object) {} }`)), [], `local ${name}`);
  }
});

test('react-state-mutated-in-place trusts an undeclared collection method only on a built-in type', () => {
  const calls = ["items['clear']();", "items['clear' as const]();", 'items.clear();'];
  const reports = (declaration: string, call: string) =>
    ruleIds(`${reactImport}${declaration}
    export function View() {
      const [items, setItems] = useState(new Map());
      function update() { ${call} setItems(items); }
      return null;
    }`);
  const indexed = '{ [key: string]: () => void; constructor() { this.clear = () => {}; } }';
  for (const call of calls) {
    assert.deepEqual(reports(`class Map ${indexed}`, call), [], call);
    assert.deepEqual(reports('', call), mutationRule, call);
    assert.deepEqual(reports('declare global { interface Map<K, V> { extra?: V } }', call), mutationRule, call);
    // An inherited method is still the built-in one.
    assert.deepEqual(reports('class Map extends globalThis.Map {}', call), mutationRule, call);
  }
});

test('react-state-mutated-in-place reads through a getter that returns a stored property', () => {
  const writes = ["items.rows['push'](item);", 'items.rows.push(item);', 'items.rows[0] = item;', 'items.rows[0]++;'];
  const reports = (state: string, write: string) => stateReports(state, `${write} setItems(items);`);
  for (const write of writes) {
    for (const state of [
      '({ stored: [0], get rows() { return this.stored; } })',
      "({ stored: [0], get rows(): number[] { return this['stored']!; } })",
    ])
      assert.deepEqual(reports(state, write), mutationRule, `${state}: ${write}`);
    for (const state of [
      '({ get rows() { return [0]; } })',
      '({ stored: [0], get rows() { return this.stored.slice(); } })',
      '({ stored: [0], get rows() { return item ? this.stored : []; } })',
      '({ stored: [0], get rows() { if (item) return []; return this.stored; } })',
      '({ get stored() { return [0]; }, get rows() { return this.stored; } })',
      "({ stored: [0], ...(JSON.parse('{}') as { other?: number }), get rows(): number[] { return this.stored; } })",
    ])
      assert.deepEqual(reports(state, write), [], `${state}: ${write}`);
  }
});

// A `let` state binding, so statements can rebind it; they hold the only setter calls.
function rebindableReports(statements: string): string[] {
  return ruleIds(`${reactImport}declare function load(id: number): Promise<number>;
  export function View() {
    let [items, setItems] = useState<number[]>([]);
    async function update() { ${statements} }
    return null;
  }`);
}

function assertRebindableReports(flagged: string[], quiet: string[]) {
  for (const statements of flagged) assert.deepEqual(rebindableReports(statements), mutationRule, statements);
  for (const statements of quiet) assert.deepEqual(rebindableReports(statements), [], statements);
}

test('react-state-mutated-in-place gives finally only what holds however its promise settles', () => {
  const push = "() => { items['push'](1); }";
  const setter = '() => { setItems(items); }';
  const all = `Promise.all([load(0).then(${push}), new Promise<void>(() => {})])`;
  assertRebindableReports(
    [
      `items['push'](1); await load(0).finally(${setter});`,
      `await (async () => { items['push'](1); await load(0); })().finally(${setter});`,
      `await load(0).then(${push}).then(${setter});`,
      `await load(0).finally(${push}); setItems(items);`,
    ],
    [`await ${all}.finally(${setter});`, `await load(0).then(${push}).finally(${setter});`],
  );
});

test('react-state-mutated-in-place reads a captured binding after an async invocation suspends', () => {
  const push = "items['push'](1);";
  const replace = '(items = [], Promise.resolve())';
  const inAll = (body: string) => `${push} await Promise.all([(async () => { ${body} })(), ${replace}]);`;
  assertRebindableReports(
    [
      inAll('setItems(items); await 0;'),
      inAll('if (load) setItems(items); await 0;'),
      inAll('await setItems(items);'),
      `${push} await (async () => { await 0; setItems(items); })();`,
    ],
    [
      inAll('await 0; setItems(items);'),
      inAll('for (const id of [1, 2]) { setItems(items); await load(id); }'),
      inAll(`await 0; await (async () => { setItems(items); })();`),
    ],
  );
});

test('react-state-mutated-in-place evaluates every call operand before an invoked callback', () => {
  const push = "() => items['push'](1)";
  assertRebindableReports(
    [
      `[1].forEach(${push}); setItems(items);`,
      `[1].forEach(${push}, items); setItems(items);`,
      `[1].forEach(() => { setItems(items); }, items['push'](1));`,
      `await (async (_: void) => { setItems(items); })(void items['push'](1));`,
    ],
    [`[1].forEach(${push}, setItems(items));`, `await (async (_: void) => { items['push'](1); })(setItems(items));`],
  );
});

test('react-state-mutated-in-place lets an await settle only what it waits for', () => {
  const stuck = "new Promise<void>(() => {}).then(() => { items['push'](1); })";
  const done = "load(0).then(() => { items['push'](1); })";
  const waiting = '(await 0, setItems(items), Promise.resolve())';
  assertRebindableReports(
    [
      `await Promise.all([${done}, ${waiting}]); setItems(items);`,
      `await Promise.all([(await ${done}, setItems(items), 1)]);`,
      `const tasks = [${done}]; await Promise.all(tasks); setItems(items);`,
    ],
    [`await Promise.all([${stuck}, ${waiting}]);`, `await Promise.all([${stuck}, (await load(1), setItems(items))]);`],
  );
});

test('react-state-mutated-in-place checks the reference the first setter argument held', () => {
  const swap = "items['push'](1); const original = items; items = [];";
  assertRebindableReports(
    ["items['push'](1); setItems(items, ...((items = []), [] as const));", "setItems(items, items['push'](1));"],
    [`${swap} setItems(items, ...((items = original), [] as const));`],
  );
});

test('react-state-mutated-in-place keeps what a promise chain surely ran however it settles', () => {
  const push = '() => { items.push(1); }';
  const setter = '() => { setItems(items); }';
  const afterFinally = (callback: string) => `await load(0).finally(${callback}).finally(${setter});`;
  assertRebindableReports(
    [
      afterFinally(push),
      afterFinally('() => items.push(1)'),
      afterFinally('() => { items.push(1); load(1); }'),
      afterFinally('() => { const next = 1; items.push(next); }'),
      afterFinally('() => { items.push(0); items.push(1); }'),
      afterFinally('async () => { items.push(1); await 0; }'),
      `await load(0).finally(${push}).then(() => {}).finally(${setter});`,
      `await load(0).finally(${push}).catch(${setter});`,
      `await Promise.resolve().then(${push}).finally(${setter});`,
    ],
    [
      afterFinally('() => { if (load) items.push(1); }'),
      afterFinally('() => load && items.push(1)'),
      afterFinally('() => { throw 1; items.push(1); }'),
      afterFinally('() => { load(1); items.push(1); }'),
      afterFinally('() => { const next = load(1); items.push(1); }'),
      afterFinally('() => items.push(load(1))'),
      `const fail = (): never => { throw 1; }; await load(0).finally(() => { fail(); items.push(1); }).catch(${setter});`,
      afterFinally('async () => { await 0; items.push(1); }'),
      afterFinally('function* () { items.push(1); }'),
      `await Promise.resolve(load(0)).then(${push}).finally(${setter});`,
      `await Promise.resolve().then(() => load(1)).then(${push}).finally(${setter});`,
      `await Promise.all([load(0).finally(${push}), new Promise<void>(() => {})]).finally(${setter});`,
    ],
  );
});

test('react-state-mutated-in-place keeps what an async finally callback ran before it waited', () => {
  const chain = (body: string) => `await load(0).finally(async () => ${body}).finally(() => { setItems(items); });`;
  assertRebindableReports(
    [
      chain('(items.push(1), await load(1))'),
      chain('await (items.push(1), load(1))'),
      chain('await items.push(1)'),
      chain('{ await items.push(1) }'),
      chain('{ (items.push(1), await Promise.reject(0)); }'),
      chain('{ const next = await items.push(1); }'),
      chain('{ return await items.push(1); }'),
    ],
    [
      chain('{ await load(1); items.push(1); }'),
      chain('{ load(1); await items.push(1); }'),
      chain('{ const next = await load(1), size = items.push(1); }'),
      chain('{ if (load) await items.push(1); }'),
      chain('(await load(1), items.push(1))'),
      chain('items.push(await load(1))'),
      chain('(load(1), items.push(1), await load(1))'),
      chain('(load && items.push(1), await load(1))'),
    ],
  );
});

test('react-state-mutated-in-place follows aliases a finally callback assigns for itself', () => {
  const setter = '() => { setItems(items); }';
  const chain = (body: string) => `await load(0).finally(() => { ${body} }).finally(${setter});`;
  assertRebindableReports(
    [
      chain('const alias = items; alias.push(1);'),
      chain('let alias: number[]; alias = items; alias.push(1);'),
      chain('const first = items, alias = first; alias.push(1);'),
    ],
    [
      chain('let alias = items; alias = [...items]; alias.push(1);'),
      chain('let alias = items; [alias] = [[0]]; alias.push(1);'),
      chain('let alias = items; const kept = [(alias = [])]; alias.push(1);'),
      chain('const alias = items; load(1); alias.push(1);'),
      chain('const alias = items; const throwing = { get x() { throw 0; } }; const value = throwing.x; alias.push(1);'),
      chain('const alias = items; const throwing = { get x() { throw 0; } }; alias.push(throwing.x);'),
      `let alias: number[] = []; await load(0).finally(() => { alias = items; }).finally(() => { alias.push(1); }).finally(${setter});`,
      `let alias = items; await load(0).finally(() => { alias = []; }).finally(() => { alias.push(1); }).finally(${setter});`,
    ],
  );
});

test('react-state-mutated-in-place ends what a finally callback surely ran at destructuring', () => {
  const chain = (callback: string) => `await load(0).finally(${callback}).finally(() => { setItems(items); });`;
  const body = (statements: string) => chain(`() => { ${statements} }`);
  const aliased = (write: string) => body(`let alias = items; ${write} alias.push(1);`);
  assertRebindableReports(
    [
      aliased('const x = 1;'),
      body('items.push(1); const { x = load(1) } = {} as { x?: Promise<number> };'),
      body('let alias = items; alias.push(1); const [x = (alias = [])] = [] as number[][];'),
      body('const size = items.push(1), { length } = [0];'),
      chain('(first: unknown) => items.push(1)'),
    ],
    [
      aliased('const { x = (alias = []) } = {} as { x?: number[] };'),
      aliased('const [x = (alias = [])] = [] as number[][];'),
      aliased('const { [String((alias = []))]: x } = {} as Record<string, number>;'),
      aliased('let x: unknown; ({ x = (alias = []) } = {} as { x?: number[] });'),
      aliased('let x: unknown; [x = (alias = [])] = [] as number[][];'),
      body('const { x = load(1) } = {} as { x?: Promise<number> }; items.push(1);'),
      body('const [x] = null as any; items.push(1);'),
      body('let x: unknown; ({ x } = null as any); items.push(1);'),
      chain('({ x }: any) => { items.push(1); }'),
      chain('(x: unknown = load(1)) => items.push(1)'),
    ],
  );
});

test('react-state-mutated-in-place keeps mutations before a destructuring declaration reads its pattern', () => {
  const chain = (body: string) => `await load(0).finally(async () => { ${body} }).finally(() => { setItems(items); });`;
  assertRebindableReports(
    [
      chain('const { length } = (items.push(1), items);'),
      chain('const [first] = (items.push(1), null as any);'),
      chain('const { length } = (items.push(1), await load(1) as any);'),
    ],
    [
      chain('const [first] = (load(1), items.push(1), items);'),
      chain('const [first] = (await load(1), items.push(1), items);'),
      chain('const [first = items.push(1)] = [0];'),
      chain('const [first] = null as any, size = items.push(1);'),
    ],
  );
});

test('react-state-mutated-in-place distinguishes finally setter writes from getter reads', () => {
  const initial = `({
    stored: 0,
    get count(): number { throw 0; },
    set count(value: number) { this.stored = value; },
    get nested(): { count: number } { throw 0; },
    get key(): 'count' { throw 0; },
  })`;
  const reports = (write: string) =>
    stateReports(
      initial,
      `async function write() {
      await Promise.resolve().finally(() => { ${write} }).finally(() => { setItems(items); });
    }`,
    );
  for (const write of ['items.count = 1;', "(items['count']) = 1;"])
    assert.deepEqual(reports(write), mutationRule, write);
  for (const write of [
    'items.count += 1;',
    'items.count = items.count;',
    'items.nested.count = 1;',
    'items[items.key] = 1;',
  ])
    assert.deepEqual(reports(write), [], write);
});

test('react-state-mutated-in-place stops the guaranteed finally prefix after invoking a property setter', () => {
  const chain = (property: string, body: string) =>
    `const other = ${property}; await load(0).finally(() => { ${body} }).finally(() => { setItems(items); });`;
  const accessor = '{ get x() { return 0; }, set x(value: number) { throw 0; } }';
  assertRebindableReports(
    [chain('{ x: 0 }', 'other.x = 1; items.push(1);'), chain(accessor, 'items.push(1); other.x = 1;')],
    [
      chain(accessor, 'other.x = 1; items.push(1);'),
      chain(accessor, "const next = (other['x'] = 1) + 1; items.push(next);"),
    ],
  );
});

test('react-state-mutated-in-place retains assignment operand effects before a throwing setter', () => {
  const reports = (write: string) =>
    stateReports(
      '({ a: 0, b: 0 })',
      `const other = { get x() { return 0; }, set x(value: number) { throw 0; } };
      async function write() {
        await Promise.resolve().finally(() => { ${write} }).finally(() => { setItems(items); });
      }`,
    );
  assert.deepEqual(reports('items.a = ((items.b = 1), (other.x = 1));'), mutationRule);
  assert.deepEqual(reports('const value = ((items.b = 1), (other.x = 1));'), mutationRule);
  assert.deepEqual(reports('other.x = (items.b = 1);'), mutationRule);
  assert.deepEqual(reports('items.a = ((other.x = 1), (items.b = 1));'), []);
  assert.deepEqual(reports('items.a = (other.x = 1);'), []);
});

test('react-state-mutated-in-place checks only reachable short-circuit operands before a finally mutation', () => {
  const chain = (expression: string) =>
    `const fail = (): never => { throw 0; };
    await load(0).finally(() => { items.push((${expression}) as unknown as number); }).finally(() => { setItems(items); });`;
  assertRebindableReports([chain('false && fail()')], [chain('true && fail()')]);
});

test('react-state-mutated-in-place skips fulfillment callbacks on a known rejected promise', () => {
  const chain = (start: string) => `await ${start}.then(() => { items['push'](1); }).catch(() => {}); setItems(items);`;
  assertFlowReports([chain('Promise.resolve()'), chain('load(0)')], [chain('Promise.reject(0)')]);
});

test('react-state-mutated-in-place checks only fields that run when a class is declared', () => {
  assertFlowReports(
    [
      "class Evaluated { static size = items['push'](1); } setItems(items);",
      "class Evaluated { [String(items['push'](1))] = 0; } setItems(items);",
    ],
    ["class Unused { size = items['push'](1); } setItems(items);"],
  );
});

test('react-state-mutated-in-place forwards synchronous callback throws only to exceptional paths', () => {
  const each = (body: string, list = '[1]') => `${list}.forEach(() => { ${body} });`;
  const push = "items['push'](1);";
  assertFlowReports(
    [
      `try { ${each(`${push} throw 0;`)} } catch { setItems(items); }`,
      `${each(`${push} return;`)} setItems(items);`,
      `${push} ${each('throw 0;', '[]')} setItems(items);`,
    ],
    [
      `${each(`${push} throw 0;`)} setItems(items);`,
      `${push} ${each('throw 0;')} setItems(items);`,
      `${each(`if (kind) { ${push} throw 0; }`)} setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place excludes deferred callback writes from finally completion', () => {
  const push = "items['push'](1);";
  assertFlowReports(
    [
      `try {} finally { ${push} } setItems(items);`,
      `try {} finally { queueMicrotask(() => { ${push} setItems(items); }); }`,
    ],
    [`try {} finally { queueMicrotask(() => { ${push} }); } setItems(items);`],
  );
});

test('react-state-mutated-in-place evaluates local instance fields at construction', () => {
  const declaration = "class Local { size = items['push'](1); }";
  assertFlowReports(
    [`${declaration} new Local(); setItems(items);`, `${declaration} if (kind) { new Local(); setItems(items); }`],
    [
      `${declaration} setItems(items); new Local();`,
      `${declaration} new Local(setItems(items));`,
      `${declaration} setItems(items);`,
      `new Local(); ${declaration} setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place does not move a forEach receiver failure past its callback', () => {
  const getItem = 'const getItem = (): never => { throw 0; };';
  const caught = (body: string) => `${getItem} try { ${body} } catch { setItems(items); }`;
  assertFlowReports(
    [
      caught('[1].forEach(() => { items[0] = 1; throw 0; });'),
      caught("items['push'](1); [getItem()].forEach(() => {});"),
    ],
    [
      caught('[getItem()].forEach(() => { items[0] = 1; });'),
      caught('[1].forEach(() => { items[0] = 1; }, getItem());'),
    ],
  );
});

test('react-state-mutated-in-place ignores what a caller rebinds after awaiting an async invocation', () => {
  const push = 'items.push(1);';
  const suspended = '(async () => { await 0; setItems(items); })()';
  assertRebindableReports(
    [
      `${push} await ${suspended}; items = [];`,
      `${push} await (${suspended} as Promise<void>); items = [];`,
      `${push} await (async () => { await ${suspended}; items = []; })();`,
    ],
    [
      `await ${suspended}; items = [];`,
      `${push} ${suspended}; items = [];`,
      `${push} await (${suspended}, (items = []));`,
      `${push} await Promise.all([${suspended}, (items = [])]);`,
      `${push} await Promise.all([(async () => { await ${suspended}; })(), (items = [])]);`,
      `${push} for (const id of [1, 2]) { items = [id]; await ${suspended}; }`,
    ],
  );
});

test('react-state-mutated-in-place orders rebindings around a suspended invocation the caller awaits', () => {
  const push = 'items.push(1);';
  const later = '(async () => { await 0; setItems(items); })()';
  const all = `await Promise.all([load(0), ${later}])`;
  assertRebindableReports(
    [
      `${push} await (async () => { setItems(items); await 0; })(); items = [];`,
      `${push} await Promise.all([(async () => { setItems(items); await 0; })(), (items = [])]);`,
      `await (async () => { ${push} await 0; setItems(items); items = []; })();`,
      `${push} ${all}; items = [];`,
      `${push} await Promise.allSettled([${later}] as const); items = [];`,
      `${push} try { await Promise.allSettled([load, ${later}, 0]); } catch {} items = [];`,
      `${push} try { await Promise.allSettled([load(0), ${later}]); } catch {} items = [];`,
      `${push} try { await Promise.allSettled([${later}, Promise.reject(1)]); } catch {} items = [];`,
      `${push} try { await Promise.allSettled([${later}, Promise.resolve(1), Promise.resolve()]); } catch {} items = [];`,
    ],
    [
      `${push} await Promise.all([(items = []), (async () => { setItems(items); await 0; })()]);`,
      `${push} await (async () => { await 0; items = []; setItems(items); })();`,
      `${push} try { ${all}; } catch {} items = [];`,
      `${push} try { await Promise.allSettled([${later}, load(0)]); } catch {} items = [];`,
      `${push} try { await Promise.allSettled([${later}, (() => { throw 0; })()]); } catch {} items = [];`,
      `${push} try { await Promise.allSettled([${later}, (null as any).missing]); } catch {} items = [];`,
      `${push} try { await Promise.allSettled([${later}, late]); const late = 1; } catch {} items = [];`,
      `${push} try { await Promise.allSettled([${later}, [missingGlobal]]); } catch {} items = [];`,
      `${push} try { await Promise.allSettled([${later}, Promise.reject(late)]); const late = 1; } catch {} items = [];`,
      `${push} try { await Promise.allSettled([${later}, Promise.reject(load(0))]); } catch {} items = [];`,
      `${push} try { await Promise.allSettled([${later}, Promise.resolve(load)]); } catch {} items = [];`,
      `Promise.reject = load as any; ${push} try { await Promise.allSettled([${later}, Promise.reject(1)]); } catch {} items = [];`,
      `${push} ${all}.catch(() => {}); items = [];`,
      `${push} await Promise.race([${later}]); items = [];`,
    ],
  );
});

// `kind` and `other` are not known, and nothing has changed the state before `statements`.
function assertFlowReports(flagged: string[], quiet: string[]) {
  const reports = (statements: string) =>
    updateReports(`const kind = await load(1); const other = await load(2); ${statements}`);
  for (const statements of flagged) assert.deepEqual(reports(statements), mutationRule, statements);
  for (const statements of quiet) assert.deepEqual(reports(statements), [], statements);
}

test('react-state-mutated-in-place skips a right operand that its literal left side never evaluates', () => {
  const after = (expression: string) => `${expression}; setItems(items);`;
  const push = "items['push'](1)";
  assertFlowReports(
    [
      `true && ${push}`,
      `false || ${push}`,
      `0 || ${push}`,
      `null ?? ${push}`,
      `undefined ?? ${push}`,
      `(void 0 as unknown) ?? ${push}`,
      `kind && ${push}`,
      `kind || ${push}`,
      `kind ?? ${push}`,
    ].map(after),
    [
      `false && ${push}`,
      `(0 as number)! && ${push}`,
      `null && ${push}`,
      `true || ${push}`,
      `('on' satisfies string) || ${push}`,
      `({}) || ${push}`,
      `false ?? ${push}`,
      `0 ?? ${push}`,
      `-1 ?? ${push}`,
    ].map(after),
  );
});

test('react-state-mutated-in-place enters a case body only by matching it or falling into it', () => {
  assertFlowReports(
    [
      "switch (1 as number) { case 1: case 2: items['push'](1); setItems(items); }",
      "switch (1 as number) { case 1: kind.toFixed(); case 2: items['push'](1); case 3: setItems(items); }",
      "items['push'](1); switch (1 as number) { case 1: case 2: setItems(items); }",
    ],
    [
      "switch (1 as number) { case 1: break; case 2: items['push'](1); setItems(items); }",
      "switch (1 as number) { case 2: items['push'](1); setItems(items); break; case 1: break; }",
      "switch (1 as number) { case 1: break; default: items['push'](1); setItems(items); }",
    ],
  );
});

test('react-state-mutated-in-place carries a catch change on only when the catch goes on', () => {
  const failing = (handler: string, rest = '') => `try { await load(3); ${rest} } catch { ${handler} }`;
  const push = "items['push'](1);";
  assertFlowReports(
    [
      `${failing(push)} setItems(items);`,
      `${failing(`${push} if (kind) return;`)} setItems(items);`,
      `${failing('return;', push)} setItems(items);`,
      `${push} ${failing('return;')} setItems(items);`,
      failing(`${push} setItems(items); return;`),
      `try { ${failing(`${push} return;`)} } finally { setItems(items); }`,
      `try { ${failing(`${push} throw kind;`)} } catch { setItems(items); }`,
    ],
    [
      `${failing(`${push} return;`)} setItems(items);`,
      `${failing(`${push} throw kind;`)} setItems(items);`,
      `${failing(`${push} if (kind) return; else throw kind;`)} setItems(items);`,
      `try { ${failing(`${push} return;`)} } finally {} setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place carries a finally write on the throw consumed by catch', () => {
  const failing = "try { throw kind; } finally { items['push'](1); }";
  assertFlowReports(
    [`try { ${failing} } catch {} setItems(items);`],
    [`try { ${failing} } catch { return; } setItems(items);`],
  );
});

test('react-state-mutated-in-place sends a guarded finally write only to compatible normal completion', () => {
  const push = "items['push'](1);";
  const after = (guard: string) => `try { if (kind) return; } finally { if (${guard}) ${push} } setItems(items);`;
  assertFlowReports(
    [after('!kind'), after('other'), `try { if (kind) return; } finally { ${push} } setItems(items);`],
    [
      after('kind'),
      `try { if (!kind) return; } finally { if (!kind) ${push} } setItems(items);`,
      `try { if (kind) return; } finally {
        if (kind) ${push}
        if (!kind) setTimeout(() => { ${push} });
      } setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place only carries catch writes if the try might throw', () => {
  const after = (body: string) => `try { ${body} } catch { items['push'](1); } setItems(items);`;
  assertFlowReports(
    [after('throw 0;'), after('kind.toFixed();'), after('(null as any).missing;')],
    [after(''), after(';')],
  );
});

test('react-state-mutated-in-place sees an earlier synchronous local reset of the state binding', () => {
  const push = "items['push'](1);";
  const reset = 'function reset() { items = []; }';
  assertRebindableReports(
    [
      `${reset} ${push} setItems(items); reset();`,
      `${reset} ${push} if (load(0)) reset(); setItems(items);`,
      `${reset} ${push} load(0).then(reset); setItems(items);`,
      `function reset() { items = items; } ${push} reset(); setItems(items);`,
      `async function reset() { items = [await load(0)]; } ${push} reset(); setItems(items);`,
    ],
    [`${reset} ${push} reset(); setItems(items);`, `async ${reset} ${push} reset(); setItems(items);`],
  );
});

test('react-state-mutated-in-place checks which side of state initialization a local reset runs on', () => {
  const declare = 'var [items, setItems] = useState<number[]>([]);';
  const push = "items['push'](1);";
  const set = 'setItems(items);';
  const reports = (body: string) =>
    ruleIds(`${reactImport}export function View() { function reset() { items = []; } ${body} }`);
  assert.deepEqual(reports(`reset(); ${declare} ${push} ${set}`), mutationRule);
  assert.deepEqual(reports(`reset(); ${declare} ${push} reset(); ${set}`), []);
  assert.deepEqual(reports(`${declare} ${push} reset(); ${set}`), []);
  assert.deepEqual(reports(`function update() { ${push} reset(); ${set} } ${declare} update();`), []);
  assert.deepEqual(reports(`reset(); ${declare.replace('var', 'let')} ${push} ${set}`), []);
});

test('react-state-mutated-in-place carries a throwing callback change through its rejection handler', () => {
  const loop = "for (const row of [1]) { items['push'](row); throw 0; }";
  const choice = "switch (kind) { case 1: items['push'](1); throw 0; }";
  const rejects = (body: string) => `load(0).then(() => { ${body} })`;
  assertFlowReports(
    [
      `await ${rejects(loop)}.catch(() => {}); setItems(items);`,
      `await ${rejects(choice)}.catch(() => {}); setItems(items);`,
      `await ${rejects(choice)}.then(undefined, () => { setItems(items); });`,
      `await ${rejects(choice)}.catch(() => { throw kind; }).catch(() => {}); setItems(items);`,
    ],
    [
      `await ${rejects(loop)}; setItems(items);`,
      `await ${rejects(choice)}.then(() => {}); setItems(items);`,
      `await ${rejects(choice)}.then(() => { setItems(items); });`,
      `await ${rejects(choice)}.catch(() => { throw kind; }); setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place takes a loop jump to the next pass or past the loop', () => {
  const loop = (rows: string, jump: string, tail = 'setItems(items);') =>
    `for (const row of ${rows}) { switch (kind) { case 1: items['push'](row); ${jump} } ${tail} }`;
  const nested = (jump: string) =>
    `outer: for (const row of [1, 2]) { for (const column of [row]) { items['push'](column); ${jump} } setItems(items); }`;
  assertFlowReports(
    [
      loop('[1]', 'break;'),
      `${loop('[1]', 'continue;', '')} setItems(items);`,
      `${loop('[1]', 'continue;')} setItems(items);`,
      "for (const row of [1, 2]) { switch (row) { case 1: items['push'](1); continue; } setItems(items); }",
      "let row = 0; while (row++ < kind) { if (row === 1) { items['push'](row); continue; } setItems(items); }",
      "let row = 0; do { if (row) { setItems(items); } else { items['push'](row); continue; } } while (row++ < 2);",
      "rows: for (const row of [1, 2]) { switch (row) { case 1: items['push'](1); continue rows; } setItems(items); }",
      nested('continue outer;'),
      `${nested('break outer;')} setItems(items);`,
      "for (const row of [1]) { try { items['push'](row); continue; } finally { kind.toFixed(); } } setItems(items);",
      "for (const row of [1]) { try { continue; } finally { items['push'](row); } } setItems(items);",
    ],
    [
      loop('[1]', 'continue;'),
      loop('[1]', 'continue;', 'kind.toFixed(); setItems(items);'),
      "for (const row of [1, 2]) { if (row) { items['push'](row); break; } setItems(items); }",
      "for (const row of [1, 2]) { if (row) { items['push'](row); return; } } setItems(items);",
      nested('break outer;'),
    ],
  );
});

test('react-state-mutated-in-place carries a continue past a switch only when a later pass can get past it', () => {
  const loop = (body: string) => `for (const row of [1, 2]) { ${body} }`;
  const push = "items['push'](1);";
  const choose = (clauses: string) => `switch (kind) { ${clauses} }`;
  const skipping = choose(`case 1: ${push} continue;`);
  const after = (statements: string) => loop(`${statements} setItems(items);`);
  assertFlowReports(
    [
      loop(`setItems(items); ${skipping}`),
      loop(choose(`case 1: setItems(items); ${push} continue;`)),
      `${after(skipping)} setItems(items);`,
      after(choose(`case 1: ${push} if (other) continue; break;`)),
      after(choose(`case 1: if (row) { ${push} continue; }`)),
      after(`if (row) { ${skipping} }`),
      after(`${skipping} if (other) { ${push} continue; }`),
      after(`switch (kind) { case row: ${push} continue; }`),
      after(`const choice = row; switch (choice) { case 1: ${push} continue; }`),
    ],
    [
      after(skipping),
      `rows: ${after(choose(`case 1: ${push} continue rows;`))}`,
      after(choose(`case 1: ${push} continue; case 2: break;`)),
      after(choose(`default: ${push} continue; case 2: break;`)),
      after(choose(`case 1: case 2: if (kind === 1) { ${push} continue; } break;`)),
      after(choose(`case 1: switch (row) { default: ${push} continue; }`)),
      after(choose(`case 1: try { continue; } finally { ${push} }`)),
    ],
  );
});

test('react-state-mutated-in-place carries a continue only when a do-while can repeat', () => {
  const setter = 'setItems(items);';
  const push = "items['push'](1);";
  assertFlowReports(
    [
      `let row = 0; do { ${setter} ${push} continue; } while (++row < 2);`,
      `do { ${push} ${setter} continue; } while (false);`,
      `do { ${push} continue; } while (false); ${setter}`,
    ],
    [`do { ${setter} ${push} continue; } while (((false as boolean)));`],
  );
});

test('react-state-mutated-in-place keeps mutation and stable guards together when continues merge', () => {
  const loop = (second: string, setter: string) =>
    `for (const row of [1, 2]) { if (kind) { items['push'](1); continue; } if (row === 1) { ${second} continue; } ${setter} }`;
  assertFlowReports(
    [
      loop("items['push'](1);", 'if (!kind) setItems(items);'),
      `for (const row of [1, 2]) { if (kind) { setItems(items); } if (kind) { items['push'](1); continue; } continue; }`,
    ],
    [
      loop('', 'if (!kind) setItems(items);'),
      `for (const row of [1, 2]) {
        if (kind && row === 1) continue;
        if (kind) { items['push'](1); continue; }
        if (other) { items['push'](1); continue; }
        if (!kind) { if (!other) setItems(items); }
      }`,
    ],
  );
});

test('react-state-mutated-in-place carries a continue when an undecided switch guard can change on the next pass', () => {
  const switched = (body: string) => `for (const row of [2, 1]) { switch (kind) { case 1: ${body} } setItems(items); }`;
  const push = "items['push'](row);";
  assertFlowReports(
    [
      switched(`if (kind === row) break; ${push} continue;`),
      switched(`if (kind !== row) { ${push} continue; } break;`),
    ],
    [switched(`if (kind === 2) break; ${push} continue;`)],
  );
});

test('react-state-mutated-in-place carries a continue only to compatible setter calls on another pass', () => {
  const loop = (body: string) => `for (const row of [1, 2]) { ${body} }`;
  const push = "items['push'](row);";
  const setter = 'setItems(items);';
  assertFlowReports(
    [
      loop(`switch (kind) { case 1: ${setter} ${push} continue; }`),
      loop(`if (row === 2) { ${setter} } else { ${push} continue; }`),
      `for (let row = 0; row < 2; ${setter.slice(0, -1)}, row++) { ${push} continue; }`,
    ],
    [
      loop(`switch (kind) { case 1: ${setter} break; case 2: ${push} continue; }`),
      loop(`if (kind) { ${setter} } else { ${push} continue; }`),
      `for (let row = (${setter.slice(0, -1)}, 0); row < 2; row++) { ${push} continue; }`,
      `for (const row of (${setter.slice(0, -1)}, [1, 2])) { ${push} continue; }`,
      `for (const row in (${setter.slice(0, -1)}, [1, 2])) { items['push'](Number(row)); continue; }`,
    ],
  );
  assertRebindableReports(
    [
      loop(`${setter} const original = items; ${push} items = original; continue;`),
      loop(`${setter} ${push} if (load) items = [...items]; continue;`),
    ],
    [loop(`${setter} ${push} items = [...items]; continue;`)],
  );
});

test('react-state-mutated-in-place ties a conditional case write to the values that reach it', () => {
  const grouped = (body: string) => `switch (kind) { case 1: case 2: ${body} case 3: setItems(items); }`;
  const push = "items['push'](1);";
  const write = `if (kind === 1) ${push}`;
  assertFlowReports(
    [
      grouped(`${write} if (kind === 2) break;`),
      // A jump that stays inside the `switch` keeps its values.
      grouped(`inner: { break inner; } ${push} if (kind === 2) break;`),
      grouped(`for (;;) { break; } ${push} if (kind === 2) break;`),
      grouped(`if (kind === 2) ${push} if (kind === 1) break;`),
      grouped(`if (kind === 1) {} else { ${push} } if (kind === 1) break;`),
      grouped(`if (other) { ${write} } if (kind === 2) break;`),
      grouped(`kind === 1 ? ${push.slice(0, -1)} : 0; if (kind === 2) break;`),
      `${push} ${grouped(`${write} if (kind === 1) break;`)}`,
      `switch (kind) { case (${push.slice(0, -1)}, 1): case 2: if (kind === 1) break; case 3: setItems(items); }`,
      `switch (kind) { case 0: ${push} case 1: case 2: ${write} if (kind === 1) break; case 3: setItems(items); }`,
    ],
    [
      grouped(`${write} if (kind === 1) break;`),
      grouped(`if (kind === 1) { ${push} } if (kind === 1) { break; }`),
      grouped(`kind === 1 && ${push.slice(0, -1)}; if (kind === 1) break;`),
      grouped(`if (other) { ${write} } if (kind === 1) break;`),
      grouped(`for (const row of [1]) { ${write} } if (kind === 1) break;`),
      grouped(`try { ${write} } finally {} if (kind === 1) break;`),
      grouped(`if (kind === 1) { switch (other) { default: ${push} } } if (kind === 1) break;`),
    ],
  );
});

test('react-state-mutated-in-place resolves symbols in proportion to the size of a switch', () => {
  assertLinearLookups((caseCount) => {
    const cases = Array.from(
      { length: caseCount },
      (_, index) => `case ${index}:\n if (item === ${index}) items.push(item);\n if (item === ${index}) break;`,
    ).join('\n');
    return `${reactImport}export function View() {
      const [items, setItems] = useState<number[]>([]);
      function update(item: number) { switch (item) { ${cases} default: setItems(items); } }
      return null;
    }`;
  });
});

test('react-state-mutated-in-place calls a literal string replacement only for a match', () => {
  const replacing = (subject: string, search: string) =>
    `${subject}.${search}, () => String(items['push'](1))); setItems(items);`;
  assertRebindableReports(
    [
      replacing("'a'", "replace('a'"),
      replacing("'abc'", "replaceAll('b'"),
      replacing("'a'", "replace(''"),
      replacing("'a'", "replaceAll(''"),
      replacing("'a'", 'replace(/z/g'),
      replacing("'a'", 'replace(String(load)'),
      replacing('String(load)', "replace('z'"),
    ],
    [replacing("'a'", "replace('z'"), replacing("'a'", "replaceAll('z'"), replacing('`a`', "replace('z' as const")],
  );
});

test('react-state-mutated-in-place reads a binding when a promise reaction runs, not where it is registered', () => {
  const push = "items['push'](1);";
  const setter = 'Promise.resolve().then(() => setItems(items))';
  const replace = '(items = [], Promise.resolve())';
  assertRebindableReports(
    [
      `${push} await Promise.all([${setter}, load(0)]); items = [];`,
      `${push} await ${setter}; items = [];`,
      `${push} await ${setter}.then(() => { items = []; });`,
      `${push} await Promise.all([Promise.resolve().then(() => { setItems(items); items = []; }), load(0)]);`,
      `${push} await Promise.all([Promise.resolve().then(() => (setItems(items), (items = []))), load(0)]);`,
    ],
    [
      `${push} await Promise.all([${setter}, ${replace}]);`,
      `${push} await Promise.all([load(0).finally(() => { setItems(items); }), ${replace}]);`,
      `${push} const tasks = [${setter}, ${replace}]; await Promise.all(tasks);`,
    ],
  );
});

test('react-state-mutated-in-place follows an alias in a reaction only while it cannot be rebound first', () => {
  const push = "() => { alias['push'](1); }";
  const setter = '() => { setItems(items); }';
  const chain = `load(0).finally(${push}).finally(${setter})`;
  const replace = '(alias = [], Promise.resolve())';
  assertRebindableReports(
    [`let alias = items; await Promise.all([${chain}, load(1)]);`, `let alias = items; await ${chain}; alias = [];`],
    [
      `let alias = items; await Promise.all([${chain}, ${replace}]);`,
      `let alias = items; await Promise.all([load(0).then(${push}), ${replace}]); setItems(items);`,
    ],
  );
});

test('react-state-mutated-in-place keeps an alias until a directly chained reaction rebinds it', () => {
  const push = '() => alias.push(1)';
  const replace = '() => { alias = []; setItems(items); }';
  const chain = `load(0).finally(${push}).finally(${replace})`;
  assertRebindableReports(
    [`let alias = items; await ${chain};`],
    [
      `let alias = items; await load(0).finally(() => { alias = []; }).finally(${push}); setItems(items);`,
      `let alias = items; await Promise.all([load(0).finally(${push}), load(1).finally(${replace})]);`,
      `let alias = items; function reset() { alias = []; } reset(); await ${chain};`,
      `let alias = items; await load(0).finally(${push}).finally((alias = [], ${replace}));`,
    ],
  );
});

test('react-state-mutated-in-place can copy an alias before a later reaction rebinds it', () => {
  const copy = '() => { const inner = alias; inner.push(1); }';
  const replace = '() => { alias = []; setItems(items); }';
  assertRebindableReports(
    [`let alias = items; await load(0).finally(${copy}).finally(${replace});`],
    [
      `let alias = items; await load(0).finally(() => { alias = []; }).finally(${copy}); setItems(items);`,
      `let alias = items; await load(0).finally(${copy}).finally((alias = [], ${replace}));`,
      `let alias = items; await Promise.all([load(0).finally(${copy}), load(1).finally(${replace})]);`,
    ],
  );
});

test('react-state-mutated-in-place keeps aliases at the start of a settling reaction', () => {
  const chain = (body: string, next = '() => { alias = []; setItems(items); }') =>
    `let alias = items; await load(0).finally(() => { ${body} }).finally(${next});`;
  const copyThenRebind = 'const copy = alias; alias = []; copy.push(1);';
  assertRebindableReports(
    [
      chain(copyThenRebind),
      'let alias: number[] = []; await load(0).finally(() => { const copy = alias; copy.push(1); }).finally(() => setItems(items), (alias = items));',
    ],
    [
      chain('alias = []; const copy = alias; copy.push(1);'),
      chain(copyThenRebind, '(alias = [], () => { alias = []; setItems(items); })'),
      chain('const copy = alias; copy.push(1);', '() => setItems(items), (alias = [])'),
      chain('if (true) alias = []; const copy = alias; copy.push(1);'),
      chain('load(1); const copy = alias; alias = []; copy.push(1);'),
      'let alias = items; load(0).finally(() => { const copy = alias; copy.push(1); setItems(items); alias = []; }); alias = [];',
    ],
  );
});

test('react-state-mutated-in-place keeps a common withheld alias when all branches agree', () => {
  const reports = (assignments: string, beforeMutation = '') =>
    ruleIds(`${reactImport}declare function load(id: number): Promise<number>;
      export function View() {
        let [items, setItems] = useState<number[]>([]);
        const [other] = useState<number[]>([]);
        async function update(enabled: boolean) {
          ${assignments}
          await load(0)${beforeMutation}
            .finally(() => { alias.push(1); })
            .finally(() => { alias = []; setItems(items); });
        }
        return null;
      }
    `);
  const same = 'let alias: number[]; if (enabled) alias = items; else alias = items;';
  assert.deepEqual(reports(same), mutationRule);
  assert.deepEqual(reports('let alias = items; if (enabled) alias = items;'), mutationRule);
  for (const assignments of [
    'let alias: number[]; if (enabled) alias = items; else alias = other;',
    'let alias: number[]; if (enabled) alias = items; else alias = [];',
    'let alias: number[]; if (enabled) alias = []; else alias = [];',
    'let alias: number[] = []; if (enabled) alias = items;',
  ])
    assert.deepEqual(reports(assignments), [], assignments);
  assert.deepEqual(reports(same, '.finally(() => { alias = []; })'), []);
});

test('react-state-mutated-in-place trusts a later setter write only when no earlier run is shown', () => {
  const mutation = 'items.push(item); setItems(items);';
  const replace = 'setItems = () => {};';
  const update = `function update(item: number) { if (item > 0) { ${mutation} } ${replace} }`;
  const always = `function update(item: number) { ${mutation} ${replace} }`;
  for (const statements of [
    `${update} update(1);`,
    `${always} update(0); update(1);`,
    `function cycle(item: number) { updateCycle(item); }
      function updateCycle(item: number) {
        if (item > 0) { ${mutation} }
        else { cycle(item + 1); return; }
        ${replace}
      }
      const start = updateCycle; start(0);`,
  ])
    assert.deepEqual(setterReports('let', statements), mutationRule, statements);
  for (const statements of [
    `${update} update(0); update(1);`,
    `${update} for (const item of [0, 1]) update(item);`,
    `${update} function twice() { update(1); } twice(); twice();`,
  ])
    assert.deepEqual(setterReports('let', statements), [], statements);
  assert.doesNotThrow(() =>
    setterReports(
      'let',
      `function cycle(item: number) { updateCycle(item); }
      function updateCycle(item: number) { if (item > 0) { ${mutation} } ${replace} cycle(item + 1); }`,
    ),
  );
});

test('React hooks destructured from a React import are recognised', () => {
  const component = `
    export function View() {
      const [items, setItems] = useState<number[]>([]);
      useEffect(() => { setItems([1]); });
      function add() { items.push(1); setItems(items); }
      return null;
    }`;
  const both = ['react-effect-sets-state-every-render', 'react-state-mutated-in-place'];
  for (const hooks of [
    "import * as React from 'react'; const { useEffect, useState } = React;",
    "import React from 'react'; const { useEffect, useState } = React;",
    "import * as React from 'react'; const { useEffect: useEffect, 'useState': useState } = React;",
  ])
    assert.deepEqual(ruleIds(`${hooks}${component}`).sort(), both, hooks);
  for (const hooks of [
    "import * as React from 'react'; let { useEffect, useState } = React;",
    "import * as Hooks from './hooks'; const { useEffect, useState } = Hooks;",
    'function useEffect(run: () => void) {} function useState<T>(value: T): [T, (next: T) => void] { return [value, () => {}]; }',
  ])
    assert.deepEqual(ruleIds(`${hooks}${component}`), [], hooks);
  const shadowed = `import * as React from 'react'; const { useEffect, useState } = React; declare const fake: any;
    function Outer() { const React = fake; const { useEffect, useState } = React; ${component.replace('export ', '')} }`;
  assert.deepEqual(ruleIds(shadowed), []);
});

test('react-effect-sets-state-every-render reads an updater result through type wrappers', () => {
  const source = (updater: string) => `
    import { useEffect, useState } from 'react';
    export function View() {
      const [, setItems] = useState<number[]>([]);
      useEffect(() => { setItems(${updater}); });
      return null;
    }`;
  for (const updater of [
    '(previous) => [...previous, 1] as number[]',
    '(previous) => [...previous, 1] satisfies number[]',
    '(previous) => { return [...previous, 1]!; }',
  ])
    assert.deepEqual(ruleIds(source(updater)), ['react-effect-sets-state-every-render'], updater);
  for (const updater of ['(previous) => previous as number[]', '(previous) => { return previous!; }'])
    assert.deepEqual(ruleIds(source(updater)), [], updater);
});
