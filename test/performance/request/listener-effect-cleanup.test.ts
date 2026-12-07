import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';

test('listener leak detects retained DOM elements and mismatched cleanup in effects', () => {
  const source = `declare function useEffect(effect: () => (() => void)): void;
    export function bind(items: string[], container: HTMLElement, onClick: () => void) {
      useEffect(() => {
        for (const item of items) {
          const button = document.createElement('button');
          container.append(button);
          button.addEventListener('click', () => console.log(item));
        }
        container.addEventListener('click', onClick);
        container.addEventListener('keydown', onClick);
        container.addEventListener('keyup', () => onClick());
        return () => {
          container.removeEventListener("keydown", onClick);
          container.removeEventListener('keyup', () => onClick());
        };
      });
    }`;
  assert.deepEqual(
    lint(source)
      .filter((finding) => finding.ruleId === 'node-event-listener-leak')
      .map((finding) => finding.line),
    [7, 9, 11],
  );
});

test('listener leak recognizes request-local file streams with a matching teardown', () => {
  const source = `import { createReadStream as openFile } from 'node:fs';
    const shared = openFile('shared');
    const retained: unknown[] = [];
    declare const handle: () => void;
    export function own(req: { once(event: string, callback: () => void): void }, res: unknown, names: string[]) {
      const local = openFile('file');
      req.once('close', () => local.destroy());
      local.on('error', handle);
      shared.on('error', handle);
      for (const name of names) local.on(name, handle);
    }
    export function abort(req: { once(event: string, callback: () => void): void }, res: unknown) {
      const local = openFile('file');
      req.once('aborted', () => { local.destroy(); });
      local.addListener('error', handle);
    }
    export function escape(req: { once(event: string, callback: () => void): void }, res: unknown) {
      const local = openFile('file');
      req.once('close', () => local.destroy());
      retained.push(local);
      local.on('error', handle);
    }
    export function mismatch(req: { once(event: string, callback: () => void): void }, res: unknown) {
      const local = openFile('file');
      req.once('close', () => shared.destroy());
      local.on('error', handle);
    }
    export function conditional(req: { once(event: string, callback: () => void): void }, res: unknown, enabled: boolean) {
      const local = openFile('file');
      if (enabled) req.once('close', () => local.destroy());
      local.on('error', handle);
    }
    export function finish(req: unknown, res: { once(event: string, callback: () => void): void }) {
      const local = openFile('file');
      res.once('close', () => local.destroy());
      local.on('error', handle);
    }`;
  assert.deepEqual(
    lint(source)
      .filter((finding) => finding.ruleId === 'node-event-listener-leak')
      .map(({ line }) => line),
    [9, 10, 21, 26, 31],
  );
});

test('listener leak skips one listener per emitter in a top-level loop over a fixed literal', () => {
  const source = `declare function spawn(command: string): { on(event: string, handler: (error: Error) => void): void };
    declare const dynamicChildren: ReturnType<typeof spawn>[];
    const first = spawn('tsc');
    const second = spawn('app');
    const pairs = [['tsc watch', first], ['app watch', second]] as const;
    for (const [name, child] of [['tsc watch', first], ['app watch', second]] as const) {
      child.on('error', () => console.log(name));
    }
    for (const [name, child] of pairs) {
      child.on('error', () => console.log(name));
    }
    for (const child of dynamicChildren) {
      child.on('error', () => {}); // report
    }
    for (const child of [first, first]) {
      child.on('error', () => {}); // report
    }
    for (const child of [first]) {
      child.on('error', () => {}); // report
    }
    export function restart() {
      for (const child of [first, second]) {
        child.on('error', () => {}); // report
      }
    }
    const grown = [first, second];
    grown.push(first);
    for (const child of grown) {
      child.on('error', () => {}); // report
    }
    for (let child of [first, second]) {
      child = first;
      child.on('error', () => {}); // report
    }
    const wrapped = { bus: first };
    const alias = { bus: first };
    for (const child of [wrapped, alias]) {
      child.bus.on('error', () => {}); // report
    }`;
  const expected = source.split('\n').flatMap((line, index) => (line.includes('// report') ? [index + 1] : []));
  assert.deepEqual(
    lint(source)
      .filter((finding) => finding.ruleId === 'node-event-listener-leak')
      .map(({ line }) => line),
    expected,
  );
});

test('listener leak recognizes per-render elements created by a mapped list', () => {
  const source = `const sharedButton = document.createElement('button');
    const retained: HTMLButtonElement[] = [];
    declare const options: string[];
    declare function react(): void;
    export function render() {
      const buttons = options.map(() => {
        const button = document.createElement('button');
        return button;
      });
      for (const [index, element] of buttons.entries()) {
        element.addEventListener('click', () => {
          for (const other of buttons ?? []) other.hidden = other !== element;
        });
      }
    }
    export function sharedElement() {
      const buttons = options.map(() => sharedButton);
      for (const element of buttons) {
        element.addEventListener('click', () => react());
      }
    }
    export function mutated() {
      const buttons = options.map(() => {
        const button = document.createElement('button');
        return button;
      });
      buttons.push(sharedButton);
      for (const element of buttons) {
        element.addEventListener('click', () => react());
      }
    }
    export function nested(groups: string[][]) {
      const buttons = options.map(() => {
        const button = document.createElement('button');
        return button;
      });
      for (const group of groups) {
        for (const element of buttons) {
          element.addEventListener('click', () => react());
        }
      }
    }
    export function retainedElements() {
      const buttons = options.map(() => {
        const button = document.createElement('button');
        retained.push(button);
        return button;
      });
      for (const element of buttons) {
        element.addEventListener('click', () => react());
      }
    }
    export function nullishLoop() {
      const buttons = options.map(() => {
        const button = document.createElement('button');
        return button;
      });
      for (const element of buttons ?? []) {
        element.addEventListener('click', () => react());
      }
    }
    export function mutatedNullishLoop() {
      const buttons = options.map(() => {
        const button = document.createElement('button');
        return button;
      });
      buttons.push(sharedButton);
      for (const element of buttons ?? []) {
        element.addEventListener('click', () => react());
      }
    }`;
  assert.deepEqual(
    lint(source)
      .filter((finding) => finding.ruleId === 'node-event-listener-leak')
      .map(({ line }) => line),
    [19, 29, 39, 69],
  );
});

test('listener leak recognizes ref-stored emitter alias cleaned up in onBeforeUnmount', () => {
  const source = `declare function onMounted(cb: () => void | Promise<void>): void;
    declare function onBeforeUnmount(cb: () => void): void;
    declare function findScroller(): Promise<HTMLElement>;
    declare const otherEl: HTMLElement;
    export function useCleanScroller(scrollerRef: { value: HTMLElement | null }) {
      const onScroll = () => {};
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef.value = scroller;
        scroller.addEventListener('scroll', onScroll);
      });
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('scroll', onScroll);
        }
      });
    }
    export function useWrongEvent(scrollerRef: { value: HTMLElement | null }) {
      const onScroll = () => {};
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef.value = scroller;
        scroller.addEventListener('scroll', onScroll); // report
      });
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('resize', onScroll);
        }
      });
    }
    export function useMismatchedRef(scrollerRef: { value: HTMLElement | null }) {
      const onScroll = () => {};
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef.value = otherEl;
        scroller.addEventListener('scroll', onScroll); // report
      });
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('scroll', onScroll);
        }
      });
    }
    export function useInlineHandler(scrollerRef: { value: HTMLElement | null }) {
      const onScroll = () => {};
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef.value = scroller;
        scroller.addEventListener('scroll', () => onScroll()); // report
      });
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('scroll', onScroll);
        }
      });
    }
    export function useConditionalAlias(scrollerRef: { value: HTMLElement | null }, enabled: boolean) {
      const onScroll = () => {};
      onMounted(async () => {
        const scroller = await findScroller();
        if (enabled) scrollerRef.value = scroller;
        scroller.addEventListener('scroll', onScroll); // report
      });
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('scroll', onScroll);
        }
      });
    }
    export function useReplacedAlias(scrollerRef: { value: HTMLElement | null }, replacement: HTMLElement) {
      const onScroll = () => {};
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef.value = scroller;
        scroller.addEventListener('scroll', onScroll); // report
      });
      const swap = () => {
        scrollerRef.value = replacement;
      };
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('scroll', onScroll);
        }
      });
      return { swap };
    }
    export function useMissingUnmount(scrollerRef: { value: HTMLElement | null }) {
      const onScroll = () => {};
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef.value = scroller;
        scroller.addEventListener('scroll', onScroll); // report
      });
    }`;
  const expected = source.split('\n').flatMap((line, index) => (line.includes('// report') ? [index + 1] : []));
  assert.deepEqual(
    lint(source)
      .filter((finding) => finding.ruleId === 'node-event-listener-leak')
      .map(({ line }) => line),
    expected,
  );
});

test('listener leak recognizes effect-owned fresh nodes destroyed in useEffect cleanup', () => {
  const source = `declare function useEffect(effect: () => void | (() => void)): void;
    declare class Circle {
      constructor(opts: { name: string });
      on(event: string, cb: () => void): void;
      destroy(): void;
    }
    declare class Layer {
      add(node: Circle): void;
      find(selector: string): Circle[];
    }
    const ANCHOR_NAME = 'line-anchor';
    export function useCleanAnchors(
      layer: Layer,
      otherLayer: Layer,
      endpoints: number[],
      sharedAnchor: Circle,
      getLayer: () => Layer,
    ) {
      useEffect(() => {
        const destroyAnchors = () => {
          for (const node of layer.find(\`.\${ANCHOR_NAME}\`)) {
            node.destroy();
          }
        };
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {});
          anchor.on('dragend', () => {});
          layer.add(anchor);
        }
        return () => {
          destroyAnchors();
        };
      });
      useEffect(() => {
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {}); // report
          layer.add(anchor);
        }
      });
      useEffect(() => {
        const destroyOther = () => {
          for (const node of otherLayer.find(\`.\${ANCHOR_NAME}\`)) {
            node.destroy();
          }
        };
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {}); // report
          layer.add(anchor);
        }
        return () => {
          destroyOther();
        };
      });
      useEffect(() => {
        const destroyWrongName = () => {
          for (const node of layer.find('.other-anchor')) {
            node.destroy();
          }
        };
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {}); // report
          layer.add(anchor);
        }
        return () => {
          destroyWrongName();
        };
      });
      useEffect(() => {
        const destroyAnchors = () => {
          for (const node of layer.find(\`.\${ANCHOR_NAME}\`)) {
            node.destroy();
          }
        };
        for (const _ep of endpoints) {
          const anchor = sharedAnchor;
          anchor.on('dragstart', () => {}); // report
          layer.add(anchor);
        }
        return () => {
          destroyAnchors();
        };
      });
      useEffect(() => {
        if (!endpoints.length) return;
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {});
          layer.add(anchor);
        }
        return () => {
          for (const node of layer.find(\`.\${ANCHOR_NAME}\`)) {
            node.destroy();
          }
        };
      });
      useEffect(() => {
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {}); // report
          layer.add(anchor);
        }
        if (endpoints.length > 1) {
          return () => {
            for (const node of layer.find(\`.\${ANCHOR_NAME}\`)) {
              node.destroy();
            }
          };
        }
      });
      useEffect(() => {
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {}); // report
          layer.add(anchor);
        }
        return () => {
          for (const node of layer.find(\`.\${ANCHOR_NAME}\`)) {
            const destroyLater = () => node.destroy();
          }
        };
      });
      useEffect(() => {
        let anchorName = ANCHOR_NAME;
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: anchorName });
          anchor.on('dragstart', () => {}); // report
          layer.add(anchor);
        }
        anchorName = 'renamed';
        return () => {
          for (const node of layer.find(\`.\${anchorName}\`)) {
            node.destroy();
          }
        };
      });
      useEffect(() => {
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {}); // report
          getLayer().add(anchor);
        }
        return () => {
          for (const node of getLayer().find(\`.\${ANCHOR_NAME}\`)) {
            node.destroy();
          }
        };
      });
      useEffect(() => {
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {}); // report
          const addLater = () => otherLayer.add(anchor);
          layer.add(anchor);
        }
        return () => {
          for (const node of otherLayer.find(\`.\${ANCHOR_NAME}\`)) {
            node.destroy();
          }
        };
      });
      useEffect(() => {
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {}); // report
          layer.add(anchor);
        }
        return () => {
          for (const node of layer.find(\`.\${ANCHOR_NAME}\`)) {
            if (endpoints.length > 1) node.destroy();
          }
        };
      });
    }`;
  const expected = source.split('\n').flatMap((line, index) => (line.includes('// report') ? [index + 1] : []));
  assert.deepEqual(
    lint(source)
      .filter((finding) => finding.ruleId === 'node-event-listener-leak')
      .map(({ line }) => line),
    expected,
  );
});

test('listener leak keeps fresh-node findings when a throw can skip the destroy loop', () => {
  const source = `declare function useEffect(effect: () => void | (() => void)): void;
    declare class Circle {
      constructor(opts: { name: string });
      on(event: string, cb: () => void): void;
      destroy(): void;
      locked: boolean;
    }
    declare class Layer {
      add(node: Circle): void;
      find(selector: string): Circle[];
    }
    const ANCHOR_NAME = 'line-anchor';
    export function useAnchors(layer: Layer, endpoints: number[]) {
      useEffect(() => {
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {});
          layer.add(anchor);
        }
        return () => {
          for (const node of layer.find(\`.\${ANCHOR_NAME}\`)) {
            node.destroy();
          }
        };
      });
      useEffect(() => {
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {}); // report
          layer.add(anchor);
        }
        return () => {
          for (const node of layer.find(\`.\${ANCHOR_NAME}\`)) {
            if (node.locked) throw new Error('locked');
            node.destroy();
          }
        };
      });
      useEffect(() => {
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {}); // report
          layer.add(anchor);
        }
        return () => {
          for (const node of layer.find(\`.\${ANCHOR_NAME}\`)) {
            node.destroy();
            if (node.locked) {
              throw new Error('locked');
            }
          }
        };
      });
      useEffect(() => {
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {});
          layer.add(anchor);
        }
        return () => {
          for (const node of layer.find(\`.\${ANCHOR_NAME}\`)) {
            try {
              if (node.locked) throw new Error('locked');
            } catch {}
            node.destroy();
          }
        };
      });
      useEffect(() => {
        for (const _ep of endpoints) {
          const anchor = new Circle({ name: ANCHOR_NAME });
          anchor.on('dragstart', () => {}); // report
          layer.add(anchor);
        }
        return () => {
          for (const node of layer.find(\`.\${ANCHOR_NAME}\`)) {
            try {
              if (node.locked) throw new Error('locked');
            } finally {
              node.locked = false;
            }
            node.destroy();
          }
        };
      });
    }`;
  const expected = source.split('\n').flatMap((line, index) => (line.includes('// report') ? [index + 1] : []));
  assert.deepEqual(
    lint(source)
      .filter((finding) => finding.ruleId === 'node-event-listener-leak')
      .map(({ line }) => line),
    expected,
  );
});

test('listener leak keeps ref-alias findings when a compound assignment can swap the ref', () => {
  const writes = [
    'scrollerRef.value &&= other',
    'scrollerRef.value ||= other',
    'scrollerRef.value ??= other',
    "scrollerRef['value'] &&= other",
    '[scrollerRef.value] = [other]',
    '({ element: scrollerRef.value } = { element: other })',
    'const refAlias = scrollerRef; refAlias.value &&= other',
    'const refAlias = scrollerRef; [refAlias.value] = [other]',
  ];
  const swapping = writes.map(
    (write, index) => `
    export function useCompound${index}(scrollerRef: { value: HTMLElement | null }, other: HTMLElement) {
      const onScroll = () => {};
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef.value = scroller;
        scroller.addEventListener('scroll', onScroll); // report
      });
      const swap = () => {
        ${write};
      };
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('scroll', onScroll);
        }
      });
      return { swap };
    }`,
  );
  const source = `declare function onMounted(cb: () => void | Promise<void>): void;
    declare function onBeforeUnmount(cb: () => void): void;
    declare function findScroller(): Promise<HTMLElement>;
    export function useRestoredScroller(scrollerRef: { value: HTMLElement | null }) {
      const onScroll = () => {};
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef.value = scroller;
        scroller.addEventListener('scroll', onScroll);
      });
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('scroll', onScroll);
        }
      });
    }
    export function useShadowedRef(scrollerRef: { value: HTMLElement | null }, other: HTMLElement) {
      const onScroll = () => {};
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef.value = scroller;
        scroller.addEventListener('scroll', onScroll);
      });
      const reset = (scrollerRef: { value: HTMLElement | null }) => {
        scrollerRef.value ??= other;
      };
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('scroll', onScroll);
        }
      });
      return { reset };
    }
    export function useReadOnlyCopy(scrollerRef: { value: HTMLElement | null }) {
      const onScroll = () => {};
      const readRef = scrollerRef;
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef.value = scroller;
        scroller.addEventListener('scroll', onScroll);
      });
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('scroll', onScroll);
        }
      });
      return { current: () => readRef.value };
    }
    export function useReassignedCopy(scrollerRef: { value: HTMLElement | null }, other: HTMLElement) {
      const onScroll = () => {};
      let localRef = scrollerRef;
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef.value = scroller;
        scroller.addEventListener('scroll', onScroll);
      });
      const detach = () => {
        localRef = { value: other };
      };
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('scroll', onScroll);
        }
      });
      return { detach, current: () => localRef.value };
    }
    export function useComputedKeyRead(scrollerRef: { value: HTMLElement | null }, source: Record<string, number>) {
      const onScroll = () => {};
      let picked = 0;
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef.value = scroller;
        scroller.addEventListener('scroll', onScroll);
      });
      const pick = () => {
        ({ [String(scrollerRef.value)]: picked } = source);
      };
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('scroll', onScroll);
        }
      });
      return { pick, current: () => picked };
    }
    export function useBracketStore(scrollerRef: { value: HTMLElement | null }) {
      const onScroll = () => {};
      onMounted(async () => {
        const scroller = await findScroller();
        scrollerRef['value'] = scroller;
        scroller.addEventListener('scroll', onScroll);
      });
      onBeforeUnmount(() => {
        if (scrollerRef.value && onScroll) {
          scrollerRef.value.removeEventListener('scroll', onScroll);
        }
      });
    }${swapping.join('')}`;
  const expected = source.split('\n').flatMap((line, index) => (line.includes('// report') ? [index + 1] : []));
  assert.equal(expected.length, writes.length);
  assert.deepEqual(
    lint(source)
      .filter((finding) => finding.ruleId === 'node-event-listener-leak')
      .map(({ line }) => line),
    expected,
  );
});

const frameworkStubs = {
  'node_modules/svelte/index.d.ts':
    'export declare function onMount(fn: () => unknown): void;\nexport declare function onDestroy(fn: () => void): void;',
  'node_modules/solid-js/index.d.ts':
    'export declare function createEffect(fn: () => void): void;\nexport declare function onCleanup(fn: () => void): void;',
};

function listenerLeakLines(source: string): (number | undefined)[] {
  return lint(source, frameworkStubs)
    .filter((finding) => finding.ruleId === 'node-event-listener-leak')
    .map((finding) => finding.line);
}

test('listener leak reads Svelte and Solid mount hooks through their imports', () => {
  const svelte = `import { onMount } from 'svelte';
    declare const bus: { on(event: string, handler: () => void): void; off(event: string, handler: () => void): void };
    export function track(onChange: () => void) {
      onMount(() => { bus.on('change', onChange); });
      onMount(() => {
        bus.on('reset', onChange);
        return () => bus.off('reset', onChange);
      });
    }`;
  assert.deepEqual(listenerLeakLines(svelte), [4]);
  const solid = `import { createEffect, onCleanup } from 'solid-js';
    declare const bus: { on(event: string, handler: () => void): void; off(event: string, handler: () => void): void };
    export function Panel(onChange: () => void) {
      createEffect(() => { bus.on('change', onChange); });
      onCleanup(() => bus.off('change', onChange));
      return null;
    }
    export function Leaky(onChange: () => void) {
      createEffect(() => { bus.on('change', onChange); });
      return null;
    }`;
  assert.deepEqual(listenerLeakLines(solid), [9]);
  const unrelated = `declare function onMount(fn: () => void): void;
    declare const bus: { on(event: string, handler: () => void): void };
    export function track(onChange: () => void) { onMount(() => { bus.on('change', onChange); }); }`;
  assert.deepEqual(listenerLeakLines(unrelated), []);
});

test('listener leak accepts subscription.remove() for React Native emitters', () => {
  const source = `declare function useEffect(effect: () => void | (() => void), deps?: unknown[]): void;
    declare const AppState: { addEventListener(event: string, handler: () => void): { remove(): void } };
    export function useAppState(onChange: () => void) {
      useEffect(() => {
        const subscription = AppState.addEventListener('change', onChange);
        return () => subscription.remove();
      }, []);
      useEffect(() => {
        const subscription = AppState.addEventListener('memoryWarning', onChange);
      }, []);
    }`;
  assert.deepEqual(listenerLeakLines(source), [9]);
});

test('listener leak skips a local target a Svelte or Solid hook creates and never lets escape', () => {
  const source = `import { onMount } from 'svelte';
    declare const retained: EventTarget[];
    export function track(onPing: () => void) {
      onMount(() => {
        const local = new EventTarget();
        local.addEventListener('ping', onPing);
        local.dispatchEvent(new Event('ping'));
      });
      onMount(() => {
        const kept = new EventTarget();
        kept.addEventListener('ping', onPing);
        retained.push(kept);
      });
    }`;
  assert.deepEqual(listenerLeakLines(source), [11]);
});
