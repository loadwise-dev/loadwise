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
  const source = `import { onMount } from 'svelte';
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
    return unsubscribe;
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
  assert.deepEqual(linesOf('svelte-missing-cleanup', source, 'live.svelte.loadwise-script.ts'), [3]);
  assert.deepEqual(
    linesOf('svelte-missing-cleanup', source.replaceAll('$effect(', '$effect.pre('), 'live.svelte.loadwise-script.tsx'),
    [3],
  );
  const local = `function $effect(fn: () => void) { fn(); }\n${source}`;
  assert.deepEqual(linesOf('svelte-missing-cleanup', local, 'live.svelte.ts'), []);
  assert.deepEqual(linesOf('svelte-missing-cleanup', source, 'live.ts'), []);
  const imported = `import { $effect } from 'effect-helpers';
${source}`;
  assert.deepEqual(linesOf('svelte-missing-cleanup', imported, 'live.svelte.ts'), []);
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

test('angular-missing-cleanup reads element-access releases and inherited ngOnDestroy', () => {
  const source = `import { Component } from '@angular/core';
declare function tick(): void;
class Ticking {
  timer?: ReturnType<typeof setInterval>;
  ngOnDestroy() { clearInterval(this.timer); }
}
@Component({ selector: 'app-a', template: '' })
export class ElementAccessClock {
  timer?: ReturnType<typeof setInterval>;
  ngOnInit() { this.timer = setInterval(tick, 1000); }
  ngOnDestroy() { clearInterval(this['timer']); }
}
@Component({ selector: 'app-b', template: '' })
export class InheritedClock extends Ticking {
  ngOnInit() { this.timer = setInterval(tick, 1000); }
}
@Component({ selector: 'app-c', template: '' })
export class SuperClock extends Ticking {
  ngOnInit() { this.timer = setInterval(tick, 1000); }
  ngOnDestroy() { super.ngOnDestroy(); }
}
@Component({ selector: 'app-d', template: '' })
export class DroppedClock extends Ticking {
  ngOnInit() { this.timer = setInterval(tick, 1000); }
  ngOnDestroy() {}
}`;
  assert.deepEqual(linesOf('angular-missing-cleanup', source), [24]);
});

test('lit-missing-cleanup matches a removal through a const alias or parentheses', () => {
  const source = `import { LitElement } from 'lit';
export class AliasPanel extends LitElement {
  connectedCallback() { window.addEventListener('resize', this.onResize); }
  disconnectedCallback() { const target = window; target.removeEventListener('resize', this.onResize); }
  onResize = () => {};
}
export class ParenPanel extends LitElement {
  connectedCallback() { window.addEventListener('resize', this.onResize); }
  disconnectedCallback() { (window).removeEventListener('resize', this.onResize); }
  onResize = () => {};
}
export class OtherPanel extends LitElement {
  connectedCallback() { window.addEventListener('resize', this.onResize); }
  disconnectedCallback() { document.removeEventListener('resize', this.onResize); }
  onResize = () => {};
}`;
  assert.deepEqual(linesOf('lit-missing-cleanup', source), [13]);
});

test('an omitted handler cannot remove a listener, but a spread may supply it', () => {
  const source = (args: string) => `import { LitElement } from 'lit';
export class Panel extends LitElement {
  connectedCallback() { window.addEventListener('resize', this.onResize); }
  disconnectedCallback() { window.removeEventListener(${args}); }
  onResize = () => {};
}`;
  assert.deepEqual(linesOf('lit-missing-cleanup', source("'resize'")), [3]);
  assert.deepEqual(linesOf('lit-missing-cleanup', source('...this.args')), []);
});

test('shorthand passive and capture do not remove a global listener', () => {
  const source = `import {LitElement} from 'lit';
declare const passive: boolean, capture: boolean;
class Panel extends LitElement {
  resize() {}
  connectedCallback(){
    window.addEventListener('resize', this.resize, {passive});
    window.addEventListener('scroll', this.resize, {capture});
  }
}`;
  assert.deepEqual(linesOf('lit-missing-cleanup', source), [6, 7]);
});
test('global listener cleanup matches the capture phase while respecting once and signal', () => {
  const source = `import { Component } from '@angular/core';
import { LitElement } from 'lit';
@Component({ selector: 'app-a', template: '' })
export class Page {
  ngOnInit() { window.addEventListener('scroll', this.listen, true); }
  ngOnDestroy() { window.removeEventListener('scroll', this.listen); }
  listen = () => {};
}
export class Panel extends LitElement {
  connectedCallback() {
    window.addEventListener('resize', this.listen, { capture: true });
    window.addEventListener('focus', this.listen, { capture: true } as const);
    window.addEventListener('scroll', this.listen, { once: true });
    window.addEventListener('keydown', this.listen, { signal: this.controller.signal });
  }
  disconnectedCallback() {
    window.removeEventListener('resize', this.listen, false);
    window.removeEventListener('focus', this.listen, true);
  }
  listen = () => {};
}`;
  assert.deepEqual(linesOf('angular-missing-cleanup', source), [5]);
  assert.deepEqual(linesOf('lit-missing-cleanup', source), [11]);
});

test('a global listener counts as removed only for its own event and handler', () => {
  const source = `import { Component } from '@angular/core';
import { LitElement } from 'lit';
@Component({ selector: 'app-a', template: '' })
export class OtherEvent {
  ngOnInit() { window.addEventListener('scroll', this.onScroll); }
  ngOnDestroy() { window.removeEventListener('resize', this.onResize); }
  onScroll = () => {};
  onResize = () => {};
}
@Component({ selector: 'app-b', template: '' })
export class OtherHandler {
  ngOnInit() { window.addEventListener('scroll', this.onScroll); }
  ngOnDestroy() { window.removeEventListener('scroll', this.onResize); }
  onScroll = () => {};
  onResize = () => {};
}
@Component({ selector: 'app-c', template: '' })
export class DynamicRemoval {
  eventName = 'scroll';
  ngOnInit() { window.addEventListener('scroll', this.onScroll); }
  ngOnDestroy() { window.removeEventListener(this.eventName, this.onScroll); }
  onScroll = () => {};
}
export class LitOtherEvent extends LitElement {
  connectedCallback() { window.addEventListener('scroll', this.onScroll); }
  disconnectedCallback() { window.removeEventListener('resize', this.onScroll); }
  onScroll = () => {};
}`;
  assert.deepEqual(linesOf('angular-missing-cleanup', source), [5, 12]);
  assert.deepEqual(linesOf('lit-missing-cleanup', source), [25]);
});
