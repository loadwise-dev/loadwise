import assert from 'node:assert/strict';
import { test } from 'node:test';
import ts from 'typescript';
import { releases } from '../../../lib/performance/frontend/effect-cleanup.js';

test('listener teardown accepts type-only wrappers but keeps callback and capture identity', () => {
  const name = 'effect-cleanup-fixture.ts';
  const source = ts.createSourceFile(
    name,
    `
declare const window: EventTarget;
declare const eventName: string;
declare const listener: (event: CustomEvent) => void;
declare const unrelated: EventListener;
const options = { capture: (true as const)! };
window.addEventListener(eventName, listener as EventListener, (options as AddEventListenerOptions));
window.removeEventListener((eventName), (listener as EventListener)!, ({ capture: (true as const) } satisfies EventListenerOptions));
window.removeEventListener(eventName, unrelated as EventListener, true);
window.removeEventListener(eventName, listener as EventListener, false);
window.removeEventListener(eventName, listener.bind(window) as EventListener, true);
`,
    ts.ScriptTarget.ES2022,
    true,
  );
  const options = { noLib: true, types: [] };
  const host = ts.createCompilerHost(options, true);
  host.getSourceFile = (file) => (file === name ? source : undefined);
  const checker = ts.createProgram([name], options, host).getTypeChecker();
  const [acquisition, ...removals] = source.statements.filter(ts.isExpressionStatement);
  assert.deepEqual(
    removals.map((statement) => releases(acquisition.expression, 'removeEventListener', statement.expression, checker)),
    [true, false, false, false],
  );
});

test('listener teardown matches a shared capture variable that follows other options', () => {
  const name = 'effect-cleanup-shared-capture-fixture.ts';
  const source = ts.createSourceFile(
    name,
    `
declare const window: EventTarget;
declare const listener: EventListener;
declare const capture: boolean;
declare const otherCapture: boolean;
window.addEventListener('click', listener, { once: true, capture });
window.removeEventListener('click', listener, { capture });
window.removeEventListener('click', listener, { once: true, capture: otherCapture });
`,
    ts.ScriptTarget.ES2022,
    true,
  );
  const options = { noLib: true, types: [] };
  const host = ts.createCompilerHost(options, true);
  host.getSourceFile = (file) => (file === name ? source : undefined);
  const checker = ts.createProgram([name], options, host).getTypeChecker();
  const [acquisition, ...removals] = source.statements.filter(ts.isExpressionStatement);
  assert.deepEqual(
    removals.map((statement) => releases(acquisition.expression, 'removeEventListener', statement.expression, checker)),
    [true, false],
  );
});
