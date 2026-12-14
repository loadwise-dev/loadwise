import assert from 'node:assert/strict';
import test from 'node:test';

import { ruleIds } from './signal-fixtures.js';

const solidImport = "import { createEffect, createMemo, createSignal } from 'solid-js';\n";
const angularImport = "import { signal } from '@angular/core';\n";
const vueImport = "import { ref, watchEffect } from 'vue';\n";
const litImport = "import { LitElement } from 'lit';\nimport { state } from 'lit/decorators.js';\n";
const loop = 'solid-effect-writes-read-signal';

// The mutation rule sees the outer `items().push` and the body that runs inside the setter's updater; `declarations`
// adds helpers the updater calls from the same scope.
function scanUpdater(body: string, declarations = ''): string[] {
  return ruleIds(
    `${solidImport}export function Board(flag: boolean) {
      const [items, setItems] = createSignal<string[]>([]);
      ${declarations}
      const add = (item: string) => {
        items().push(item);
        setItems((previous) => { ${body} });
      };
      return { add };
    }`,
    'board.tsx',
  );
}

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

test('solid-effect-writes-read-signal preserves settling updaters that rewrite their parameter', () => {
  const source = `${solidImport}
    const [count, setCount] = createSignal(0);
    const [ready, setReady] = createSignal(false);
    createEffect(() => {
      console.log(count());
      setCount((previous) => { previous = Math.min(previous, 5); return previous + 1; });
    });
    createEffect(() => {
      console.log(ready());
      setReady((previous) => { previous = false; return !previous; });
    });
    createEffect(() => { console.log(count()); setCount((previous) => previous + 1); });
    createEffect(() => { console.log(ready()); setReady((previous) => !previous); });
  `;
  assert.deepEqual(ruleIds(source), [loop, loop]);
});

test('solid-effect-writes-read-signal keeps constant memo output opaque', () => {
  const source = `${solidImport}
    const [count, setCount] = createSignal(0);
    const constant = createMemo(() => count() * 0);
    const doubled = createMemo(() => count() * 2);
    createEffect(() => { console.log(constant()); setCount((previous) => previous + 1); });
    createEffect(() => { console.log(doubled()); setCount((previous) => previous + 1); });
  `;
  assert.deepEqual(ruleIds(source), [loop]);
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

test('Solid memo dependencies include new built-in Date values and exclude user constructors', () => {
  const source = (constructorName: string, setup = '') => `${solidImport}
    ${setup}
    const [count, setCount] = createSignal(0);
    const timestamp = createMemo(() => new ${constructorName}(count()));
    createEffect(() => setCount(timestamp().getTime() + 1));`;
  const shared = `const shared = { getTime: () => 0 };
    class SharedDate {
      constructor(_value: number) { return shared; }
      getTime() { return 0; }
    }`;
  assert.deepEqual(ruleIds(source('Date')), [loop]);
  assert.deepEqual(ruleIds(source('Date', `${shared} const Date = SharedDate;`)), []);
  assert.deepEqual(ruleIds(source('SharedDate', shared)), []);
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

test('only Angular keeps default signal equality when the equality option is undefined', () => {
  const angular = `${angularImport}export class Cart {
    readonly items = signal<string[]>([], { equal: undefined });
    add(item: string) { this.items().push(item); }
  }`;
  assert.deepEqual(ruleIds(angular, 'cart.component.ts'), ['angular-signal-mutated-in-place']);
  const solid = `${solidImport}export function Cart() {
    const [items] = createSignal<string[]>([], { equals: undefined });
    const add = (item: string) => { items().push(item); };
    return { add };
  }`;
  assert.deepEqual(ruleIds(solid, 'cart.tsx'), []);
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

test('signal mutation rules keep safe and unreachable updater mutations quiet', () => {
  const solid = `${solidImport}export function Board() {
    const [items, setItems] = createSignal<string[]>([]);
    setItems((previous) => { previous.push('initial'); return previous; });
    const unreachable = () => { return; setItems((previous) => { previous.push('never'); return previous; }); };
    const unreachableBody = () => setItems((previous) => { return previous; previous.push('never'); return previous; });
    const replace = () => {
      setItems((previous) => { previous.push('later'); return previous; });
      setItems([...items()]);
    };
    return { unreachable, unreachableBody, replace };
  }`;
  assert.deepEqual(ruleIds(solid, 'board.tsx'), []);
  const angular = `${angularImport}export class Cart {
    readonly items = signal<string[]>([]);
    ngOnInit() { this.items.update((items) => { items.push('initial'); return items; }); }
    replace() {
      this.items.update((items) => { items.push('later'); return items; });
      this.items.set([]);
    }
  }`;
  assert.deepEqual(ruleIds(angular, 'cart.component.ts'), []);
});

test('signal mutation rules do not treat a second in-place updater as a notification', () => {
  const angular = `${angularImport}export class Cart {
    readonly items = signal<string[]>([]);
    append() {
      this.items.update((items) => { items.push('first'); return items; });
      this.items.update((items) => { items.push('second'); return items; });
    }
  }`;
  assert.deepEqual(ruleIds(angular, 'cart.component.ts'), [
    'angular-signal-mutated-in-place',
    'angular-signal-mutated-in-place',
  ]);
});

test('signal mutation rules preserve a direct hoisted notification before returning', () => {
  const source = `${solidImport}export function TodoList() {
    const [items, setItems] = createSignal<string[]>([]);
    function add(item: string) {
      items().push(item);
      flush();
      return;
      function flush() { setItems([...items()]); }
    }
    function addWithoutFlush(item: string) {
      items().push(item);
      return;
      function flush() { setItems([...items()]); }
    }
    return { add, addWithoutFlush };
  }`;
  assert.deepEqual(ruleIds(source, 'todo-list.tsx'), ['solid-signal-mutated-in-place']);
});

test('signal mutation rules keep mutations of replacement updater values quiet', () => {
  const source = `${angularImport}export class Cart {
    readonly items = signal<string[]>([]);
    replace() {
      this.items.update((previous) => { previous = [...previous]; previous.push('replacement'); return previous; });
    }
    append() {
      this.items.update((previous) => { previous.push('original'); return previous; });
    }
  }`;
  assert.deepEqual(ruleIds(source, 'cart.component.ts'), ['angular-signal-mutated-in-place']);
});

test('Solid signal mutations remain stale when a setter receives its paired accessor or an identity updater', () => {
  const scan = (notification: string) =>
    ruleIds(
      `${solidImport}export function Board() {
      const [items, setItems] = createSignal<string[]>([]);
      const [replacement] = createSignal<string[]>(['different']);
      function identity(previous: string[]) { return previous; }
      const keep = (previous: string[]) => previous;
      const notify = (previous: string[]) => { setItems([...previous]); return previous; };
      const add = (item: string) => { items().push(item); ${notification} };
      return { add };
    }`,
      'board.tsx',
    );

  for (const notification of [
    'setItems(items)',
    'setItems((previous) => previous)',
    'setItems(keep)',
    'setItems(identity)',
  ])
    assert.deepEqual(scan(notification), ['solid-signal-mutated-in-place'], notification);

  for (const notification of [
    'setItems(replacement)',
    'setItems((previous) => [...previous])',
    'setItems((previous) => { previous = [...previous]; return previous; })',
    'identity = (previous) => [...previous]; setItems(identity)',
    'setItems(notify)',
  ])
    assert.deepEqual(scan(notification), [], notification);
});

test('Angular signal mutations remain stale when update receives an identity updater', () => {
  const scan = (notification: string) =>
    ruleIds(
      `${angularImport}
      const keep = (previous: string[]) => previous;
      function identity(previous: string[]) { return previous; }
      function replaceViaDefault(previous: string[], _copy = (previous = [...previous])) { return previous; }
      export class Cart {
        readonly items = signal<string[]>([]);
        add(item: string) { this.items().push(item); ${notification} }
      }`,
      'cart.component.ts',
    );

  for (const notification of [
    'this.items.update((previous) => previous)',
    'this.items.update(keep)',
    'this.items.update(identity)',
  ])
    assert.deepEqual(scan(notification), ['angular-signal-mutated-in-place'], notification);

  assert.deepEqual(scan('this.items.update(replaceViaDefault)'), []);
  assert.deepEqual(scan('this.items.update((previous) => [...previous])'), []);
  assert.deepEqual(scan('this.items.set([...this.items()])'), []);
});

test('signal mutation rules inspect stable named updaters that mutate and return their parameter', () => {
  const solid = `${solidImport}export function Board() {
    const [items, setItems] = createSignal<string[]>([]);
    const append = (previous: string[]) => { previous.push('solid'); return previous; };
    const appendWithLog = (previous: string[]) => { const count = previous.length; previous.push(String(count)); return previous; };
    const appendAndNotify = (previous: string[]) => { previous.push('solid'); setItems([...previous]); return previous; };
    let dynamic = append;
    dynamic = (previous) => [...previous];
    let stableAlias = appendWithLog;
    const add = () => setItems(append);
    const addWithExtra = () => setItems(stableAlias);
    const addUnknown = () => setItems(dynamic);
    const addReplaced = () => { setItems(append); setItems([]); };
    const addWithNotification = () => setItems(appendAndNotify);
    return { add, addWithExtra, addUnknown, addReplaced, addWithNotification };
  }`;
  assert.deepEqual(ruleIds(solid, 'board.tsx'), ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place']);
  const angular = `${angularImport}
    function append(previous: string[]) { previous.push('angular'); return previous; }
    function replaced(previous: string[]) { previous.push('unused'); return previous; }
    replaced = (previous) => [...previous];
    export class Cart {
      readonly items = signal<string[]>([]);
      add() { this.items.update(append); }
      addUnknown() { this.items.update(replaced); }
    }`;
  assert.deepEqual(ruleIds(angular, 'cart.component.ts'), ['angular-signal-mutated-in-place']);
});

test('signal mutation rules track aliased, multi-statement, and deferred-notification updaters', () => {
  const scan = (notification: string) =>
    ruleIds(
      `${solidImport}export function Board() {
      const [items, setItems] = createSignal<string[]>([]);
      const keep = (previous: string[]) => previous;
      let keepAlias = keep;
      let itemsAlias = items;
      const appendExtra = (previous: string[]) => {
        const count = previous.length;
        previous.push(String(count));
        return previous;
      };
      const deferred = (previous: string[]) => {
        queueMicrotask(() => setItems([...previous]));
        return previous;
      };
      const add = (item: string) => { items().push(item); ${notification} };
      return { add };
    }`,
      'board.tsx',
    );

  for (const notification of ['setItems(itemsAlias)', 'setItems(keepAlias)', 'setItems(deferred)'])
    assert.deepEqual(scan(notification), ['solid-signal-mutated-in-place'], notification);
  assert.deepEqual(
    scan('setItems(appendExtra)'),
    ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place'],
    'setItems(appendExtra)',
  );
});

test('signal mutation rules inspect synchronous helper calls inside updaters while keeping deferred calls distinct', () => {
  const solid = `${solidImport}export function Board(externalFlush: () => void) {
    const [items, setItems] = createSignal<string[]>([]);
    function flush() { setItems([...items()]); }
    function idle() { return 1; }
    let dynamicFlush = () => setItems([...items()]);
    dynamicFlush = () => undefined;
    const keepFlushing = (previous: string[]) => { flush(); return previous; };
    const keepIdle = (previous: string[]) => { idle(); return previous; };
    const keepUnknown = (previous: string[]) => { externalFlush(); return previous; };
    const keepDynamic = (previous: string[]) => { dynamicFlush(); return previous; };
    const keepDeferred = (previous: string[]) => {
      setTimeout(() => setItems([...previous]), 0);
      return previous;
    };
    const addSynced = () => { items().push('a'); setItems(keepFlushing); };
    const addIdle = () => { items().push('e'); setItems(keepIdle); };
    const addUnknown = () => { items().push('b'); setItems(keepUnknown); };
    const addDynamic = () => { items().push('c'); setItems(keepDynamic); };
    const addDeferred = () => { items().push('d'); setItems(keepDeferred); };
    return { addSynced, addIdle, addUnknown, addDynamic, addDeferred };
  }`;
  // A helper that was read and found quiet still leaves the mutation stale; an unknown helper is no proof either, so
  // only a proven notification suppresses the finding.
  assert.deepEqual(ruleIds(solid, 'board.tsx'), [
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
  ]);

  const angular = `${angularImport}export class Cart {
    readonly items = signal<string[]>([]);
    private flush() { this.items.set([...this.items()]); }
    private idle() { return 1; }
    add() {
      this.items().push('x');
      this.items.update((previous) => { this.flush(); return previous; });
    }
    addIdle() {
      this.items().push('y');
      this.items.update((previous) => { this.idle(); return previous; });
    }
  }`;
  assert.deepEqual(ruleIds(angular, 'cart.component.ts'), ['angular-signal-mutated-in-place']);
});

test('signal mutation rules require evidence of plain data for nested mutations', () => {
  const solid = `${solidImport}export function Board() {
    const [user, setUser] = createSignal({ anchor: document.createElement('div'), info: {} as any });
    const place = () => setUser((user) => { user.anchor.style.left = '0'; return user; });
    const track = () => { user().info.profile.name = ''; };
    return { place, track };
  }`;
  assert.deepEqual(ruleIds(solid, 'board.tsx'), []);
  const tuple = `${solidImport}export function Board() {
    const [items] = createSignal<[{ label: string }]>([{ label: '' }]);
    const rename = () => { items()[0].label = 'new'; };
    return { rename };
  }`;
  assert.deepEqual(ruleIds(tuple, 'board.tsx'), ['solid-signal-mutated-in-place']);
});

test('signal mutation rules distinguish computed accessors from stored fields', () => {
  const source = `${solidImport}
    class Catalog {
      entries = ['b', 'a'];
      get sorted() { return [...this.entries].sort(); }
    }
    export function Board() {
      const [catalog] = createSignal(new Catalog());
      const reverseCopy = () => catalog().sorted.reverse();
      const reverseBracketCopy = () => catalog()['sorted'].reverse();
      const reverseStored = () => catalog().entries.reverse();
      return { reverseCopy, reverseBracketCopy, reverseStored };
    }`;
  assert.deepEqual(ruleIds(source, 'board.tsx'), ['solid-signal-mutated-in-place']);
});

test('lit-state-mutated-in-place distinguishes deferred callbacks and conditional renders', () => {
  const source = `${litImport}export class TodoList extends LitElement {
    @state() items: string[] = [];
    update(changed: Map<string, unknown>) {
      if (changed.has('items')) super.update(changed);
      this.items.push('sometimes after render');
    }
  }`;
  assert.deepEqual(ruleIds(source, 'todo-list.ts'), ['lit-state-mutated-in-place']);
  const quiet = `${litImport}export class TodoList extends LitElement {
    @state() items: string[] = [];
    update(changed: Map<string, unknown>) {
      const render = () => super.update(changed);
      this.items.push('before render');
      render();
    }
  }`;
  assert.deepEqual(ruleIds(quiet, 'todo-list.ts'), []);
});

test('lit-state-mutated-in-place follows paths from super.update() to the mutation', () => {
  const scan = (body: string) =>
    ruleIds(
      `${litImport}export class TodoList extends LitElement {
      @state() items: string[] = [];
      update(changed: Map<string, unknown>) { ${body} }
    }`,
      'todo-list.ts',
    );

  assert.deepEqual(
    scan(`
    if (changed.has('items')) super.update(changed);
    else this.items.push('before render');
  `),
    [],
  );
  assert.deepEqual(
    scan(`
    if (changed.has('items')) { super.update(changed); return; }
    this.items.push('before render');
  `),
    [],
  );
  assert.deepEqual(
    scan(`
    for (const key of changed.keys()) {
      if (key === 'items') super.update(changed);
      else this.items.push('possibly after a prior render');
    }
  `),
    ['lit-state-mutated-in-place'],
  );
  assert.deepEqual(
    scan(`
    try {
      if (changed.has('items')) { super.update(changed); return; }
    } finally {
      this.items.push('possibly after render');
    }
  `),
    ['lit-state-mutated-in-place'],
  );
});

test('Lit updates distinguish terminating throws and throws handled before a mutation', () => {
  const scan = (body: string) =>
    ruleIds(
      `${litImport}export class TodoList extends LitElement {
      @state() items: string[] = [];
      update(changed: Map<string, unknown>) { ${body} }
    }`,
      'todo-list.ts',
    );

  assert.deepEqual(
    scan(`
    if (changed.has('items')) { super.update(changed); throw new Error('stop'); }
    this.items.push('before render');
    super.update(changed);
  `),
    [],
  );
  assert.deepEqual(
    scan(`
    try {
      if (changed.has('items')) { super.update(changed); throw new Error('handled'); }
    } catch { console.log('handled'); }
    this.items.push('possibly after render');
  `),
    ['lit-state-mutated-in-place'],
  );
});

test('solid-effect-writes-read-signal ignores reads in untracked or deferred call arguments', () => {
  const source = `import { createEffect, createSignal, untrack } from 'solid-js';
    const [count, setCount] = createSignal(0);
    createEffect(() => { queueMicrotask(() => count()); setCount((value) => value + 1); });
    createEffect(() => { untrack(() => count()); setCount((value) => value + 1); });`;
  assert.deepEqual(ruleIds(source), []);
});

test('Solid tracks async updater reads only before their first await', () => {
  const source = `${solidImport}const [count, setCount] = createSignal(Promise.resolve(0));
    createEffect(() => setCount(async () => {
      await Promise.resolve();
      return (await count()) + 1;
    }));
    createEffect(() => setCount(async () => {
      const previous = count();
      await Promise.resolve();
      return (await previous) + 1;
    }));`;
  assert.deepEqual(ruleIds(source), [loop]);
});

test('Solid effect rules recognize memo options and quoted or numeric initial-value keys', () => {
  const source = `${solidImport}const [count, setCount] = createSignal(0);
    const doubled = createMemo(() => count() * 2, 0, { name: 'doubled' });
    createEffect(() => setCount(doubled() + 1), { 'initial-value': 0, 0: '' });`;
  assert.deepEqual(ruleIds(source), [loop]);
  const quiet = `${solidImport}const [count, setCount] = createSignal(0);
    const doubled = createMemo(() => count() * 2, 0, { equals: () => true });
    createEffect(() => setCount(doubled() + 1));
    createEffect(() => setCount(count() + 1), { 'effect': () => {} });`;
  assert.deepEqual(ruleIds(quiet), []);
});

test('async effect rules find reads after awaits inside both branches', () => {
  const source = `${vueImport}const query = ref('');
    watchEffect(async () => {
      if (Math.random() > 0.5) { await fetch('/a'); console.log(query.value); }
      else { await fetch('/b'); }
    });`;
  assert.deepEqual(ruleIds(source, 'use-search.ts'), ['vue-async-effect-callback']);
});

test('async effect rules distinguish nested jumps from jumps that skip the pause', () => {
  const source = `${vueImport}const query = ref('');
    watchEffect(async () => {
      do {
        for (const topic of ['skip']) { if (topic) continue; }
        await fetch('/pause');
      } while (Math.random() > 0.5);
      console.log(query.value);
    });`;
  assert.deepEqual(ruleIds(source, 'use-search.ts'), ['vue-async-effect-callback']);
  const quiet = `${vueImport}const query = ref('');
    watchEffect(async () => {
      outer: do {
        for (const topic of ['skip']) { if (topic) break outer; }
        await fetch('/pause');
      } while (Math.random() > 0.5);
      console.log(query.value);
    });`;
  assert.deepEqual(ruleIds(quiet, 'use-search.ts'), []);
});

test('async effect rules ignore pauses that a caught throw can skip', () => {
  const source = `${vueImport}const query = ref('');
    watchEffect(async () => {
      try {
        if (Math.random() > 0.5) {
          if (Math.random() > 0.5) throw new Error('early');
          await fetch('/a');
        } else await fetch('/b');
      } catch {}
      console.log(query.value);
    });`;
  assert.deepEqual(ruleIds(source, 'use-search.ts'), []);
});

test('svelte-async-effect-callback ignores type-only class field reads', () => {
  const source = `export class Search {
    query = $state('');
    constructor() {
      $effect(async () => {
        await fetch('/warm');
        type Query = typeof this.query;
        const initial: Query = '';
        console.log(initial);
      });
    }
  }`;
  assert.deepEqual(ruleIds(source, 'search.svelte.ts'), []);
});

test('signal effect rules only follow stable named declarations', () => {
  const solid = `${solidImport}const [count, setCount] = createSignal(0);
    function bump() { setCount(count() + 1); }
    bump = () => undefined;
    createEffect(bump);`;
  const vue = `${vueImport}const label = ref('');
    async function sync() { await fetch('/ping'); console.log(label.value); }
    sync = async () => undefined;
    watchEffect(sync);`;
  const shadowed = `${solidImport}const [count, setCount] = createSignal(0);
    function bump() { setCount(count() + 1); }
    function irrelevant() { let bump = () => undefined; bump = () => undefined; return bump; }
    createEffect(bump);`;
  assert.deepEqual(ruleIds(solid), []);
  assert.deepEqual(ruleIds(vue), []);
  assert.deepEqual(ruleIds(shadowed), [loop]);
});

test('signal mutation rules treat helper parameter initializers as unknown notifications', () => {
  const source = `${solidImport}export function Board() {
    const [items, setItems] = createSignal<string[]>([]);
    function flush(_notification = setItems([...items()])) {}
    const keep = (previous: string[]) => {
      flush();
      return previous;
    };
    const add = () => {
      items().push('x');
      setItems(keep);
    };
    return add;
  }`;
  // The initializer makes the helper unanalyzable, which is unknown rather than a proven notification.
  assert.deepEqual(ruleIds(source, 'board.tsx'), ['solid-signal-mutated-in-place']);
});

test('signal mutation rules treat destructured helper parameters as unknown notifications', () => {
  const source = `${solidImport}export function Board() {
    const [items, setItems] = createSignal<string[]>([]);
    const arg = {
      get value() {
        setItems([...items()]);
        return 1;
      },
    };
    function flush({ value }: { value: number }) {}
    const keep = (previous: string[]) => {
      flush(arg);
      return previous;
    };
    const add = () => {
      items().push('x');
      setItems(keep);
    };
    return add;
  }`;
  // A destructured parameter is unanalyzable too, so the helper effect stays unknown.
  assert.deepEqual(ruleIds(source, 'board.tsx'), ['solid-signal-mutated-in-place']);
});

test('signal mutation rules bound recursive helper analysis for shared helper graphs', () => {
  const helpers = ['function f0() {}'];
  for (let i = 1; i <= 24; i += 1) {
    helpers.push(`function f${i}() { f${i - 1}(); f${i - 1}(); }`);
  }
  const source = `${solidImport}export function Board() {
    const [items, setItems] = createSignal<string[]>([]);
    ${helpers.join('\n    ')}
    const keep = (previous: string[]) => {
      f24();
      return previous;
    };
    const add = () => {
      items().push('x');
      setItems(keep);
    };
    return add;
  }`;
  // The shared graph notifies nowhere, so the mutation stays stale.
  assert.deepEqual(ruleIds(source, 'board.tsx'), ['solid-signal-mutated-in-place']);
});

test('signal mutation rules require notifications on every continuing updater path', () => {
  const solid = `${solidImport}export function Board(cond: boolean) {
    const [items, setItems] = createSignal<string[]>([]);
    const conditional = () => setItems((previous) => {
      previous.push('a');
      if (cond) setItems([...previous]);
      return previous;
    });
    const siblingBranch = () => setItems((previous) => {
      if (cond) previous.push('b');
      else setItems([...previous]);
      return previous;
    });
    const caughtThrow = () => setItems((previous) => {
      previous.push('c');
      try {
        if (cond) throw new Error('skip');
        setItems([...previous]);
      } catch {}
      return previous;
    });
    const bothBranches = () => setItems((previous) => {
      previous.push('d');
      if (cond) {
        setItems([...previous]);
        return previous;
      }
      setItems([...previous]);
      return previous;
    });
    const viaFinally = () => setItems((previous) => {
      previous.push('e');
      try {
        if (cond) throw new Error('abort');
      } catch {} finally {
        setItems([...previous]);
      }
      return previous;
    });
    return { conditional, siblingBranch, caughtThrow, bothBranches, viaFinally };
  }`;
  assert.deepEqual(ruleIds(solid, 'board.tsx'), [
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
  ]);
});

test('signal mutation rules do not treat passing the updater parameter back to set() as a notification', () => {
  const solid = `${solidImport}export function Board() {
    const [items, setItems] = createSignal<string[]>([]);
    const direct = () => setItems((previous) => {
      previous.push('a');
      setItems(previous);
      return previous;
    });
    const outer = () => {
      items().push('b');
      setItems((previous) => {
        setItems(previous);
        return previous;
      });
    };
    return { direct, outer };
  }`;
  assert.deepEqual(ruleIds(solid, 'board.tsx'), ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place']);
  const angular = `${angularImport}export class Cart {
    readonly items = signal<string[]>([]);
    add() {
      this.items.update((items) => {
        items.push('x');
        this.items.set(items);
        return items;
      });
    }
  }`;
  assert.deepEqual(ruleIds(angular, 'cart.component.ts'), ['angular-signal-mutated-in-place']);
});

test('signal mutation rules recognize imported deferred calls, method updaters, uncalled closures, and sync wrappers', () => {
  const solid = `${solidImport}import { nextTick } from 'node:process';
  import { batch } from 'solid-js';
  export function Board() {
    const [items, setItems] = createSignal<string[]>([]);
    const deferred = () => {
      items().push('a');
      setItems((previous) => {
        nextTick(() => setItems([...previous]));
        return previous;
      });
    };
    const uncalledClosure = () => setItems((previous) => {
      const unused = () => { previous = [...previous]; };
      previous.push('b');
      return previous;
    });
    const batched = () => setItems((previous) => {
      previous.push('c');
      batch(() => setItems([...previous]));
      return previous;
    });
    const batchedIdle = () => setItems((previous) => {
      previous.push('e');
      batch(() => undefined);
      return previous;
    });
    const iterated = () => {
      items().push('d');
      setItems((previous) => {
        [1].forEach(() => setItems([...previous]));
        return previous;
      });
    };
    return { deferred, uncalledClosure, batched, batchedIdle, iterated };
  }`;
  // The batch wrapper was read, so an idle callback proves a notifying one is what keeps `batched` quiet.
  assert.deepEqual(ruleIds(solid, 'board.tsx'), [
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
  ]);
  const angular = `${angularImport}export class Cart {
    readonly items = signal<string[]>([]);
    private flush() { this.items.set([...this.items()]); }
    private append(items: string[]) { items.push('x'); return items; }
    addByMethod() { this.items.update(this.append); }
    addWithPrivateFlush() {
      this.items.update((items) => {
        items.push('y');
        this.flush();
        return items;
      });
    }
  }`;
  assert.deepEqual(ruleIds(angular, 'cart.component.ts'), ['angular-signal-mutated-in-place']);
});

test('signal mutation rules count writes in immediately invoked functions at their call site', () => {
  const scan = (body: string) =>
    ruleIds(
      `${solidImport}export function Board() {
      const [items, setItems] = createSignal<string[]>([]);
      const add = (item: string) => { ${body} };
      return { add };
    }`,
      'board.tsx',
    );

  assert.deepEqual(scan(`items().push('a'); (() => setItems([...items()]))();`), []);
  assert.deepEqual(scan(`items().push('a'); (function () { setItems([...items()]); })();`), []);
  assert.deepEqual(scan(`items().push('a'); (() => setItems([...items()])) as () => void;`), [
    'solid-signal-mutated-in-place',
  ]);
  assert.deepEqual(scan(`(() => setItems([...items()]))(); items().push('a');`), ['solid-signal-mutated-in-place']);
});

test('signal mutation rules ignore method updaters the class can replace', () => {
  const scan = (body: string) =>
    ruleIds(
      `${angularImport}export class Cart {
      readonly items = signal<string[]>([]);
      append(items: string[]) { items.push('x'); return items; }
      private stable(items: string[]) { items.push('y'); return items; }
      ${body}
    }`,
      'cart.component.ts',
    );

  assert.deepEqual(scan('add() { this.items.update(this.append); }'), []);
  assert.deepEqual(
    scan(`add() { this.append = (items: string[]) => [...items, 'z']; this.items.update(this.append); }`),
    [],
  );
  assert.deepEqual(scan('add() { this.items.update(this.stable); }'), ['angular-signal-mutated-in-place']);
  assert.deepEqual(
    scan(`add() { this.stable = (items: string[]) => [...items, 'z']; this.items.update(this.stable); }`),
    [],
  );
});

test('signal mutation rules defer only imports whose module and export name a known scheduler', () => {
  const scan = (imports: string, statement: string) =>
    ruleIds(
      `${solidImport}${imports}
    export function Board() {
      const [items, setItems] = createSignal<string[]>([]);
      const add = (item: string) => {
        items().push(item);
        setItems((previous) => { ${statement} return previous; });
      };
      return { add };
    }`,
      'board.tsx',
    );

  for (const [imports, statement] of [
    [`import { nextTick } from 'node:process';`, 'nextTick(() => setItems([...previous]));'],
    [`import { nextTick } from 'process';`, 'nextTick(() => setItems([...previous]));'],
    [`import { setTimeout } from 'node:timers';`, 'setTimeout(() => setItems([...previous]), 0);'],
  ])
    assert.deepEqual(scan(imports, statement), ['solid-signal-mutated-in-place'], imports);
  for (const [imports, statement] of [
    [`import { nextTick as runNow } from './clock';`, 'runNow(() => setItems([...previous]));'],
    [`import { setInterval } from './clock';`, 'setInterval(() => setItems([...previous]));'],
    [`import { nextTick as runNow } from 'node:process/promises';`, 'runNow(() => setItems([...previous]));'],
  ])
    // A project import is not a known scheduler, so its callback is not deferred; the opaque call is no proof of a
    // notification either.
    assert.deepEqual(scan(imports, statement), ['solid-signal-mutated-in-place'], imports);
  // A local helper whose body notifies still suppresses the finding, so only real schedulers are deferred.
  assert.deepEqual(scan('', 'function flush() { setItems([...previous]); } flush();'), []);
});

test('signal mutation rules count a finalizer exit only on a path that reaches it', () => {
  assert.deepEqual(
    scanUpdater(`try { setItems([...previous]); } finally { if (flag) return previous; } return previous;`),
    [],
  );
  assert.deepEqual(
    scanUpdater(`try { if (flag) setItems([...previous]); } finally { if (flag) return previous; } return previous;`),
    ['solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules treat a do loop body as always running at least once', () => {
  assert.deepEqual(scanUpdater(`do { setItems([...previous]); } while (false); return previous;`), []);
  assert.deepEqual(scanUpdater(`do { setItems([...previous]); } while (flag); return previous;`), []);
  assert.deepEqual(scanUpdater(`while (flag) { setItems([...previous]); } return previous;`), [
    'solid-signal-mutated-in-place',
  ]);
  assert.deepEqual(scanUpdater(`for (const step of []) { if (step) setItems([...previous]); } return previous;`), [
    'solid-signal-mutated-in-place',
  ]);
});

test('signal mutation rules run enclosing finalizers for a quiet return out of a try', () => {
  assert.deepEqual(
    scanUpdater(
      `if (flag) { try { previous.push('x'); return previous; } finally { setItems([...previous]); } } return previous;`,
    ),
    ['solid-signal-mutated-in-place'],
  );
  assert.deepEqual(
    scanUpdater(
      `if (flag) { try { previous.push('x'); return previous; } catch { previous.push('y'); } } return previous;`,
    ),
    ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place', 'solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules analyze the comma operand that follows a mutation', () => {
  assert.deepEqual(scanUpdater(`(previous.push('x'), setItems([...previous])); return previous;`), []);
  assert.deepEqual(scanUpdater(`(previous.push('x'), 0); return previous;`), [
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
  ]);
});

test('signal mutation rules require a notification to run, not only to end the path', () => {
  const helpers = `function abort(): string[] { throw new Error('abort'); }
      function guard(previous: string[]): string[] { try { return previous; } finally { throw new Error('abort'); } }`;

  // A helper that always throws never hands the setter a value, so the mutation stays stale.
  assert.deepEqual(scanUpdater(`previous.push('a'); abort(); return previous;`, helpers), [
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
  ]);
  // A finalizer that throws replaces the pending return instead of completing it.
  assert.deepEqual(scanUpdater(`previous.push('a'); guard(previous); return previous;`, helpers), [
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
  ]);
  assert.deepEqual(scanUpdater(`previous.push('a'); return previous;`), [
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
  ]);
});

test('signal switch paths retain conditional fallthrough and the target of a labeled break', () => {
  const update = 'setItems([...previous]);';
  const choose = `switch (flag) { case true: if (flag) { ${update} break; } default: ${update} }`;
  assert.deepEqual(scanUpdater(`${choose} return previous;`), []);
  const loop = `outer: do { switch (flag) { case true: break outer; } ${update} } while (false);`;
  assert.deepEqual(scanUpdater(`${loop} return previous;`), ['solid-signal-mutated-in-place']);
  assert.deepEqual(scanUpdater(`${loop} ${update} return previous;`), []);
});

test('signal mutation rules follow mandatory loop expressions and switch fallthrough', () => {
  // A `for` initializer runs before the body can be skipped, so it already notifies readers.
  assert.deepEqual(scanUpdater(`for (setItems([...previous]); false; ) {} return previous;`), []);
  // A clause that completes normally continues into the next one, which notifies.
  assert.deepEqual(scanUpdater(`switch (flag) { case true: default: setItems([...previous]); } return previous;`), []);
  // An explicit `break` still exits the switch before the notification.
  assert.deepEqual(
    scanUpdater(`switch (flag) { case true: break; default: setItems([...previous]); } return previous;`),
    ['solid-signal-mutated-in-place'],
  );
  // A `for` increment that a `break` skips does not notify either.
  assert.deepEqual(scanUpdater(`for (let i = 0; i < 2; i++, setItems([...previous])) { break; } return previous;`), [
    'solid-signal-mutated-in-place',
  ]);
});

test('signal mutation rules follow a parameter rewritten by an invoked closure', () => {
  // The immediately invoked closure replaces the parameter with a copy before the push.
  assert.deepEqual(scanUpdater(`(() => { previous = [...previous]; })(); previous.push('a'); return previous;`), []);
  // A named helper the body calls runs the same way.
  assert.deepEqual(
    scanUpdater(`const swap = () => { previous = [...previous]; }; swap(); previous.push('a'); return previous;`),
    [],
  );
  // A closure that is never called leaves the parameter alone.
  assert.deepEqual(
    scanUpdater(`const unused = () => { previous = [...previous]; }; previous.push('a'); return previous;`),
    ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules count only immediately invoked writes that run synchronously', () => {
  const scan = (body: string) =>
    ruleIds(
      `${solidImport}export function Board() {
      const [items, setItems] = createSignal<string[]>([]);
      const add = (item: string) => {
        items().push(item);
        ${body}
      };
      return { add };
    }`,
      'board.tsx',
    );

  // A nested immediately invoked function still runs before the outer call returns.
  assert.deepEqual(scan(`(() => { (() => setItems([...items()]))(); })();`), []);
  // A generator body does not run until the iterator is advanced.
  assert.deepEqual(scan(`(function* () { setItems([...items()]); })();`), ['solid-signal-mutated-in-place']);
  // A write after an `await` has not run when the call returns.
  assert.deepEqual(scan(`void (async () => { await Promise.resolve(); setItems([...items()]); })();`), [
    'solid-signal-mutated-in-place',
  ]);
  assert.deepEqual(scan(`void (async () => { setItems([...items()]); await Promise.resolve(); })();`), []);
});

test('signal mutation rules trust only methods the class cannot replace or override', () => {
  const scan = (body: string) =>
    ruleIds(
      `${angularImport}export class Cart {
      readonly items = signal<string[]>([]);
      private stable(items: string[]) { items.push('y'); return items; }
      ${body}
    }`,
      'cart.component.ts',
    );

  assert.deepEqual(scan(`add() { this.items.update(this.stable); }`), ['angular-signal-mutated-in-place']);
  assert.deepEqual(
    scan(`add() { this.stable = (items: string[]) => [...items, 'z']; this.items.update(this.stable); }`),
    [],
  );
  // A statically named element access replaces the same member a dot assignment does.
  assert.deepEqual(
    scan(`add() { (this as any)['stable'] = (items: string[]) => [...items, 'z']; this.items.update(this.stable); }`),
    [],
  );
  // So does an assignment through a stable alias of `this`.
  assert.deepEqual(
    scan(
      `add() { const self: any = this; self.stable = (items: string[]) => [...items, 'z']; this.items.update(this.stable); }`,
    ),
    [],
  );

  // A subclass replaces a static method for `this` inside an inherited static method.
  assert.deepEqual(
    ruleIds(
      `${angularImport}export class Cart {
      static readonly items = signal<string[]>([]);
      static append(items: string[]) { items.push('y'); return items; }
      static add() { this.items.update(this.append); }
    }
    export class CustomCart extends Cart {
      static override append(items: string[]) { return [...items, 'z']; }
    }`,
      'cart.component.ts',
    ),
    [],
  );
  // A private static member cannot be overridden, so it still describes the updater.
  assert.deepEqual(
    ruleIds(
      `${angularImport}export class Cart {
      static readonly items = signal<string[]>([]);
      private static append(items: string[]) { items.push('y'); return items; }
      static add() { this.items.update(this.append); }
    }`,
      'cart.component.ts',
    ),
    ['angular-signal-mutated-in-place'],
  );
});

test('signal mutation rules leave an updater unknown when a write replaced the stored value', () => {
  const scan = (body: string) =>
    ruleIds(
      `${angularImport}export class Cart {
      readonly items = signal<string[]>([]);
      add() { this.items.update((previous) => { ${body} }); }
    }`,
      'cart.component.ts',
    );

  // The `.set([])` replaces the stored array, so the push changes a value the signal no longer holds.
  assert.deepEqual(scan(`this.items.set([]); previous.push('x'); return previous;`), []);
  // A write after the push cannot make the push itself stale.
  assert.deepEqual(scan(`previous.push('x'); this.items.set([]); return previous;`), []);
  assert.deepEqual(scan(`previous.push('x'); this.items.set([...previous]); return previous;`), []);
  assert.deepEqual(scan(`previous.push('x'); return previous;`), ['angular-signal-mutated-in-place']);
});

test('signal mutation rules treat a project declaration file as opaque, not as a safe library call', () => {
  const source = `${solidImport}import * as store from './store';
  export function Board() {
    const [items, setItems] = createSignal<string[]>([]);
    const add = (item: string) => {
      items().push(item);
      setItems((previous) => { previous.push('b'); store.flush(); return previous; });
    };
    return { add };
  }`;
  // The project declaration is opaque rather than a safe library call, so its call is unknown: the mutation is not
  // proven stale, but an unknown effect is not proof of a notification either.
  assert.deepEqual(ruleIds(source, 'board.tsx', { 'store.d.ts': 'export declare function flush(): void;' }), [
    'solid-signal-mutated-in-place',
  ]);
  const control = `${solidImport}export function Board() {
    const [items, setItems] = createSignal<string[]>([]);
    const add = (item: string) => {
      items().push(item);
      setItems((previous) => { previous.push('b'); console.log(previous); return previous; });
    };
    return { add };
  }`;
  // A runtime library call still stays safe, so a read-only call does not hide the mutation.
  assert.deepEqual(ruleIds(control, 'board.tsx'), ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place']);
});

test('signal mutation rules follow only the code that runs while the updater runs', () => {
  // A closure nothing calls cannot rewrite the parameter, however it names the helper.
  assert.deepEqual(
    scanUpdater(
      `const unused = () => { swap(); }; const swap = () => { previous = [...previous]; }; previous.push('a'); return previous;`,
    ),
    ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place'],
  );
  // A generator body never starts, and an async body resumes only after its first await.
  assert.deepEqual(
    scanUpdater(`(function* () { previous = [...previous]; })(); previous.push('a'); return previous;`),
    ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place'],
  );
  assert.deepEqual(
    scanUpdater(
      `void (async () => { await Promise.resolve(); previous = [...previous]; })(); previous.push('a'); return previous;`,
    ),
    ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place'],
  );
  // A synchronous array callback, an object-literal method and a stable alias all run the rewrite.
  assert.deepEqual(
    scanUpdater(`[1].forEach(() => { previous = [...previous]; }); previous.push('a'); return previous;`),
    [],
  );
  assert.deepEqual(
    scanUpdater(
      `const helper = { swap() { previous = [...previous]; } }; helper.swap(); previous.push('a'); return previous;`,
    ),
    [],
  );
  assert.deepEqual(
    scanUpdater(
      `const swap = () => { previous = [...previous]; }; const run = swap; run(); previous.push('a'); return previous;`,
    ),
    [],
  );
});

test('signal mutation rules keep unbound methods, nested classes and later aliases out of a notification', () => {
  // An unbound method loses `this`, so its `this`-dependent notification never runs.
  assert.deepEqual(
    ruleIds(
      `${angularImport}export class Cart {
      readonly items = signal<string[]>([]);
      private stable(value: string[]) { this.items.set([...value]); return value; }
      add() { this.items().push('x'); this.items.update(this.stable); }
    }`,
      'cart.component.ts',
    ),
    ['angular-signal-mutated-in-place'],
  );
  // A nested class writes its own `stable`, not the method the update receives.
  assert.deepEqual(
    ruleIds(
      `${angularImport}export class Cart {
      readonly items = signal<string[]>([]);
      private stable(value: string[]) { value.push('y'); return value; }
      add() { this.items.update(this.stable); }
      nested() {
        return class Inner {
          stable = (value: string[]) => value;
          replace() { this.stable = (value: string[]) => value; }
        };
      }
    }`,
      'cart.component.ts',
    ),
    ['angular-signal-mutated-in-place'],
  );
  // Clearing the alias after the member write does not undo the replacement.
  assert.deepEqual(
    ruleIds(
      `${angularImport}export class Cart {
      readonly items = signal<string[]>([]);
      private stable(value: string[]) { value.push('y'); return value; }
      add() {
        let self: Cart | undefined = this;
        self.stable = (value: string[]) => [...value];
        self = undefined;
        this.items.update(this.stable);
      }
    }`,
      'cart.component.ts',
    ),
    [],
  );
});

test('signal mutation rules track break and continue through loops', () => {
  // A `do` loop `break` leaves the loop before its condition, so the setter there never runs.
  assert.deepEqual(scanUpdater(`do { break; } while (setItems([...previous]), flag); return previous;`), [
    'solid-signal-mutated-in-place',
  ]);
  // A `continue` skips the rest of the body, so a setter after it is not on every path.
  assert.deepEqual(scanUpdater(`do { if (flag) continue; setItems([...previous]); } while (false); return previous;`), [
    'solid-signal-mutated-in-place',
  ]);
});

test('signal mutation rules carry quiet throws into the enclosing catch', () => {
  // A helper that always throws still reaches the catch, which notifies readers.
  assert.deepEqual(
    scanUpdater(
      `try { abort(); } catch { setItems([...previous]); } return previous;`,
      `function abort(): string[] { throw new Error('abort'); }`,
    ),
    [],
  );
  // A throw after the mutation is routed through its catch instead of skipping it.
  assert.deepEqual(
    scanUpdater(`try { previous.push('x'); throw 0; } catch { setItems([...previous]); } return previous;`),
    [],
  );
});

test('signal mutation rules require a setter argument to complete', () => {
  assert.deepEqual(
    scanUpdater(
      `previous.push('x'); setItems(crash(previous)); return previous;`,
      `function crash(value: string[]): string[] { throw new Error('crash'); }`,
    ),
    ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules follow a write before a mutation only on every path', () => {
  // The write is skipped on the other path, so the mutation is still stale there.
  assert.deepEqual(scanUpdater(`if (flag) setItems([]); previous.push('x'); return previous;`), [
    'solid-signal-mutated-in-place',
    'solid-signal-mutated-in-place',
  ]);
  // A write on every branch replaces the stored value before the mutation.
  assert.deepEqual(
    scanUpdater(`if (flag) { setItems([]); } else { setItems([...previous]); } previous.push('x'); return previous;`),
    [],
  );
});

test('signal mutation rules require an immediately invoked write on every path', () => {
  assert.deepEqual(
    ruleIds(
      `${solidImport}export function Board(flag: boolean) {
      const [items, setItems] = createSignal<string[]>([]);
      const add = () => { items().push('x'); (() => { if (flag) setItems([...items()]); })(); };
      return { add };
    }`,
      'board.tsx',
    ),
    ['solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules treat an unknown helper result as no notification', () => {
  assert.deepEqual(
    scanUpdater(`keepGoing(previous); return previous;`, 'declare function keepGoing(value: string[]): void;'),
    ['solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules match only the stored updater reference', () => {
  // A rest parameter is a fresh array, so passing it to the setter notifies readers.
  assert.deepEqual(
    ruleIds(
      `${solidImport}export function Board() {
      const [items, setItems] = createSignal<string[]>([]);
      const add = () => { items().push('x'); setItems((previous, ...rest: string[]) => { previous.push('y'); setItems(rest); return previous; }); };
      return { add };
    }`,
      'board.tsx',
    ),
    [],
  );
  // A helper receives the stored reference in its own parameter, so passing that parameter back is no notification.
  assert.deepEqual(
    scanUpdater(
      `previous.push('x'); flush(previous); return previous;`,
      `function flush(value: string[]) { setItems(value); }`,
    ),
    ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place'],
  );
  // A reassignment after the setter call does not change what the call received.
  assert.deepEqual(
    ruleIds(
      `${solidImport}export function Board() {
      let [items, setItems] = createSignal<string[]>([]);
      const add = () => { items().push('x'); setItems(items); };
      const reset = () => { [items, setItems] = createSignal<string[]>([]); };
      return { add, reset };
    }`,
      'board.tsx',
    ),
    ['solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules read await operands and for-await bodies', () => {
  // The operand of `await` is evaluated before the function suspends.
  assert.deepEqual(
    ruleIds(
      `${solidImport}export function Board() {
      const [items, setItems] = createSignal<string[]>([]);
      const add = () => { items().push('x'); void (async () => { await setItems([...items()]); })(); };
      return { add };
    }`,
      'board.tsx',
    ),
    [],
  );
  // A `for await` body runs only when the loop resumes.
  assert.deepEqual(
    ruleIds(
      `${solidImport}export function Board() {
      const [items, setItems] = createSignal<string[]>([]);
      const add = () => { items().push('x'); void (async () => { for await (const step of [] as string[]) { setItems([...items()]); } })(); };
      return { add };
    }`,
      'board.tsx',
    ),
    ['solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules treat a recursive call as reaching its notification', () => {
  // A notifying base case is reached through the recursion, so readers are notified.
  assert.deepEqual(
    scanUpdater(
      `previous.push('x'); recurse(previous, 2); return previous;`,
      `function recurse(value: string[], depth: number): string[] { if (depth > 0) return recurse(value, depth - 1); setItems([...value]); return value; }`,
    ),
    [],
  );
  // Mutually recursive helpers keep the analysis bounded.
  assert.deepEqual(
    scanUpdater(
      `previous.push('x'); ping(previous); return previous;`,
      `function ping(value: string[]): string[] { return pong(value); }
      function pong(value: string[]): string[] { return ping(value); }`,
    ),
    [],
  );
});

test('signal mutation rules carry a do loop body write to its successor', () => {
  // A `do` body runs at least once, so a setter there replaces the stored value before the mutation.
  assert.deepEqual(
    scanUpdater(`do { setItems([...previous]); } while (false); previous.push('x'); return previous;`),
    [],
  );
  // A jump before the write can still leave the loop without replacing it.
  assert.deepEqual(
    scanUpdater(`do { if (flag) break; setItems([...previous]); } while (false); previous.push('x'); return previous;`),
    ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place'],
  );
  assert.deepEqual(
    scanUpdater(
      `do { if (flag) continue; setItems([...previous]); } while (false); previous.push('x'); return previous;`,
    ),
    ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules treat a rest parameter helper argument as a new array', () => {
  // The rest array is a new array that contains the stored reference, so passing it to the setter notifies readers.
  assert.deepEqual(
    scanUpdater(
      `previous.push('x'); flush(previous); return previous;`,
      `function flush(...values: unknown[]) { setItems(values as unknown as string[]); }`,
    ),
    [],
  );
  // A helper that does not write the signal leaves the mutation stale.
  assert.deepEqual(
    scanUpdater(
      `previous.push('x'); flush(previous); return previous;`,
      `function flush(...values: unknown[]) { console.log(values.length); }`,
    ),
    ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules stop binding a helper parameter after it is reassigned', () => {
  // The setter receives the helper's copy, so the mutation on the stored value is not stale.
  assert.deepEqual(
    scanUpdater(
      `previous.push('x'); flush(previous); return previous;`,
      `function flush(value: string[]) { value = [...value]; setItems(value); }`,
    ),
    [],
  );
  // A reassignment after the setter call does not change what the call received.
  assert.deepEqual(
    scanUpdater(
      `previous.push('x'); flush(previous); return previous;`,
      `function flush(value: string[]) { setItems(value); value = [...value]; }`,
    ),
    ['solid-signal-mutated-in-place', 'solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules keep a paired accessor alias stable at the setter call', () => {
  // A later reassignment does not change the getter the call already received.
  assert.deepEqual(
    ruleIds(
      `${solidImport}export function Board() {
      const [items, setItems] = createSignal<string[]>([]);
      const add = () => {
        let accessor = items;
        items().push('x');
        setItems(accessor as unknown as (previous: string[]) => string[]);
        accessor = (() => []) as unknown as typeof items;
      };
      return { add };
    }`,
      'board.tsx',
    ),
    ['solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules recognize the getter value through a stable alias', () => {
  // A stable local initialized from the getter holds the stored reference, so the setter is not a notification.
  assert.deepEqual(
    ruleIds(
      `${solidImport}export function Board() {
      const [items, setItems] = createSignal<string[]>([]);
      const add = () => {
        const current = items();
        items().push('x');
        setItems(current);
      };
      return { add };
    }`,
      'board.tsx',
    ),
    ['solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules follow a stable alias into a helper parameter', () => {
  // The alias still holds the stored reference, so the helper's setter call is not a notification.
  assert.deepEqual(
    ruleIds(
      `${solidImport}export function Board() {
      const [items, setItems] = createSignal<string[]>([]);
      function flush(value: string[]) { setItems(value); }
      const add = () => setItems((previous) => {
        previous.push('x');
        const alias = previous;
        flush(alias);
        return previous;
      });
      return { add };
    }`,
      'board.tsx',
    ),
    ['solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules skip an explicit this parameter', () => {
  // The erased `this` parameter is not the value the setter passes.
  assert.deepEqual(
    ruleIds(
      `${solidImport}export function Board() {
      const [items, setItems] = createSignal<string[]>([]);
      function append(this: unknown, previous: string[]) { previous.push('x'); return previous; }
      const add = () => setItems(append);
      return { add };
    }`,
      'board.tsx',
    ),
    ['solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules carry a throw from its operand into the catch', () => {
  // The operand completes before the throw, so the catch still notifies readers.
  assert.deepEqual(
    scanUpdater(`try { throw (previous.push('x'), 0); } catch { setItems([...previous]); } return previous;`),
    [],
  );
  // A finalizer runs on the throwing path the same way.
  assert.deepEqual(
    scanUpdater(`try { throw (previous.push('x'), 0); } finally { setItems([...previous]); } return previous;`),
    [],
  );
});

test('signal mutation rules evaluate the first mandatory case expression of a switch', () => {
  // JavaScript evaluates the case expressions in search order, so the first one always runs.
  assert.deepEqual(
    scanUpdater(`switch (flag) { case (setItems([...previous]), true): break; default: break; } return previous;`),
    [],
  );
  // A later case expression only runs when the earlier cases did not match.
  assert.deepEqual(
    scanUpdater(`switch (Number(flag)) { case 0: break; case (setItems([...previous]), 1): break; } return previous;`),
    ['solid-signal-mutated-in-place'],
  );
});

test('signal mutation rules keep an unbound this-reading method out of a notification', () => {
  const source = `${angularImport}export class Cart {
    readonly items = signal<string[]>([]);
    readonly label = 'x';
    private fresh(value: string[]) { const l = this.label; return [...value, l]; }
    add() { this.items().push('y'); this.items.update(this.fresh); }
  }`;
  // The method loses its receiver, so the read throws and the update never notifies readers.
  assert.deepEqual(ruleIds(source, 'cart.component.ts'), ['angular-signal-mutated-in-place']);
});

test('signal mutation rules ignore a this read a closure the updater never calls captures', () => {
  const scan = (body: string) =>
    ruleIds(
      `${angularImport}export class Cart {
      readonly items = signal<string[]>([]);
      readonly label = 'x';
      private fresh(value: string[]) { ${body} }
      add(item: string) { this.items().push(item); this.items.update(this.fresh); }
    }`,
      'cart.component.ts',
    );

  // Creating a closure that captures `this` does not read it, so the method still hands the setter a fresh array.
  assert.deepEqual(scan(`const unused = () => this.label; return [...value];`), []);
  // A read the method executes still throws before the update can hand the setter a new value.
  assert.deepEqual(scan(`return [...value, (() => this.label)()];`), ['angular-signal-mutated-in-place']);
});

test('signal mutation rules track a captured alias of this in a nested function', () => {
  const source = `${angularImport}export class Cart {
    readonly items = signal<string[]>([]);
    private stable(value: string[]) { value.push('y'); return value; }
    add() {
      const self: any = this;
      function replace() { self.stable = (p: string[]) => [...p]; }
      replace();
      this.items.update(this.stable);
    }
  }`;
  // The nested function binds its own `this`, but the captured alias still replaces the method.
  assert.deepEqual(ruleIds(source, 'cart.component.ts'), []);
});

test('signal mutation rules ignore an object literal method replaced before the call', () => {
  const scan = (body: string) =>
    ruleIds(
      `${angularImport}export class Cart {
      readonly items = signal<string[]>([]);
      add(item: string) {
        const helper = { append(p: string[]) { p.push(item); return p; } };
        ${body}
      }
    }`,
      'cart.component.ts',
    );
  // The call receives the replacement, so the literal method no longer describes it.
  assert.deepEqual(scan(`helper.append = (p: string[]) => [...p]; this.items.update(helper.append);`), []);
  // A replacement after the call does not change what the call received.
  assert.deepEqual(scan(`this.items.update(helper.append); helper.append = (p: string[]) => [...p];`), [
    'angular-signal-mutated-in-place',
  ]);
});
