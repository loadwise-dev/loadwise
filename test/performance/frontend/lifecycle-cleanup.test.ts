import assert from 'node:assert/strict';
import { test } from 'node:test';
import ts from 'typescript';
import { createRuleContext, withProgram } from '../helpers.js';
import { checkFrontendFile } from '../../../lib/performance/frontend/frontend-perf.js';
import type { Node } from 'typescript';
import type { ProgramAdapter } from '../../../lib/shared/types.js';
import type { NodeFinding } from '../../types/node-finding.js';

const packages = {
  'node_modules/svelte/index.d.ts': `
    export declare function onMount(fn: () => unknown): void;
    export declare function onDestroy(fn: () => void): void;
  `,
  'node_modules/svelte/store.d.ts': `
    export interface Readable<T> { subscribe(run: (value: T) => void): () => void }
    export declare function writable<T>(value: T): Readable<T>;
  `,
  'node_modules/solid-js/index.d.ts': `
    export declare function onMount(fn: () => void): void;
    export declare function createEffect(fn: () => void): void;
    export declare function onCleanup(fn: () => void): void;
  `,
  'node_modules/lit/index.d.ts': `
    export declare class LitElement extends HTMLElement {
      connectedCallback(): void;
      disconnectedCallback(): void;
    }
  `,
  'node_modules/@angular/core/index.d.ts': `
    export declare function Component(metadata: object): ClassDecorator;
    export declare function Directive(metadata: object): ClassDecorator;
    export declare abstract class Renderer2 {
      listen(target: unknown, event: string, callback: (event: unknown) => void): () => void;
    }
    export declare abstract class DestroyRef { onDestroy(callback: () => void): () => void }
    export declare function inject<T>(token: abstract new (...args: never[]) => T): T;
  `,
  'node_modules/rxjs/index.d.ts': `
    export declare class Observable<T> { subscribe(next: (value: T) => void): { unsubscribe(): void } }
    export declare function interval(period: number): Observable<number>;
  `,
  'node_modules/react/index.d.ts':
    'export declare function useEffect(effect: () => void | (() => void), deps?: unknown[]): void;',
  'node_modules/react-native/index.d.ts': 'export declare const View: unknown;',
};

const DOM_LIBS = ['lib.es2022.d.ts', 'lib.dom.d.ts'];

function rulesIn(
  source: string,
  fileName = 'view.ts',
  extraFiles: Readonly<Record<string, string>> = {},
  lib = DOM_LIBS,
): NodeFinding[] {
  return withProgram(
    'export {};',
    { ...packages, [fileName]: source, ...extraFiles },
    (program: ProgramAdapter) => {
      assert.ok(program.getSourceFiles);
      const sourceFile = program.getSourceFiles().find((file) => file.fileName.endsWith(fileName));
      assert.ok(sourceFile);
      const found: NodeFinding[] = [];
      const context = createRuleContext(program, {
        report(node: Node, ruleId: string, message: string, contextualReason?: string) {
          found.push({ ruleId, message, contextualReason, node });
        },
      });
      checkFrontendFile(sourceFile, context);
      return found;
    },
    { lib, jsx: ts.JsxEmit.Preserve, experimentalDecorators: true },
  );
}

function linesOf(ruleId: string, source: string, fileName?: string): number[] {
  return rulesIn(source, fileName)
    .filter((finding) => finding.ruleId === ruleId)
    .map(({ node }) => node.getSourceFile().getLineAndCharacterOfPosition(node.getStart()).line + 1);
}

test('svelte-missing-cleanup reports an onMount timer or store subscription nothing releases', () => {
  const source = `import { onMount, onDestroy } from 'svelte';
import { writable } from 'svelte/store';
const count = writable(0);
declare function tick(): void;
export function useClock() {
  onMount(() => { setInterval(tick, 1000); });
  onMount(() => { count.subscribe(tick); });
  onMount(() => {
    const id = setInterval(tick, 1000);
    return () => clearInterval(id);
  });
  onMount(() => {
    const unsubscribe = count.subscribe(tick);
    onDestroy(unsubscribe);
  });
  onMount(() => count.subscribe(tick));
}`;
  assert.deepEqual(linesOf('svelte-missing-cleanup', source), [6, 7]);
});

test('svelte-missing-cleanup reads the $effect rune only in rune modules', () => {
  const source = `export function live(url: string) {
  $effect(() => {
    const socket = new WebSocket(url);
    socket.send('hello');
  });
  $effect(() => {
    const socket = new WebSocket(url);
    return () => socket.close();
  });
}`;
  assert.deepEqual(linesOf('svelte-missing-cleanup', source, 'live.svelte.ts'), [3]);
  const local = `function $effect(fn: () => void) { fn(); }\n${source}`;
  assert.deepEqual(linesOf('svelte-missing-cleanup', local, 'live.svelte.ts'), []);
  assert.deepEqual(linesOf('svelte-missing-cleanup', source, 'live.ts'), []);
});

test('solid-missing-cleanup reports an effect timer without onCleanup', () => {
  const source = `import { createEffect, onCleanup, onMount } from 'solid-js';
declare function tick(): void;
export function Clock() {
  createEffect(() => { const timer = setInterval(tick, 1000); });
  createEffect(() => {
    const timer = setInterval(tick, 1000);
    onCleanup(() => clearInterval(timer));
  });
  let observer: ResizeObserver;
  onMount(() => { observer = new ResizeObserver(tick); });
  onCleanup(() => observer.disconnect());
  return null;
}`;
  assert.deepEqual(linesOf('solid-missing-cleanup', source), [4]);
  const unrelated = `declare function createEffect(fn: () => void): void;
declare function tick(): void;
export function Clock() { createEffect(() => { setInterval(tick, 1000); }); return null; }`;
  assert.deepEqual(linesOf('solid-missing-cleanup', unrelated), []);
});

test('lit-missing-cleanup reports a connectedCallback socket or listener disconnectedCallback never releases', () => {
  const source = `import { LitElement } from 'lit';
export class LivePanel extends LitElement {
  socket?: WebSocket;
  connectedCallback() {
    super.connectedCallback();
    this.socket = new WebSocket('wss://example.test');
    window.addEventListener('resize', this.onResize);
  }
  onResize = () => {};
}
export class ClosedPanel extends LitElement {
  socket?: WebSocket;
  connectedCallback() {
    super.connectedCallback();
    this.socket = new WebSocket('wss://example.test');
    window.addEventListener('resize', this.onResize);
  }
  disconnectedCallback() {
    super.disconnectedCallback();
    this.socket?.close();
    window.removeEventListener('resize', this.onResize);
  }
  onResize = () => {};
}
export class PlainElement extends HTMLElement {
  connectedCallback() { new WebSocket('wss://example.test'); }
}`;
  assert.deepEqual(linesOf('lit-missing-cleanup', source), [6, 7]);
});

test('angular-missing-cleanup reports init-hook resources the component never releases', () => {
  const source = `import { Component, DestroyRef, Renderer2, inject } from '@angular/core';
import { interval } from 'rxjs';
declare function tick(): void;
@Component({ selector: 'app-clock', template: '' })
export class ClockComponent {
  private timer?: ReturnType<typeof setInterval>;
  constructor(private renderer: Renderer2) {
    this.renderer.listen('window', 'scroll', tick);
  }
  ngOnInit() {
    this.timer = setInterval(tick, 1000);
    interval(1000).subscribe(tick);
  }
}
@Component({ selector: 'app-tidy', template: '' })
export class TidyComponent {
  private timer?: ReturnType<typeof setInterval>;
  private unlisten?: () => void;
  constructor(private renderer: Renderer2) {
    this.unlisten = this.renderer.listen('window', 'scroll', tick);
    const id = setInterval(tick, 1000);
    inject(DestroyRef).onDestroy(() => clearInterval(id));
  }
  ngOnInit() {
    this.timer = setInterval(tick, 1000);
  }
  ngOnDestroy() {
    clearInterval(this.timer);
    this.unlisten?.();
  }
}
export class NotAComponent {
  ngOnInit() { setInterval(tick, 1000); }
}`;
  assert.deepEqual(linesOf('angular-missing-cleanup', source), [8, 11]);
});

test('react-missing-cleanup reads React Native timers that are not lib.dom globals', () => {
  const source = `import { useEffect } from 'react';
import { View } from 'react-native';
declare function tick(): void;
export function Clock() {
  useEffect(() => { setInterval(tick, 1000); }, []);
  useEffect(() => {
    const timer = setInterval(tick, 1000);
    return () => clearInterval(timer);
  }, []);
  return View;
}`;
  const globals = {
    'react-native-globals.d.ts':
      'declare function setInterval(handler: () => void, ms: number): number;\ndeclare function clearInterval(id: number): void;',
  };
  const found = rulesIn(source, 'clock.tsx', globals, ['lib.es2022.d.ts']).filter(
    (finding) => finding.ruleId === 'react-missing-cleanup',
  );
  assert.deepEqual(
    found.map(({ node }) => node.getSourceFile().getLineAndCharacterOfPosition(node.getStart()).line + 1),
    [5],
  );
  const web = rulesIn(
    source.replace("import { View } from 'react-native';\n", 'const View = null;\n'),
    'clock.tsx',
    globals,
    ['lib.es2022.d.ts'],
  );
  assert.deepEqual(
    web.filter((finding) => finding.ruleId === 'react-missing-cleanup'),
    [],
  );
});
