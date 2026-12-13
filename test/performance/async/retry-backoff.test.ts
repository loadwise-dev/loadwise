import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const files = {
  'node_modules/axios-retry/index.d.ts': `
    declare function axiosRetry(client: object, options?: { retries?: number; retryDelay?: (count: number) => number }): void;
    declare namespace axiosRetry { function exponentialDelay(count: number): number }
    export default axiosRetry;
  `,
  'node_modules/got/index.d.ts': `declare const got: { get(url: string): Promise<string> }; export default got;`,
};

function check(source: string) {
  return lint(source, files).filter((finding: Finding) => finding.ruleId === 'retry-without-backoff');
}

test('reports a fetch retried in a counted loop with no wait', () => {
  const findings = check(
    [
      'export async function load(url: string) {',
      '  for (let attempt = 0; attempt < 3; attempt++) {',
      '    try {',
      '      return await fetch(url);',
      '    } catch {',
      '      continue;',
      '    }',
      '  }',
      '}',
    ].join('\n'),
  );
  assert.equal(findings.length, 1);
  assert.equal(findings[0].contextualReason, undefined);
  assert.match(findings[0].message, /backoff with jitter/);
});

test('reports while (true) and a decrementing counter, and a got call', () => {
  const findings = check(
    [
      "import got from 'got';",
      'export async function a(url: string) {',
      '  while (true) { try { return await fetch(url); } catch (error) { console.warn(error); } }',
      '}',
      'export async function b(url: string) {',
      '  let retries = 3;',
      '  while (retries-- > 0) { try { return await got.get(url); } catch {} }',
      '}',
    ].join('\n'),
  );
  assert.equal(findings.length, 2);
});

test('ignores a loop that waits, including a custom sleep and a timers promise', () => {
  const findings = check(
    [
      "import { setTimeout as pause } from 'node:timers/promises';",
      'declare function sleep(ms: number): Promise<void>;',
      'export async function a(url: string) {',
      '  for (let attempt = 0; attempt < 3; attempt++) {',
      '    try { return await fetch(url); } catch { await sleep(2 ** attempt * 100); }',
      '  }',
      '}',
      'export async function b(url: string) {',
      '  for (let attempt = 0; attempt < 3; attempt++) {',
      '    try { return await fetch(url); } catch { await new Promise((resolve) => setTimeout(resolve, 100)); }',
      '  }',
      '}',
      'export async function c(url: string) {',
      '  for (let attempt = 0; attempt < 3; attempt++) {',
      '    try { return await fetch(url); } catch { await pause(100); }',
      '  }',
      '}',
    ].join('\n'),
  );
  assert.equal(findings.length, 0);
});

test('ignores a loop over items, a call outside try and an unrelated while loop', () => {
  const findings = check(
    [
      'export async function a(urls: string[]) {',
      '  const results = [];',
      '  for (const url of urls) { try { results.push(await fetch(url)); } catch {} }',
      '  for (let index = 0; index < urls.length; index++) { await fetch(urls[index]); }',
      '  const queue = [...urls];',
      '  while (queue.length) { try { return await fetch(queue.pop()!); } catch {} }',
      '  return results;',
      '}',
    ].join('\n'),
  );
  assert.equal(findings.length, 0);
});

test('reports axios-retry without retryDelay as contextual', () => {
  const findings = check(
    [
      "import axiosRetry from 'axios-retry';",
      'declare const client: object;',
      'axiosRetry(client, { retries: 3 });',
      'axiosRetry(client);',
      'axiosRetry(client, { retries: 3, retryDelay: axiosRetry.exponentialDelay });',
    ].join('\n'),
  );
  assert.equal(findings.length, 2);
  assert.ok(findings.every((finding: Finding) => finding.contextualReason));
});

test('ignores axios-retry helpers and a quoted retryDelay key', () => {
  const findings = lint(
    [
      "import axiosRetry, { exponentialDelay, isNetworkOrIdempotentRequestError } from 'axios-retry';",
      'declare const client: object;',
      'axiosRetry(client, {',
      '  retries: 3,',
      '  retryDelay: (count: number) => exponentialDelay(count),',
      '  retryCondition: (error: unknown) => isNetworkOrIdempotentRequestError(error),',
      '});',
      "axiosRetry(client, { retries: 3, 'retryDelay': exponentialDelay });",
    ].join('\n'),
    {
      'node_modules/axios-retry/index.d.ts': `
        export declare function exponentialDelay(count: number): number;
        export declare function isNetworkOrIdempotentRequestError(error: unknown): boolean;
        declare function axiosRetry(client: object, options?: object): void;
        export default axiosRetry;
      `,
    },
  ).filter((finding: Finding) => finding.ruleId === 'retry-without-backoff');
  assert.deepEqual(findings, []);
});

test('ignores a walk over mirrors and a loop whose catch gives up', () => {
  const findings = check(
    [
      'export async function mirror(entries: string[]) {',
      '  for (let index = 0; index < entries.length; index++) {',
      '    try { const response = await fetch(entries[index]); if (response.ok) return response; }',
      '    catch (error) { console.warn(error); }',
      '  }',
      '}',
      'export async function pages(first: string) {',
      '  let next = first;',
      '  while (true) {',
      '    try { const response = await fetch(next); const body = await response.json(); if (!body.next) break; next = body.next; }',
      "    catch (error) { throw new Error('page failed', { cause: error }); }",
      '  }',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(findings, []);
});

test('reports retry counters named in camelCase and snake_case', () => {
  const findings = check(
    [
      'const MAX_RETRIES = 3;',
      'export async function a(url: string) {',
      '  for (let count = 0; count < MAX_RETRIES; count++) { try { return await fetch(url); } catch {} }',
      '}',
      'export async function b(url: string, maxAttempts: number) {',
      '  for (let count = 0; count < maxAttempts; count++) { try { return await fetch(url); } catch {} }',
      '}',
    ].join('\n'),
  );
  assert.equal(findings.length, 2);
});

test('reports a catch that continues on earlier attempts before giving up', () => {
  const findings = check(
    [
      'const MAX_RETRIES = 3;',
      'export async function a(url: string) {',
      '  for (let attempt = 0; attempt < MAX_RETRIES; attempt++) {',
      '    try { return await fetch(url); } catch (e) { if (attempt < MAX_RETRIES - 1) continue; throw e; }',
      '  }',
      '}',
      'export async function b(url: string) {',
      '  retry: for (let attempt = 0; attempt < MAX_RETRIES; attempt++) {',
      '    try { return await fetch(url); }',
      '    catch { for (const code of [1]) { if (code) continue retry; } return null; }',
      '  }',
      '}',
    ].join('\n'),
  );
  assert.equal(findings.length, 2);
});

test('ignores a catch whose only continue restarts a nested loop', () => {
  const findings = check(
    [
      'const MAX_RETRIES = 3;',
      'export async function a(url: string, codes: number[]) {',
      '  for (let attempt = 0; attempt < MAX_RETRIES; attempt++) {',
      '    try { return await fetch(url); }',
      '    catch (e) { for (const code of codes) { if (code) continue; } throw e; }',
      '  }',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(findings, []);
});

test('reports retry counters written without word boundaries and a retrying flag', () => {
  const findings = check(
    [
      'const MAXRETRIES = 3;',
      'export async function a(url: string) {',
      '  for (let count = 0; count < MAXRETRIES; count++) { try { return await fetch(url); } catch {} }',
      '}',
      'export async function b(url: string, retrycount: number) {',
      '  for (let count = 0; count < retrycount; count++) { try { return await fetch(url); } catch {} }',
      '}',
      'export async function c(url: string) {',
      '  let retrying = true;',
      '  while (retrying) { try { return await fetch(url); } catch { retrying = Math.random() > 0.5; } }',
      '}',
    ].join('\n'),
  );
  assert.equal(findings.length, 3);
});

test('ignores entries, registry and retrieve as loop bounds', () => {
  const findings = check(
    [
      'export async function a(url: string, entries: number, registry: number, retrieve: number) {',
      '  for (let count = 0; count < entries; count++) { try { return await fetch(url); } catch {} }',
      '  for (let count = 0; count < registry; count++) { try { return await fetch(url); } catch {} }',
      '  for (let count = 0; count < retrieve; count++) { try { return await fetch(url); } catch {} }',
      '}',
    ].join('\n'),
  );
  assert.deepEqual(findings, []);
});
