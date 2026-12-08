import assert from 'node:assert/strict';
import test from 'node:test';

import { ruleIds } from './signal-fixtures.js';

const solidImport = "import { createEffect, createMemo, createSignal } from 'solid-js';\n";
const angularImport = "import { signal } from '@angular/core';\n";
const vueImport = "import { ref, watchEffect } from 'vue';\n";
const litImport = "import { LitElement } from 'lit';\nimport { state } from 'lit/decorators.js';\n";
const loop = 'solid-effect-writes-read-signal';

test('solid-effect-writes-read-signal reports block-bodied updaters and reads inside the updater', () => {
  const source = `${solidImport}const [count, setCount] = createSignal(0);
    createEffect(() => { console.log(count()); setCount((previous) => { return previous + 1; }); });
    createEffect(() => setCount(() => count() + 1));`;
  assert.deepEqual(ruleIds(source), [loop, loop]);
  const quiet = `${solidImport}const [count, setCount] = createSignal(0);
    const [total, setTotal] = createSignal(0);
    createEffect(() => {
      console.log(count());
      setCount((previous) => { if (previous > 5) return previous; return previous + 1; });
    });
    createEffect(() => setTotal(() => count() + 1));`;
  assert.deepEqual(ruleIds(quiet), []);
});

test('solid effect rules read the Solid 1.x createEffect(fn, initialValue) shape, not Solid 2 bundles', () => {
  const source = `${solidImport}const [count, setCount] = createSignal(0);
    createEffect((previous) => { setCount(count() + 1); return previous; }, 0);
    createEffect(async () => { await fetch('/ping'); console.log(count()); }, undefined);`;
  assert.deepEqual(ruleIds(source), [loop, 'solid-async-effect-callback']);
  const quiet = `${solidImport}const [count, setCount] = createSignal(0);
    const initial = 0;
    createEffect(() => count(), { effect: (value: number) => setCount(value + 1) });
    createEffect(() => setCount(count() + 1), initial);`;
  assert.deepEqual(ruleIds(quiet), []);
});

test('solid-effect-writes-read-signal reports returned writes and writes after a caught throw', () => {
  const source = `${solidImport}const [count, setCount] = createSignal(0);
    createEffect(() => { console.log(count()); return setCount(count() + 1); });
    createEffect(() => {
      try { if (!count()) throw new Error('empty'); } catch { console.log('empty'); }
      setCount(count() + 1);
    });`;
  assert.deepEqual(ruleIds(source), [loop, loop]);
  const quiet = `${solidImport}const [count, setCount] = createSignal(0);
    createEffect(() => { if (count() > 9) return 0; return setCount(count() + 1); });
    createEffect(() => {
      try { if (!count()) throw new Error('empty'); } catch { return; }
      setCount(count() + 1);
    });`;
  assert.deepEqual(ruleIds(quiet), []);
});

test('solid-effect-writes-read-signal reports boolean toggles of the read signal', () => {
  const source = `${solidImport}const [ready, setReady] = createSignal(false);
    createEffect(() => setReady(!ready()));
    createEffect(() => { console.log(ready()); setReady((value) => !value); });`;
  assert.deepEqual(ruleIds(source), [loop, loop]);
  const quiet = `${solidImport}const [ready, setReady] = createSignal(false);
    const [open] = createSignal(false);
    createEffect(() => { console.log(ready()); setReady(!open()); });
    createEffect(() => { if (open()) setReady(!ready()); });`;
  assert.deepEqual(ruleIds(quiet), []);
});

test('solid-effect-writes-read-signal follows memos that change with their input', () => {
  const source = `${solidImport}const [count, setCount] = createSignal(0);
    const doubled = createMemo(() => count() * 2);
    createEffect(() => setCount(doubled() + 1));`;
  assert.deepEqual(ruleIds(source), [loop]);
  const quiet = `${solidImport}const [count, setCount] = createSignal(0);
    const big = createMemo(() => count() > 5);
    createEffect(() => { console.log(big()); setCount((value) => value + 1); });`;
  assert.deepEqual(ruleIds(quiet), []);
});

test('signal rules treat name-only options as default equality', () => {
  const effect = `${solidImport}const [count, setCount] = createSignal(0, { name: 'count' });
    createEffect(() => setCount(count() + 1));`;
  assert.deepEqual(ruleIds(effect), [loop]);
  const solid = `${solidImport}export function TodoList() {
    const [items] = createSignal<string[]>([], { name: 'items' });
    const add = (item: string) => { items().push(item); };
    return { add };
  }`;
  assert.deepEqual(ruleIds(solid, 'todo-list.tsx'), ['solid-signal-mutated-in-place']);
  const angular = `${angularImport}export class Cart {
    readonly items = signal<string[]>([], { debugName: 'items' });
    readonly loose = signal<string[]>([], { debugName: 'loose', equal: () => false });
    add(item: string) { this.items().push(item); this.loose().push(item); }
  }`;
  assert.deepEqual(ruleIds(angular, 'cart.component.ts'), ['angular-signal-mutated-in-place']);
});

test('signal effect rules read named effect callbacks', () => {
  const source = `${solidImport}const [count, setCount] = createSignal(0);
    function bump() { setCount(count() + 1); }
    const load = async () => { await fetch('/ping'); console.log(count()); };
    createEffect(bump);
    createEffect(load);`;
  assert.deepEqual(ruleIds(source), [loop, 'solid-async-effect-callback']);
  const quiet = `${solidImport}const [count, setCount] = createSignal(0);
    let sync = () => setCount(count() + 1);
    sync = () => undefined;
    createEffect(sync);`;
  assert.deepEqual(ruleIds(quiet), []);
});

test('async effect rules count awaits in both branches and in do bodies', () => {
  const source = `${vueImport}const query = ref('');
    watchEffect(async () => {
      if (Math.random() > 0.5) await fetch('/a');
      else await fetch('/b');
      console.log(query.value);
    });
    watchEffect(async () => {
      do { await fetch('/poll'); } while (Math.random() > 0.5);
      console.log(query.value);
    });`;
  assert.deepEqual(ruleIds(source, 'use-search.ts'), ['vue-async-effect-callback', 'vue-async-effect-callback']);
  const quiet = `${vueImport}const query = ref('');
    watchEffect(async () => {
      do { if (Math.random() > 0.5) break; await fetch('/poll'); } while (Math.random() > 0.5);
      console.log(query.value);
    });`;
  assert.deepEqual(ruleIds(quiet, 'use-search.ts'), []);
});

test('svelte-async-effect-callback reads $state class fields', () => {
  const source = `export class Search {
    query = $state('');
    cache: string[] = [];
    results = $state<string[]>([]);
    constructor() {
      $effect(async () => {
        await fetch('/warm');
        console.log(this.query);
      });
      $effect(async () => {
        const response = await fetch('/search');
        this.results = await response.json();
        console.log(this.cache);
      });
    }
  }`;
  assert.deepEqual(ruleIds(source, 'search.svelte.ts'), ['svelte-async-effect-callback']);
});

test('signal mutation rules report changes nested below a signal value or Lit field', () => {
  const source = `${solidImport}export function Board() {
    const [items, setItems] = createSignal<{ tags: string[] }[]>([]);
    const [user] = createSignal({ profile: { name: '' } });
    const tag = (name: string) => { items()[0].tags.push(name); };
    const rename = (name: string) => { user().profile.name = name; };
    const retag = (name: string) => { items()[0].tags.push(name); setItems([...items()]); };
    return { tag, rename, retag };
  }`;
  assert.deepEqual(ruleIds(source, 'board.tsx'), ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place']);
  const lit = `${litImport}export class Profile extends LitElement {
    @state() user = { profile: { name: '' } };
    @state() anchor = document.createElement('div');
    rename(name: string) { this.user.profile.name = name; }
    place(left: string) { this.anchor.style.left = left; }
    replace(name: string) { this.user.profile.name = name; this.user = { ...this.user }; }
  }`;
  assert.deepEqual(ruleIds(lit, 'profile.ts'), ['lit-state-mutated-in-place']);
});

test('lit-state-mutated-in-place reports changes after super.update() and same-reference reassignment', () => {
  const source = `${litImport}export class TodoList extends LitElement {
    @state() items: string[] = [];
    update(changed: Map<string, unknown>) { super.update(changed); this.items.push('rendered'); }
    add(item: string) { this.items.push(item); this.items = this.items; }
  }`;
  assert.deepEqual(ruleIds(source, 'todo-list.ts'), ['lit-state-mutated-in-place', 'lit-state-mutated-in-place']);
  const quiet = `${litImport}export class TodoList extends LitElement {
    @state() items: string[] = [];
    update(changed: Map<string, unknown>) { this.items.push('pending'); super.update(changed); }
  }`;
  assert.deepEqual(ruleIds(quiet, 'todo-list.ts'), []);
});

test('signal mutation rules ignore notifications that cannot run after the mutation', () => {
  const source = `${solidImport}export function TodoList() {
    const [items, setItems] = createSignal<string[]>([]);
    const add = (item: string) => { items().push(item); return; setItems([...items()]); };
    const maybe = (item: string, skip: boolean) => { items().push(item); if (skip) return; setItems([...items()]); };
    return { add, maybe };
  }`;
  assert.deepEqual(ruleIds(source, 'todo-list.tsx'), ['solid-signal-mutated-in-place']);
});

test('signal mutation rules report updaters that change and return the previous value', () => {
  const solid = `${solidImport}export function TodoList() {
    const [items, setItems] = createSignal<string[]>([]);
    const add = (item: string) => setItems((previous) => { previous.push(item); return previous; });
    const copy = (item: string) => setItems((previous) => { const next = [...previous]; next.push(item); return next; });
    return { add, copy };
  }`;
  assert.deepEqual(ruleIds(solid, 'todo-list.tsx'), ['solid-signal-mutated-in-place']);
  const angular = `${angularImport}export class Cart {
    readonly items = signal<string[]>([]);
    add(item: string) { this.items.update((items) => { items.push(item); return items; }); }
    copy(item: string) { this.items.update((items) => [...items, item]); }
  }`;
  assert.deepEqual(ruleIds(angular, 'cart.component.ts'), ['angular-signal-mutated-in-place']);
});
