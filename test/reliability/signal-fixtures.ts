import { ruleIds as reactRuleIds } from './react-bugs-fixtures.js';

const packages = {
  'node_modules/solid-js/index.d.ts': `
    export declare function createSignal<T>(value: T, options?: { equals?: false | ((previous: T, next: T) => boolean); name?: string }): [() => T, (value: T | ((previous: T) => T)) => void];
    export declare function createMemo<T>(compute: () => T): () => T;
    export declare function createEffect(compute: (previous?: unknown) => unknown, effect?: (value: unknown) => void): void;
    export declare function createRenderEffect(compute: () => unknown): void;
    export declare function untrack<T>(read: () => T): T;
  `,
  'node_modules/@angular/core/index.d.ts': `
    export interface WritableSignal<T> { (): T; set(value: T): void; update(updater: (value: T) => T): void; }
    export declare function signal<T>(value: T, options?: { equal?: (a: T, b: T) => boolean; debugName?: string }): WritableSignal<T>;
    export declare function computed<T>(compute: () => T): () => T;
    export declare function effect(run: (onCleanup: (cleanup: () => void) => void) => void): void;
    export declare function Component(options: object): ClassDecorator;
  `,
  'node_modules/vue/index.d.ts': `
    export interface Ref<T> { value: T }
    export declare function ref<T>(value: T): Ref<T>;
    export declare function computed<T>(read: () => T): Ref<T>;
    export declare function reactive<T extends object>(value: T): T;
    export declare function watchEffect(effect: () => void): void;
    export declare function watch(source: unknown, callback: () => void): void;
  `,
  'node_modules/lit/index.d.ts': 'export declare class LitElement { requestUpdate(): void; }',
  'node_modules/lit/decorators.d.ts': `
    export declare function state(): (target: unknown, context: unknown) => void;
    export declare function property(options?: { hasChanged?: (a: unknown, b: unknown) => boolean }): (target: unknown, context: unknown) => void;
  `,
};

const signalRuleIds = new Set([
  'angular-async-effect-callback',
  'angular-signal-mutated-in-place',
  'lit-state-mutated-in-place',
  'solid-async-effect-callback',
  'solid-effect-writes-read-signal',
  'solid-signal-mutated-in-place',
  'svelte-async-effect-callback',
  'vue-async-effect-callback',
]);

function ruleIds(source: string, fileName = 'view.ts', files: Record<string, string> = {}): string[] {
  return reactRuleIds(source, fileName, { ...packages, ...files }).filter((ruleId) => signalRuleIds.has(ruleId));
}

export { ruleIds };
