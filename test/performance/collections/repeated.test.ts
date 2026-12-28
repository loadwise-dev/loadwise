import assert from 'node:assert/strict';
import test from 'node:test';
import { locations, scanProject } from '../cli/scan-project.js';

const rule = 'array-repeated-membership';

// Each marked line repeats its lookup; every other line runs it once or keeps it for later.
const source = [
  'declare const ids: number[];',
  'declare const flags: boolean[][];',
  'declare const list: readonly number[];',
  'declare const pairs: Map<number, string>;',
  'declare const options: Set<string>;',
  'declare const store: { map(callback: () => void): void };',
  'export function loops(value: number) {',
  '  for (let index = ids.includes(value) ? 1 : 0; index < 2; index++) {}',
  '  for (let index = 0; ids.includes(value); index++) {} // repeats',
  '  for (let index = 0; index < 2; ids.includes(value)) {} // repeats',
  '  for (let index = 0; index < 2; index++) ids.includes(value); // repeats',
  '  for (const entry of [ids.includes(value)]) {}',
  '  for (const key of list) ids.includes(value); // repeats',
  '  for (const key in [ids.includes(value)]) {}',
  '  for (const key in options) ids.includes(value); // repeats',
  '  for (const [flag = ids.includes(value)] of flags) {} // repeats',
  '  while (ids.includes(value)) break; // repeats',
  '  do { ids.includes(value); } while (false); // repeats',
  '  for (const group of list) for (const row of [ids.includes(value)]) {} // repeats',
  '}',
  'export function callbacks(value: number) {',
  '  Promise.all(list.map(async () => ids.includes(value))); // repeats',
  "  list['filter']((function () { return ids.includes(value); })); // repeats",
  '  list.forEach(() => {}, () => ids.includes(value));',
  '  pairs.forEach(() => ids.includes(value)); // repeats',
  '  options.forEach(() => ids.includes(value)); // repeats',
  '  store.map(() => ids.includes(value));',
  '  list.forEach(() => () => ids.includes(value));',
  '}',
  'export function generic<T extends readonly number[]>(values: T, value: number) {',
  '  values.some(() => ids.includes(value)); // repeats',
  '}',
  'export function boundaries(value: number) {',
  '  for (const row of list) {',
  '    (() => ids.includes(value))(); // repeats',
  '    (function* () { ids.includes(value); })();',
  '    const later = () => ids.includes(value);',
  '    function deferred() { ids.includes(value); }',
  '    class Record {',
  '      id = ids.includes(value);',
  '      static index = ids.includes(value); // repeats',
  '      read() { ids.includes(value); }',
  '    }',
  '  }',
  '}',
];

test('a lookup is reported only where loops and standard callbacks really repeat it', (context) => {
  const { findings } = scanProject(context, {
    'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022', types: [] }, include: ['main.ts'] }),
    'main.ts': source.join('\n'),
  });
  const repeating = source.flatMap((text, index) => (text.endsWith('// repeats') ? [`main.ts:${index + 1}`] : []));
  assert.deepEqual(locations(findings, rule), repeating);
});
