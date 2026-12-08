import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

function retryLines(source: string) {
  return lint(source, {})
    .filter((finding: Finding) => finding.ruleId === 'retry-without-backoff')
    .map(({ line }) => line);
}

test('reports superagent .retry() chains, which resend without any delay', () => {
  const source = [
    "import superagent from 'superagent';",
    'export async function load(url: string) {',
    '  await superagent.get(url).retry(3);',
    '  await superagent.post(url).send({ a: 1 }).retry();',
    '  return superagent.get(url).timeout(1000).retry(true, () => true);',
    '}',
  ].join('\n');
  assert.deepEqual(retryLines(source), [3, 4, 5]);
});

test('stays quiet for .retry(0), an unknown count and retry methods of other clients', () => {
  const source = [
    "import superagent from 'superagent';",
    "import { retry } from './retry';",
    'export async function load(url: string, count: number, client: { get(u: string): { retry(n: number): void } }) {',
    '  await superagent.get(url).retry(0);',
    '  await superagent.get(url).retry(count);',
    '  client.get(url).retry(3);',
    '  retry.retry(3);',
    '}',
  ].join('\n');
  assert.deepEqual(retryLines(source), []);
});
