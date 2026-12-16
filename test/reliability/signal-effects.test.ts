import assert from 'node:assert/strict';
import test from 'node:test';

import { ruleIds } from './signal-fixtures.js';
import { assertLinearTime } from '../shared/linear-time.js';

const solidImport = "import { createEffect, createMemo, createSignal, untrack } from 'solid-js';\n";
const angularImport = "import { computed, effect, signal } from '@angular/core';\n";
const vueImport = "import { reactive, ref, watch, watchEffect } from 'vue';\n";

test('solid-async-effect-callback reports a signal read after the first await', () => {
  const source = `${solidImport}const [userId] = createSignal(1);
    const label = createMemo(() => String(userId()));
    createEffect(async () => {
      const response = await fetch('/me');
      console.log(response.status, userId());
    });
    createEffect(async () => {
      await fetch('/ping');
      console.log(label());
    });`;
  assert.deepEqual(ruleIds(source), ['solid-async-effect-callback', 'solid-async-effect-callback']);
});

test('solid-async-effect-callback stays quiet when every read comes before the first await', () => {
  const source = `${solidImport}const [userId, setUserId] = createSignal(1);
    createEffect(async () => {
      const id = userId();
      const response = await fetch('/users/' + userId());
      setUserId(id + 1);
      console.log(response.status, untrack(() => userId()));
    });
    createEffect((previous) => previous, async () => {
      await fetch('/later');
      console.log(userId());
    });`;
  assert.deepEqual(ruleIds(source), []);
});

test('angular-async-effect-callback reports a class signal read after an await', () => {
  const source = `${angularImport}export class Profile {
    readonly id = signal(1);
    readonly label = computed(() => String(this.id()));
    constructor() {
      effect(async () => {
        await fetch('/ready');
        console.log(this.label());
      });
    }
  }`;
  assert.deepEqual(ruleIds(source, 'profile.component.ts'), ['angular-async-effect-callback']);
});

test('angular-async-effect-callback ignores reads before the await and writes after it', () => {
  const source = `${angularImport}export class Profile {
    readonly id = signal(1);
    readonly loaded = signal(false);
    constructor() {
      effect(async () => {
        const id = this.id();
        await fetch('/users/' + id);
        this.loaded.set(true);
      });
    }
  }`;
  assert.deepEqual(ruleIds(source, 'profile.component.ts'), []);
});

test('Vue effects can compare their output before assigning it after an await', () => {
  const source = `${vueImport}import isEqual from 'lodash/isEqual';
    const state = reactive({ options: [], other: [] });
    watchEffect(async () => {
      const options = await load();
      if (!isEqual(state.options, options)) { state.options = options; }
    });`;
  assert.deepEqual(ruleIds(source), []);
  assert.deepEqual(ruleIds(source.replace('state.options =', 'state.other =')), ['vue-async-effect-callback']);
  assert.deepEqual(ruleIds(source.replace('lodash/isEqual', './local')), ['vue-async-effect-callback']);
});

test('vue-async-effect-callback reports a ref or reactive read after an await, not watch or writes', () => {
  const reported = `${vueImport}const query = ref('');
    const filters = reactive({ page: 1 });
    watchEffect(async () => {
      await fetch('/warm');
      console.log(query.value, filters.page);
    });`;
  assert.deepEqual(ruleIds(reported, 'use-search.ts'), ['vue-async-effect-callback']);
  const reactiveOnly = `${vueImport}const filters = reactive({ page: 1 });
    watchEffect(async () => {
      await fetch('/warm');
      console.log(filters.page);
    });`;
  assert.deepEqual(ruleIds(reactiveOnly, 'use-search.ts'), ['vue-async-effect-callback']);
  const quiet = `${vueImport}const query = ref('');
    const results = ref<string[]>([]);
    watchEffect(async () => {
      const response = await fetch('/search?q=' + query.value);
      results.value = await response.json();
      results.value.push('done');
    });
    watch(query, async () => {
      await fetch('/warm');
      console.log(query.value);
    });`;
  assert.deepEqual(ruleIds(quiet, 'use-search.ts'), []);
});

test('svelte-async-effect-callback reports rune state read after an await in a rune file only', () => {
  const source = `let count = $state(0);
    let doubled = $derived(count * 2);
    $effect(async () => {
      await fetch('/sync');
      console.log(doubled);
    });
    export {};`;
  assert.deepEqual(ruleIds(source, 'counter.svelte.ts'), ['svelte-async-effect-callback']);
  assert.deepEqual(ruleIds(source, 'Counter.svelte.loadwise-script.ts'), ['svelte-async-effect-callback']);
  assert.deepEqual(ruleIds(source, 'counter.ts'), []);
  const local = `function $state<T>(value: T) { return value; }
    function $effect(run: () => unknown) { void run(); }
    let count = $state(0);
    $effect(async () => { await fetch('/sync'); console.log(count); });
    export {};`;
  assert.deepEqual(ruleIds(local, 'counter.svelte.ts'), []);
});

test('svelte-async-effect-callback ignores state written after the await', () => {
  const source = `let items = $state<string[]>([]);
    let query = $state('');
    $effect(async () => {
      const response = await fetch('/search?q=' + query);
      items = await response.json();
      items.push('done');
    });
    export {};`;
  assert.deepEqual(ruleIds(source, 'search.svelte.ts'), []);
});

test('solid-effect-writes-read-signal reports an unconditional write of a value derived from the read', () => {
  const source = `${solidImport}const [count, setCount] = createSignal(0);
    createEffect(() => setCount(count() + 1));
    const [items, setItems] = createSignal<number[]>([]);
    createEffect(() => {
      console.log(items().length);
      setItems([...items(), 1]);
    });`;
  assert.deepEqual(ruleIds(source), ['solid-effect-writes-read-signal', 'solid-effect-writes-read-signal']);
});

test('solid-effect-writes-read-signal ignores guarded, settling, untracked and other-signal writes', () => {
  const source = `${solidImport}const [count, setCount] = createSignal(0);
    const [ready, setReady] = createSignal(false);
    const [total, setTotal] = createSignal(0);
    createEffect(() => { if (count() < 10) setCount(count() + 1); });
    createEffect(() => { console.log(ready()); setReady(true); });
    createEffect(() => { setCount(untrack(() => count()) + 1); });
    createEffect(() => { setTotal(count() * 2); });
    createEffect(() => { if (total() > 5) return; setTotal(total() + count()); });`;
  assert.deepEqual(ruleIds(source), []);
});

test('solid-effect-writes-read-signal ignores arithmetic and templates over other signals, which settle', () => {
  const source = `${solidImport}const [price] = createSignal(1);
    const [quantity] = createSignal(1);
    const [name] = createSignal('');
    const [total, setTotal] = createSignal(0);
    const [label, setLabel] = createSignal('');
    createEffect(() => { setTotal(price() * quantity()); console.log(total()); });
    createEffect(() => { setLabel(\`Hello \${name()}\`); document.title = label(); });`;
  assert.deepEqual(ruleIds(source), []);
  const selfReading = `${solidImport}const [label, setLabel] = createSignal('');
    const [count, setCount] = createSignal(0);
    createEffect(() => { setLabel(\`\${label()}!\`); });
    createEffect(() => { const current = count(); setCount(current + 1); });`;
  assert.deepEqual(ruleIds(selfReading), ['solid-effect-writes-read-signal', 'solid-effect-writes-read-signal']);
  const captured = `${solidImport}const [count, setCount] = createSignal(0);
    const snapshot = count();
    createEffect(() => { console.log(count()); setCount(snapshot + 1); });`;
  assert.deepEqual(ruleIds(captured), []);
});

test('solid-effect-writes-read-signal follows each const alias in a write once, in time linear in the aliases', () => {
  const terms = 80;
  // Each alias repeats the one before it, so following every occurrence again multiplies the work at every level.
  const sum = (name: string, count: number) => Array.from({ length: count }, () => name).join(' + ');
  const source = (count: number, base = '1') => `${solidImport}const [count, setCount] = createSignal(0);
    createEffect(() => {
      console.log(count());
      const first = ${sum(base, count)};
      const second = ${sum('first', count)};
      const third = ${sum('second', count)};
      setCount(third + 1);
    });`;
  assert.deepEqual(ruleIds(source(terms, 'count()')), ['solid-effect-writes-read-signal']);
  const inputs = new Map([1, 1 / 4].map((scale) => [scale, source(terms * scale)]));
  assert.deepEqual(ruleIds(source(terms)), []);
  assertLinearTime((scale) => ruleIds(inputs.get(scale) ?? ''), 'solid alias walk');
});

test('async effect rules accept a stale-response guard that reads the same source before and after the await', () => {
  const solid = `${solidImport}const [userId] = createSignal(1);
    const [, setUser] = createSignal<unknown>(undefined);
    createEffect(async () => {
      const id = userId();
      const data = await fetch('/users/' + id);
      if (userId() === id) setUser(data);
    });`;
  assert.deepEqual(ruleIds(solid), []);
  const vue = `${vueImport}const userId = ref(1);
    const user = ref<unknown>(undefined);
    watchEffect(async () => {
      const id = userId.value;
      const data = await fetch('/users/' + id);
      if (userId.value === id) user.value = data;
    });`;
  assert.deepEqual(ruleIds(vue, 'use-user.ts'), []);
  const otherSource = `${vueImport}const userId = ref(1);
    const filters = reactive({ page: 1, size: 10 });
    watchEffect(async () => {
      const page = filters.page;
      await fetch('/users/' + userId.value + '?page=' + page);
      console.log(filters.size);
    });`;
  assert.deepEqual(ruleIds(otherSource, 'use-user.ts'), ['vue-async-effect-callback']);
  assert.deepEqual(ruleIds(otherSource.replace('filters.size', "filters['page']"), 'use-user.ts'), []);
  assert.deepEqual(ruleIds(otherSource.replace('filters.page', "filters['size']"), 'use-user.ts'), []);
});

test('async effect stale-response guards use only dependencies tracked on their own path', () => {
  const source = `${vueImport}const query = ref('');
    watchEffect(async () => {
      if (ready) {
        const before = query.value;
        await fetch('/search');
        if (query.value !== before) return;
      } else {
        await fetch('/empty');
      }
    });`;
  const flagged = ['vue-async-effect-callback'];
  assert.deepEqual(ruleIds(source, 'use-search.ts'), []);
  assert.deepEqual(ruleIds(source.replace('if (ready)', 'await warm(); if (ready)'), 'use-search.ts'), flagged);
  assert.deepEqual(
    ruleIds(
      source.replace("await fetch('/empty');", "await fetch('/empty'); console.log(query.value);"),
      'use-search.ts',
    ),
    flagged,
  );
});

test('async effects track optional chain receivers but cannot rely on skipped keys or arguments', () => {
  const effect = (before: string) => `${vueImport}const userId = ref(1);
    watchEffect(async () => {
      ${before};
      await fetch('/users');
      console.log(userId.value);
    });`;
  for (const expression of ['maybe?.[userId.value]', 'maybe?.read(userId.value)', 'callback?.(userId.value)']) {
    assert.deepEqual(ruleIds(effect(expression)), ['vue-async-effect-callback'], expression);
  }
  assert.deepEqual(ruleIds(effect('userId.value?.toString()')), []);
});

test('async effect rules ignore a read in a branch that did not await', () => {
  const source = `${vueImport}const query = ref('');
    watchEffect(async () => {
      if (query.value === '') await fetch('/empty');
      else console.log(query.value);
    });`;
  assert.deepEqual(ruleIds(source, 'use-search.ts'), []);
  const bracket = `${vueImport}const filters = reactive({ page: 1 });
    watchEffect(async () => {
      await fetch('/warm');
      console.log(filters['page']);
    });`;
  assert.deepEqual(ruleIds(bracket, 'use-search.ts'), ['vue-async-effect-callback']);
});

test('vue-async-effect-callback sees aliased imports from Nuxt #app', () => {
  const source = `import { ref as makeRef, watchEffect as onEffect } from '#app';
    const query = makeRef('');
    onEffect(async () => {
      await fetch('/warm');
      console.log(query.value);
    });`;
  assert.deepEqual(ruleIds(source, 'use-search.ts'), ['vue-async-effect-callback']);
});

test('solid-effect-writes-read-signal reports fresh writes in initializers and before a later return', () => {
  const source = `${solidImport}const [count, setCount] = createSignal(0);
    const [pattern, setPattern] = createSignal(/a/);
    createEffect(() => { const next = setCount(count() + 1); if (next > 1) return; });
    createEffect(() => { console.log(pattern()); setPattern(/a/); });`;
  assert.deepEqual(ruleIds(source), ['solid-effect-writes-read-signal', 'solid-effect-writes-read-signal']);
});

test('solid-effect-writes-read-signal ignores writes that settle', () => {
  const source = `${solidImport}const [count, setCount] = createSignal(0);
    createEffect(() => setCount(Math.min(count() + 1, 5)));
    createEffect(() => setCount(count()));
    createEffect(() => { console.log(count()); setCount((previous) => Math.max(previous, 0)); });`;
  assert.deepEqual(ruleIds(source), []);
});

test('signal rules ignore deep writes, type queries and signals with custom equality', () => {
  const svelte = `let user = $state({ profile: { name: '' } });
    $effect(async () => {
      const response = await fetch('/me');
      user.profile.name = await response.text();
      type User = typeof user;
    });
    export {};`;
  assert.deepEqual(ruleIds(svelte, 'profile.svelte.ts'), []);
  const solid = `${solidImport}const [count, setCount] = createSignal(0, { equals: (previous, next) => next - previous < 5 });
    createEffect(() => setCount(count() + 1));`;
  assert.deepEqual(ruleIds(solid), []);
});

test('async effect rules ignore an await in a for-loop incrementor', () => {
  const source = `${vueImport}const query = ref('');
    watchEffect(async () => {
      for (let page = 0; page < 0; page = await Promise.resolve(page + 1)) console.log(page);
      console.log(query.value);
    });`;
  assert.deepEqual(ruleIds(source, 'use-search.ts'), []);
});
