import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';

function listenerContexts(source: string) {
  return lint(source)
    .filter(({ ruleId }) => ruleId === 'node-event-listener-leak')
    .map(({ contextualReason }) => Boolean(contextualReason));
}

test('a returned cleanup calling the same on result is contextual, unlike unrelated calls or a Node emitter', () => {
  const source = `import { onMount } from 'svelte';
    declare const events: any;
    declare const nodeBus: { on(name: string, handler: any): object };
    useEffect(() => {
      const stop = events.on('pending', pending);
      const other = events.on('resolved', resolved);
      return () => { stop(); };
    });
    useEffect(() => {
      const stop = events.on('deleted', deleted);
      return (stop) => stop();
    });
    useEffect(() => {
      const stop = nodeBus.on('message', receive);
      return () => stop();
    });
    onMount(() => { const handlers = {}; return events.on(handlers); });
    onMount(async () => { return events.on({}); });
    onMount(() => events.on('data'));
    useEffect(() => {
      const stop = events.on('pending', pending);
      if (paused) return;
      return () => stop();
    });`;
  assert.deepEqual(listenerContexts(source), [true, false, false, false, true, false, false, false]);
});

test('only separate pipes from a locally spawned child are contextual', () => {
  const source = `import { spawn } from 'node:child_process';
    const shared = spawn('tool');
    function run() {
      const child = spawn('tool');
      for (const stream of [child.stdout, child.stderr]) stream!.on('data', append);
      for (const stream of [child.stdout, child.stdout]) stream.on('data', append);
      for (const stream of [shared.stdout, shared.stderr]) stream.on('data', append);
      for (const stream of [child.stdout, child.stderr]) bus.on('data', append);
    }`;
  assert.deepEqual(listenerContexts(source), [true, false, false, false]);
});

test('Vue ref cleanup must match the mount target, event and handler', () => {
  const source = `import { onMounted, onUnmounted, ref } from 'vue';
    const tabs = ref<HTMLElement>();
    const other = ref<HTMLElement>();
    function update() {}
    function redraw() {}
    onMounted(() => {
      const container = tabs.value;
      if (!container) return;
      container.addEventListener('scroll', update);
      container.addEventListener('scroll', redraw);
      container.addEventListener('click', update);
      container.addEventListener('change', update);
    });
    onUnmounted(() => {
      tabs.value?.removeEventListener('scroll', update);
      other.value?.removeEventListener('click', update);
      tabs.value?.removeEventListener('change', update, true);
    });`;
  assert.deepEqual(listenerContexts(source), [true, false, false, false]);
});
