import assert from 'node:assert/strict';
import test from 'node:test';
import { analyzeFile } from '../../lib/reliability/analyze.js';
import { withProgram } from '../performance/helpers.js';

function executorFindings(source: string) {
  return withProgram(source, {}, analyzeFile).filter(({ ruleId }) => ruleId === 'async-promise-executor');
}

const delayHelpers = `
  export {};
  const delay = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));
  async function pause(ms: number): Promise<void> { return new Promise((resolve) => { setTimeout(() => resolve(), ms); }); }
  function fetchPause(ms: number) { return fetch('/x').then(() => new Promise<void>((resolve) => setTimeout(resolve, ms))); }
  const settlesElsewhere = (ms: number) => new Promise<void>((resolve) => setTimeout(() => resolve(JSON.parse('{')), ms));
  declare function loadDelay(): number;
  const defaulted = (ms: number = loadDelay()) => new Promise<void>((resolve) => setTimeout(resolve, ms));
  function destructured(ms: number, { signal }: { signal?: AbortSignal }) { return new Promise<void>((resolve) => setTimeout(resolve, ms)); }
  const unsafe = (ms: number) => new Promise<void>((resolve, reject, extra = loadDelay()) => setTimeout(resolve, ms));
  const emptyTimer = () => new Promise<void>((resolve) => setTimeout());
  declare const raw: number;
`;

test('awaiting a project helper that only sleeps only loses an unexpected synchronous error', () => {
  const executors = [
    "await delay(1000); reject(new Error('timed out'));",
    "await pause(250); reject(new Error('timed out'));",
    "await fetchPause(250); reject(new Error('timed out'));",
    "await settlesElsewhere(250); reject(new Error('timed out'));",
    "await delay(Number(raw)); reject(new Error('timed out'));",
    "await defaulted(); reject(new Error('timed out'));",
    "await destructured(10, undefined); reject(new Error('timed out'));",
    "await emptyTimer(); reject(new Error('timed out'));",
    "await unsafe(10); reject(new Error('timed out'));",
  ];
  const source = `${delayHelpers}\n${executors
    .map((body) => `new Promise<void>(async (_, reject) => { ${body} });`)
    .join('\n')}`;
  const firstExecutorLine = source.split('\n').length - executors.length + 1;

  assert.deepEqual(
    executorFindings(source).map(({ line, contextualReason }) => [
      (line ?? 0) - firstExecutorLine,
      /unexpected synchronous error/.test(contextualReason ?? ''),
    ]),
    [
      [0, true],
      [1, true],
      [2, false],
      [3, false],
      [4, false],
      [5, false],
      [6, false],
      [7, false],
      [8, false],
    ],
  );
});

test('a rejecting timer armed after inert setup keeps callers from stalling', () => {
  const findings = executorFindings(`
    declare function isEmpty(): Promise<boolean>;
    declare const raw: string;
    new Promise<void>(async (resolve, reject) => {
      let attempts = 0;
      const label = 'queue';
      const timeout = setTimeout(() => reject(new Error('Timed out')), 1000);
      while (!(await isEmpty())) attempts++;
      clearTimeout(timeout);
      resolve();
    });
    new Promise<void>(async (resolve, reject) => {
      const parsed = JSON.parse(raw);
      const timeout = setTimeout(() => reject(new Error('Timed out')), 1000);
      await isEmpty();
      resolve();
    });
    new Promise<void>(async (resolve, reject) => {
      const ready = await isEmpty();
      const timeout = setTimeout(() => reject(new Error('Timed out')), 1000);
      resolve();
    });
  `);

  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [4, true],
      [12, false],
      [18, false],
    ],
  );
});
