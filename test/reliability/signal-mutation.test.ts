import assert from 'node:assert/strict';
import test from 'node:test';

import { ruleIds } from './signal-fixtures.js';
import { checkSignalMutations } from '../../lib/reliability/signal-mutation.js';
import { withProgram } from '../performance/helpers.js';

const solidImport = "import { createSignal } from 'solid-js';\n";
const angularImport = "import { signal } from '@angular/core';\n";
const litImport = "import { LitElement } from 'lit';\nimport { property, state } from 'lit/decorators.js';\n";

test('signal mutation rules skip a file whose only "lit" is part of another word', () => {
  const source = `export function words(text: string, literal: string[]) {
    const parts = text.split(' ');
    parts.push('utility');
    literal.push(parts.join(''));
    return literal;
  }`;
  const symbolLookups = withProgram(source, {}, (program, sourceFile) => {
    let lookups = 0;
    const checker = program.getTypeChecker();
    const counting = new Proxy(checker, {
      get(target, property, receiver) {
        if (property === 'getSymbolAtLocation') lookups++;
        return Reflect.get(target, property, receiver);
      },
    });
    assert.deepEqual(checkSignalMutations(sourceFile, 'main.ts', counting), []);
    return lookups;
  });
  assert.equal(symbolLookups, 0);
});

test('signal tuple mutations are independent of notifications in the opposite branch', () => {
  const source = `${solidImport}export function Board(flag: boolean) {
    const [pair, setPair] = createSignal<[string, number]>(['ready', 1]);
    return () => {
      if (flag) pair().pop();
      else setPair(['new', 2]);
      if (flag) pair().reverse();
      else pair().shift();
    };
  }`;
  assert.deepEqual(ruleIds(source), Array(3).fill('solid-signal-mutated-in-place'));
});

test('solid-signal-mutated-in-place reports a getter value changed in an event handler', () => {
  const source = `${solidImport}export function TodoList() {
    const [items, setItems] = createSignal<string[]>([]);
    const [user] = createSignal({ name: '' });
    const add = (item: string) => {
      items().push(item);
      setItems(items());
    };
    const rename = (name: string) => { user().name = name; };
    return { add, rename };
  }`;
  assert.deepEqual(ruleIds(source, 'todo-list.tsx'), [
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
  ]);
});

test('solid-signal-mutated-in-place ignores fresh writes, equals options, setup code and non-collections', () => {
  const source = `${solidImport}class Counter { add(value: number) { return value; } }
  export function TodoList() {
    const [items, setItems] = createSignal<string[]>([]);
    const [raw, setRaw] = createSignal<string[]>([], { equals: false });
    const [counter] = createSignal(new Counter());
    items().push('seed');
    const add = (item: string) => {
      items().push(item);
      setItems([...items()]);
    };
    const addRaw = (item: string) => {
      raw().push(item);
      setRaw(raw());
    };
    const bump = () => counter().add(1);
    return { add, addRaw, bump };
  }`;
  assert.deepEqual(ruleIds(source, 'todo-list.tsx'), []);
});

test('angular-signal-mutated-in-place reports this.items().push in a method', () => {
  const source = `${angularImport}export class Cart {
    readonly items = signal<string[]>([]);
    add(item: string) {
      this.items().push(item);
      this.items.set(this.items());
    }
  }`;
  assert.deepEqual(ruleIds(source, 'cart.component.ts'), ['angular-signal-mutated-in-place']);
});

test('angular-signal-mutated-in-place ignores update, fresh set, constructors and custom equality', () => {
  const source = `${angularImport}export class Cart {
    readonly items = signal<string[]>([]);
    readonly loose = signal<string[]>([], { equal: () => false });
    constructor() { this.items().push('seed'); }
    add(item: string) {
      this.items().push(item);
      this.items.update((items) => [...items]);
    }
    replace(item: string) {
      this.items().splice(0, 1);
      this.items.set([item]);
    }
    addLoose(item: string) { this.loose().push(item); }
  }`;
  assert.deepEqual(ruleIds(source, 'cart.component.ts'), []);
});

test('lit-state-mutated-in-place reports a decorated property changed in place', () => {
  const source = `${litImport}export class TodoList extends LitElement {
    @state() items: string[] = [];
    @property({ type: Object }) filter = { query: '' };
    add(item: string) { this.items.push(item); }
    search(query: string) { this.filter.query = query; }
  }`;
  assert.deepEqual(ruleIds(source, 'todo-list.ts'), ['lit-state-mutated-in-place', 'lit-state-mutated-in-place']);
});

test('lit-state-mutated-in-place ignores requestUpdate, reassignment, willUpdate and plain fields', () => {
  const source = `${litImport}export class TodoList extends LitElement {
    @state() items: string[] = [];
    @property({ hasChanged: () => true }) tags: string[] = [];
    @state({ 'hasChanged': () => true }) labels: string[] = [];
    @property({ ...options }) rows: string[] = [];
    cache: string[] = [];
    add(item: string) { this.items.push(item); this.requestUpdate(); }
    remove() { this.items.pop(); this.items = [...this.items]; }
    willUpdate() { this.items.sort(); }
    tag(name: string) { this.tags.push(name); }
    label(name: string) { this.labels.push(name); }
    append(name: string) { this.rows.push(name); }
    remember(item: string) { this.cache.push(item); }
  }`;
  assert.deepEqual(ruleIds(source, 'todo-list.ts'), []);
});

test('signal mutation rules report increments and Lit auto-accessors', () => {
  const solid = `${solidImport}export function Counter() {
    const [stats] = createSignal({ clicks: 0 });
    const click = () => { stats().clicks++; };
    return { click };
  }`;
  assert.deepEqual(ruleIds(solid, 'counter.tsx'), ['solid-signal-mutated-in-place']);
  const lit = `${litImport}export class TodoList extends LitElement {
    @state() accessor items: string[] = [];
    add(item: string) { this.items.push(item); }
  }`;
  assert.deepEqual(ruleIds(lit, 'todo-list.ts'), ['lit-state-mutated-in-place']);
});
