import assert from 'node:assert/strict';
import { test } from 'node:test';
import { locations, scanProject } from '../cli/scan-project.js';

const rule = 'react-missing-cleanup';

const acquire = 'window.addEventListener(eventName, listener, { capture: true, passive: true });';
const cleanup = 'return () => window.removeEventListener(eventName, listener, { capture: true });';
const generator = 'return function* () { window.removeEventListener(eventName, listener, true); };';

// The effect body, whether the effect releases what it acquired, and whether the effect is async.
const branches: readonly (readonly [string, boolean, boolean?])[] = [
  [`if (visible) { ${acquire} ${cleanup} }`, true],
  [`if (visible) { ${acquire} ${cleanup} }`, false, true],
  [`${acquire} ${cleanup}`, false, true],
  [`if (visible) { ${acquire} ${generator} }`, false],
  [`${acquire} ${generator}`, false],
  [`if (visible) { ${acquire} window.addEventListener(eventName, listener); ${cleanup} }`, false],
  // The call does not touch the listener, and the cleanup that follows it always runs.
  [`if (visible) { ${acquire} callUnknownFunction(); ${cleanup} }`, true],
  [`if (visible) { ${acquire} } else { ${cleanup} }`, false],
  [`if (visible) { ${acquire} return unknownCleanup; }`, false],
  [`if (visible) { ${acquire} if (abandon) return; ${cleanup} }`, false],
  [`if (visible) { ${acquire} if (abandon) { ${cleanup} } }`, false],
  [`if (visible) { ${acquire} return () => window.removeEventListener(eventName, listener, false); }`, false],
  [`try { if (visible) { ${acquire} ${cleanup} } } finally { return; }`, false],
  // Type-only wrappers keep the callback and capture identity; another callback or capture does not.
  [
    'window.addEventListener(eventName, listener as EventListener, ({ capture: true } as AddEventListenerOptions));' +
      ' return () => window.removeEventListener((eventName), (listener as EventListener)!, ({ capture: (true as const) } satisfies EventListenerOptions));',
    true,
  ],
  [
    'window.addEventListener(eventName, listener, true); return () => window.removeEventListener(eventName, unrelated, true);',
    false,
  ],
  [
    'window.addEventListener(eventName, listener, true); return () => window.removeEventListener(eventName, listener, false);',
    false,
  ],
  [
    'window.addEventListener(eventName, listener, true); return () => window.removeEventListener(eventName, listener.bind(window), true);',
    false,
  ],
  [
    'window.addEventListener(eventName, listener, { once: true, capture }); return () => window.removeEventListener(eventName, listener, { capture });',
    true,
  ],
  [
    'window.addEventListener(eventName, listener, { once: true, capture }); return () => window.removeEventListener(eventName, listener, { once: true, capture: otherCapture });',
    false,
  ],
];

const header = `import { useEffect } from 'react';
declare const eventName: string, listener: EventListener, unrelated: EventListener;
declare const visible: boolean, abandon: boolean, capture: boolean, otherCapture: boolean;
declare const unknownCleanup: () => void;
declare function callUnknownFunction(): void;`;

test('an effect is reported unless every path that registered a listener removes it again', (context) => {
  const effects = Object.fromEntries(
    branches.map(([body, , isAsync], index) => [
      `case${index}.tsx`,
      `${header}\nexport function Widget() { useEffect(${isAsync ? 'async ' : ''}() => { ${body} }, []); return null; }\n`,
    ]),
  );
  const { findings } = scanProject(context, {
    'package.json': '{"dependencies":{"react":"19.0.0"}}',
    'tsconfig.json': JSON.stringify({
      compilerOptions: { target: 'ES2022', jsx: 'preserve', types: [] },
      include: ['*.tsx'],
    }),
    'node_modules/react/index.d.ts':
      'export declare function useEffect(effect: () => unknown, deps?: unknown[]): void;',
    ...effects,
  });
  const reported = new Set(findings.filter((finding) => finding.ruleId === rule).map(({ file }) => file));
  assert.deepEqual(
    branches.map(([body], index) => [body, !reported.has(`case${index}.tsx`)]),
    branches.map(([body, released]) => [body, released]),
  );
  // Effect listeners belong to the React rule, not the DOM one.
  assert.deepEqual(locations(findings, 'dom-listener-without-cleanup'), []);
});
