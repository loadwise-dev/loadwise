// `fetch(url, { ...options })` with `options` from a helper parameter: every caller of a helper no other file
// can reach is followed, and a request is reported only when none of them passes a signal.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const rule = 'http-call-without-timeout';

function fetchLines(source: string): (number | undefined)[] {
  return lint(source)
    .filter((finding: Finding) => finding.ruleId === rule)
    .map((finding: Finding) => finding.line);
}

// cal.com's license client before the fix: a private fetcher spreads destructured options from two callers.
function licenseService(firstCallOptions: string, fetcherModifier = 'private') {
  return `export class LicenseKeyService {
  ${fetcherModifier} async fetcher({ url, options = {} }: { url: string; options?: RequestInit }): Promise<Response> {
    const headers = { ...options.headers, 'Content-Type': 'application/json' };
    return await fetch(url, { ...options, headers });
  }
  async incrementUsage() {
    return this.fetcher({ url: 'https://licensing.test/usage', options: ${firstCallOptions} });
  }
  async checkLicense() {
    return this.fetcher({ url: 'https://licensing.test/check' });
  }
}
`;
}

test('a private helper whose every caller passes options without a signal is reported', () => {
  assert.deepEqual(fetchLines(licenseService("{ method: 'POST', mode: 'cors' }")), [4]);
});

test('a caller that passes a signal keeps the spread unknown', () => {
  assert.deepEqual(fetchLines(licenseService("{ method: 'POST', signal: AbortSignal.timeout(2000) }")), []);
});

test('a caller passing options that are not a literal keeps the spread unknown', () => {
  const source = licenseService('shared').replace('export class', 'declare const shared: RequestInit;\nexport class');
  assert.deepEqual(fetchLines(source), []);
});

test('a public helper other files can call keeps the spread unknown', () => {
  assert.deepEqual(fetchLines(licenseService("{ method: 'POST' }", 'public')), []);
});

test('a module function that is not exported follows its callers; an exported one does not', () => {
  const helper = (exported: string) => `${exported}async function request(url: string, init: RequestInit) {
  return fetch(url, { ...init, method: 'GET' });
}
export async function load() {
  return request('https://api.test/a', { headers: { accept: 'json' } });
}
`;
  assert.deepEqual(fetchLines(helper('')), [2]);
  assert.deepEqual(fetchLines(helper('export ')), []);
});

test('a helper that writes to its options or passes the helper elsewhere keeps the spread unknown', () => {
  const writes = `async function request(url: string, init: RequestInit) {
  init.signal = AbortSignal.timeout(1000);
  return fetch(url, { ...init });
}
export async function load() {
  return request('https://api.test/a', {});
}
`;
  const escapes = `async function request(url: string, init: RequestInit) {
  return fetch(url, { ...init });
}
export async function load() {
  return [request].map((send) => send('https://api.test/a', {}));
}
`;
  assert.deepEqual(fetchLines(writes), []);
  assert.deepEqual(fetchLines(escapes), []);
});
