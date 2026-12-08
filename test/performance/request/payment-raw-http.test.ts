import assert from 'node:assert/strict';
import { test } from 'node:test';
import { withProgram } from '../helpers.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import type { ProgramAdapter } from '../../../lib/shared/types.js';
import { sourceFileEndingWith } from '../../types/program-files.js';

const native = process.env.PERF_CHECK_TEST_NATIVE === '1' ? await import('../native-fixture.js') : undefined;
const paymentRule = 'payment-missing-idempotency-key';

const project = {
  'globals.d.ts': 'declare function fetch(input: string, init?: object): Promise<unknown>;',
  'node_modules/axios/index.d.ts': `
    export interface AxiosRequestConfig { url?: string; method?: string; headers?: object; data?: unknown }
    export interface AxiosInstance {
      post(url: string, data?: unknown, config?: AxiosRequestConfig): Promise<unknown>;
      request(config: AxiosRequestConfig): Promise<unknown>;
    }
    export interface AxiosStatic extends AxiosInstance {
      (config: AxiosRequestConfig): Promise<unknown>;
    }
    declare const axios: AxiosStatic;
    export default axios;`,
};

function paymentLines(source: string): number[] {
  const fileName = 'payments.ts';
  const files = { ...project, [fileName]: source };
  const lines = (program: ProgramAdapter, file: Parameters<typeof analyzeFile>[1]) =>
    analyzeFile(program, file)
      .filter((finding) => finding.ruleId === paymentRule)
      .map((finding) => finding.line ?? 0);
  if (native) return native.withNativeFixture(fileName, files, lines);
  return withProgram('', files, (program) => lines(program, sourceFileEndingWith(program, fileName)));
}

test('raw fetch and axios POSTs to a Stripe money endpoint without an Idempotency-Key header are reported', () => {
  const source = `import axios from 'axios';
const CHARGES = 'https://api.stripe.com/v1/charges';
export async function pay(body: string, transfer: string) {
  await fetch('https://api.stripe.com/v1/payment_intents', { method: 'POST', headers: { Authorization: 'Bearer key' }, body });
  await fetch(CHARGES, { method: 'post', body });
  await fetch(\`https://api.stripe.com/v1/transfers/\${transfer}/reversals\`, { method: 'POST', body });
  await axios.post('https://api.stripe.com/v1/refunds', body, { headers: { Authorization: 'Bearer key' } });
  await axios.post('https://api.stripe.com/v1/payouts', body);
  await axios({ method: 'post', url: 'https://api.stripe.com/v1/transfers', data: body });
  await axios.request({ method: 'POST', url: 'https://api.stripe.com/v1/subscriptions' });
}`;
  assert.deepEqual(paymentLines(source), [4, 5, 6, 7, 8, 9, 10]);
});

test('raw Stripe requests with a key, a GET, another endpoint or unknown headers stay quiet', () => {
  const source = `import axios from 'axios';
declare const headers: Record<string, string>;
declare const extra: object;
declare function send(url: string, init: object): Promise<unknown>;
export async function pay(body: string, key: string, charge: string, path: string) {
  await fetch('https://api.stripe.com/v1/charges', { method: 'POST', headers: { 'Idempotency-Key': key }, body });
  await fetch('https://api.stripe.com/v1/charges', { method: 'POST', headers: { 'idempotency-key': key }, body });
  await fetch('https://api.stripe.com/v1/charges', { method: 'POST', headers, body });
  await fetch('https://api.stripe.com/v1/charges', { method: 'POST', headers: { ...extra }, body });
  await fetch('https://api.stripe.com/v1/charges', { body });
  await fetch(\`https://api.stripe.com/v1/charges/\${charge}\`, { method: 'POST', body });
  await fetch(\`https://api.stripe.com/v1/\${path}\`, { method: 'POST', body });
  await fetch('https://api.stripe.com/v1/customers', { method: 'POST', body });
  await send('https://api.stripe.com/v1/charges', { method: 'POST', body });
  await axios.post('https://api.stripe.com/v1/refunds', body, { headers: { 'Idempotency-Key': key } });
  await axios.post('https://api.stripe.com/v1/refunds', body, extra);
  await axios({ method: 'get', url: 'https://api.stripe.com/v1/charges' });
}`;
  assert.deepEqual(paymentLines(source), []);
});

test('a project function named fetch stays quiet', () => {
  const source = `async function fetch(url: string, init: object) { return [url, init]; }
export async function pay(body: string) {
  await fetch('https://api.stripe.com/v1/charges', { method: 'POST', body });
}`;
  assert.deepEqual(paymentLines(source), []);
});
