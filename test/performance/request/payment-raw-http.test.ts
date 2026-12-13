import assert from 'node:assert/strict';
import { test } from 'node:test';
import { withProgram } from '../helpers.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import type { ProgramAdapter } from '../../../lib/shared/types.js';
import { sourceFileEndingWith } from '../../types/program-files.js';

const native = process.env.PERF_CHECK_TEST_NATIVE === '1' ? await import('../native-fixture.js') : undefined;
const paymentRule = 'payment-missing-idempotency-key';

const project = {
  'globals-node.d.ts': "declare module 'node:crypto' { export function randomUUID(): string; }",
  'node_modules/p-retry/index.d.ts':
    'export default function retry<T>(task: () => Promise<T>, options?: object): Promise<T>;',
  'globals.d.ts': 'declare function fetch(input: string, init?: object): Promise<unknown>;',
  'node_modules/axios/index.d.ts': `
    export interface AxiosRequestConfig { url?: string; method?: string; headers?: object; data?: unknown }
    export interface AxiosInstance {
      post(url: string, data?: unknown, config?: AxiosRequestConfig): Promise<unknown>;
      request(config: AxiosRequestConfig): Promise<unknown>;
    }
    export interface AxiosStatic extends AxiosInstance {
      defaults: { headers: { common: Record<string, unknown>; post: Record<string, unknown> } };
      interceptors: { request: { use(callback: (config: { headers: { delete(name: string): boolean } }) => unknown, rejected?: unknown, options?: unknown): number } };
      (config: AxiosRequestConfig): Promise<unknown>;
    }
    declare const axios: AxiosStatic;
    export default axios;`,
};

function paymentFindings(source: string, sources: Record<string, string> = {}) {
  const fileName = 'payments.ts';
  const files = { ...project, ...sources, [fileName]: source };
  const findings = (program: ProgramAdapter, file: Parameters<typeof analyzeFile>[1]) =>
    analyzeFile(program, file).filter((finding) => finding.ruleId === paymentRule);
  if (native) return native.withNativeFixture(fileName, files, findings);
  return withProgram('', files, (program) => findings(program, sourceFileEndingWith(program, fileName)));
}

function paymentLines(source: string, sources: Record<string, string> = {}): number[] {
  return paymentFindings(source, sources).map((finding) => finding.line ?? 0);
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
test('Axios omitted keys report while serialized header values stay quiet', () => {
  const source = `import axios from 'axios';
const disabled = false;
export async function pay(data: string) {
  await axios.post('https://api.stripe.com/v1/refunds', data, { headers: { 'Idempotency-Key': undefined } });
  await axios.post('https://api.stripe.com/v1/refunds', data, { headers: { 'Idempotency-Key': null } });
  await axios.post('https://api.stripe.com/v1/refunds', data, { headers: { 'Idempotency-Key': disabled } });
  await axios.post('https://api.stripe.com/v1/refunds', data, { headers: { 'Idempotency-Key': 0 } });
  await axios.post('https://api.stripe.com/v1/refunds', data, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
}`;
  assert.deepEqual(paymentLines(source), [4, 5, 6]);
});

test('Fetch checks static header tuples and resolves const URL alias chains', () => {
  const source = `const endpoint = 'https://api.stripe.com/v1/refunds';
const alias = endpoint;
declare const dynamicName: string;
declare const shared: [string, string][];
export async function pay(data: string) {
  await fetch(alias, { method: 'POST', body: data });
  await fetch(endpoint, { method: 'POST', headers: [['Accept', 'application/json']] });
  await fetch(endpoint, { method: 'POST', headers: [] });
  await fetch(endpoint, { method: 'POST', headers: [['idempotency-key', 'order-1']] });
  await fetch(endpoint, { method: 'POST', headers: [[dynamicName, 'value']] });
  await fetch(endpoint, { method: 'POST', headers: [...shared] });
}`;
  assert.deepEqual(paymentLines(source), [6, 7, 8]);
});

test('an adjacent unconditional Axios interceptor that deletes the key keeps the request reviewable', () => {
  const source = `import axios from 'axios';
export async function pay(data: string) {
  axios.interceptors.request.use((config) => { config.headers.delete('idempotency-key'); return config; });
  await axios.post('https://api.stripe.com/v1/refunds', data, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
}
export async function other(data: string) {
  axios.interceptors.request.use((config) => { config.headers.delete('accept'); return config; });
  await axios.post('https://api.stripe.com/v1/refunds', data, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
}
export async function maybe(data: string) {
  axios.interceptors.request.use((config) => { config.headers.delete('Idempotency-Key'); return config; }, undefined, { runWhen: () => false });
  await axios.post('https://api.stripe.com/v1/refunds', data, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
}`;
  assert.deepEqual(paymentLines(source), [4]);
});

test('globalThis fetch follows long const aliases and ignores shadowed or cyclic bindings', () => {
  const source = `import * as urls from './urls';
const endpoint = urls.refunds;
const first = endpoint;
const second = first;
const third = second;
const fourth = third;
const fifth = fourth;
const sixth = fifth;
const cycleStart = cycleEnd;
const cycleEnd = cycleStart;
export async function pay() {
  await globalThis.fetch(sixth, { method: 'POST' });
  await fetch(cycleEnd, { method: 'POST' });
}
export async function mock(globalThis: { fetch(url: string, options: object): unknown }) {
  await globalThis.fetch(sixth, { method: 'POST' });
}`;
  const urls = `export const refunds = 'https://api.stripe.com/v1/refunds';`;
  assert.deepEqual(paymentLines(source, { 'urls.ts': urls }), [12]);
});

test('Axios reviews header deletion with an optional rejection callback and inert statements', () => {
  const source = `import axios from 'axios';
declare const key: string;
export async function review() {
  axios.interceptors.request.use((config) => { config.headers.delete('Idempotency-Key'); return config; }, () => undefined);
  const body = 'body';
  await axios.post('https://api.stripe.com/v1/refunds', body, { headers: { 'Idempotency-Key': key } });
}
export async function differentCase(data: string) {
  axios.interceptors.request.use((config) => { delete config.headers['idempotency-key']; return config; });
  await axios.post('https://api.stripe.com/v1/refunds', data, { headers: { 'Idempotency-Key': key } });
}
export async function unknownEffect(data: string, reset: () => void) {
  axios.interceptors.request.use((config) => { config.headers.delete('idempotency-key'); return config; });
  reset();
  await axios.post('https://api.stripe.com/v1/refunds', data, { headers: { 'Idempotency-Key': key } });
}`;
  assert.deepEqual(paymentLines(source), [6]);
});

test('Fetch reports omitted headers and follows direct namespace URL constants', () => {
  const source = `import * as urls from './urls';
const omitted = undefined;
export async function pay() {
  await fetch(urls.refunds, { method: 'POST', headers: undefined });
  await fetch(urls.refunds, { method: 'POST', headers: omitted });
  await fetch(urls.refunds, { method: 'POST' });
  await fetch(urls.refunds, { method: 'POST', headers: null });
}`;
  const urls = `export const refunds = 'https://api.stripe.com/v1/refunds';`;
  assert.deepEqual(paymentLines(source, { 'urls.ts': urls }), [4, 5, 6]);
});

test('Axios reads preceding key changes for awaited assignments and returned calls', () => {
  const source = `import axios from 'axios';
const refund = 'https://api.stripe.com/v1/refunds';
export async function assigned(data: string) {
  axios.interceptors.request.use((config) => { config.headers.delete('idempotency-key'); return config; });
  const result = await axios.post(refund, data, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
  return result;
}
export async function returned(data: string) {
  axios.interceptors.request.use((config) => { config.headers.delete('idempotency-key'); return config; });
  return axios.post(refund, data, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
}
export async function defaulted(data: string) {
  axios.defaults.headers.post['Idempotency-Key'] = 'order-3';
  return axios.post(refund, data);
}
export async function explicitOmission(data: string) {
  axios.defaults.headers.common['Idempotency-Key'] = 'order-4';
  return axios.post(refund, data, { headers: { 'Idempotency-Key': false } });
}`;
  assert.deepEqual(paymentLines(source), [5, 10, 14, 18]);
});

test('reports a fresh UUID generated in a known retry callback and keeps a stable key quiet', () => {
  const source = `import retry from 'p-retry';
import { randomUUID as createKey } from 'node:crypto';
const endpoint = 'https://api.stripe.com/v1/refunds';
export function fresh() {
  return retry(() => fetch(endpoint, { method: 'POST', headers: { 'Idempotency-Key': crypto.randomUUID() } }));
}
export function stable() {
  const key = crypto.randomUUID();
  return retry(() => fetch(endpoint, { method: 'POST', headers: { 'Idempotency-Key': key } }));
}
export function disabled() {
  return retry(() => fetch(endpoint, { method: 'POST', headers: { 'Idempotency-Key': crypto.randomUUID() } }), { retries: 0 });
}
export function local(crypto: { randomUUID(): string }) {
  return retry(() => fetch(endpoint, { method: 'POST', headers: { 'Idempotency-Key': crypto.randomUUID() } }));
}
export function fromNode() {
  return retry(() => fetch(endpoint, { method: 'POST', headers: { 'Idempotency-Key': createKey() } }));
}
export function empty() {
  return retry(() => fetch(endpoint, { method: 'POST', headers: { 'Idempotency-Key': crypto.randomUUID() } }), {});
}`;
  assert.deepEqual(paymentLines(source), [5, 18, 21]);
});

test('Axios does not confuse defaults merging or assume interceptor property casing', () => {
  const source = `import axios from 'axios';
const refund = 'https://api.stripe.com/v1/refunds';
export async function keepsCase(data: string) {
  axios.defaults.headers.common['idempotency-key'] = 'order-1';
  axios.interceptors.request.use((config) => { delete config.headers['Idempotency-Key']; return config; });
  return axios.post(refund, data, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
}
export async function merges(data: string) {
  axios.defaults.headers.post['Idempotency-Key'] = 'order-1';
  return axios.post(refund, data, { headers: { Accept: 'application/json' } });
}
export async function omits(data: string) {
  axios.defaults.headers.post['Idempotency-Key'] = 'order-1';
  return axios.post(refund, data, { headers: { 'idempotency-key': null } });
}`;
  assert.deepEqual(paymentLines(source), [10, 14]);
});

test('Axios follows const aliases of its import without assuming mutable receiver identity', () => {
  const source = `import axios, { type AxiosStatic } from 'axios';
const refund = 'https://api.stripe.com/v1/refunds';
const alias = axios;
const sameClient = alias;
export async function shared() {
  sameClient.interceptors.request.use((config) => { config.headers.delete('idempotency-key'); return config; });
  return axios.post(refund, {}, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
}
export async function reassigned(next: AxiosStatic) {
  let client = axios;
  const previous = client;
  client = next;
  previous.interceptors.request.use((config) => { config.headers.delete('idempotency-key'); return config; });
  return client.post(refund, {}, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
}`;
  assert.deepEqual(paymentLines(source), [7]);
});

test('Axios accepts const require roots while rejecting mutable require bindings', () => {
  const source = `import type { AxiosStatic } from 'axios';
const refund = 'https://api.stripe.com/v1/refunds';
const axiosClient = require('axios');
const alias = axiosClient;
export async function sharedRequire() {
  alias.interceptors.request.use((config) => { config.headers.delete('idempotency-key'); return config; });
  return axiosClient.post(refund, {}, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
}
export async function reassignedRequire(next: AxiosStatic) {
  let client: AxiosStatic = require('axios');
  const previous = client;
  client = next;
  previous.interceptors.request.use((config) => { config.headers.delete('idempotency-key'); return config; });
  return client.post(refund, {}, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
}`;
  assert.deepEqual(paymentLines(source), [7]);
});

test('reports omitted Axios aliases and an interceptor removing the inherited key', () => {
  const source = `import axios from 'axios';
const endpoint = 'https://api.stripe.com/v1/refunds';
const missing = undefined;
const intermediate = missing;
const key = intermediate;
export async function aliasedOmission() {
  return axios.post(endpoint, {}, { headers: { 'Idempotency-Key': key } }); // finding
}
export async function removedDefault() {
  axios.interceptors.request.use((config) => { config.headers.delete('Idempotency-Key'); return config; });
  axios.defaults.headers.post['Idempotency-Key'] = 'order-1';
  return axios.post(endpoint, {}); // finding
}
export async function presentDefault() {
  axios.interceptors.request.use((config) => { config.headers.delete('Accept'); return config; });
  axios.defaults.headers.post['Idempotency-Key'] = 'order-2';
  return axios.post(endpoint, {}); // finding
}`;
  const expected = source.split('\n').flatMap((line, index) => (line.endsWith('// finding') ? [index + 1] : []));
  assert.deepEqual(paymentLines(source), expected);
});

test('reports retry-local UUID aliases and namespace generators but preserves a snapshot', () => {
  const source = `import retry from 'p-retry';
import * as nodeCrypto from 'node:crypto';
const endpoint = 'https://api.stripe.com/v1/refunds';
const saved = nodeCrypto.randomUUID();
export async function retryWork() {
  await retry(async () => {
    const generated = crypto.randomUUID();
    const key = generated;
    return fetch(endpoint, { method: 'POST', headers: { 'Idempotency-Key': key } }); // finding
  });
  await retry(() => fetch(endpoint, { method: 'POST', headers: { 'Idempotency-Key': nodeCrypto.randomUUID() } })); // finding
  await retry(() => fetch(endpoint, { method: 'POST', headers: { 'Idempotency-Key': saved } }));
}`;
  const expected = source.split('\n').flatMap((line, index) => (line.endsWith('// finding') ? [index + 1] : []));
  assert.deepEqual(paymentLines(source), expected);
});

test('recognizes a case-variant Stripe authority and preserves path case', () => {
  const source = `export async function charge() {
  await fetch('https://API.STRIPE.COM/v1/charges', { method: 'POST' });
  await fetch('https://API.STRIPE.COM/v1/Charges', { method: 'POST' });
  await fetch('https://API.STRIPE.COM.example.test/v1/charges', { method: 'POST' });
}`;
  assert.deepEqual(paymentLines(source), [2]);
});

test('inspects Axios common and post header buckets while keeping empty buckets reportable', () => {
  const source = `import axios from 'axios';
const endpoint = 'https://api.stripe.com/v1/charges';
export async function buckets() {
  await axios.post(endpoint, {}, { headers: { post: { 'Idempotency-Key': crypto.randomUUID() } } });
  await axios.post(endpoint, {}, { headers: { common: { 'Idempotency-Key': crypto.randomUUID() } } });
  await axios.post(endpoint, {}, { headers: { post: {}, common: { Accept: 'application/json' } } }); // finding
  await axios.post(endpoint, {}, { headers: { post: { 'Idempotency-Key': undefined } } }); // finding
  await fetch(endpoint, { method: 'POST', headers: { post: { 'Idempotency-Key': crypto.randomUUID() } } as any }); // finding
}`;
  const expected = source.split('\n').flatMap((line, index) => (line.endsWith('// finding') ? [index + 1] : []));
  assert.deepEqual(paymentLines(source), expected);
});

test('Axios does not trust an interceptor registered on a mutable let receiver', () => {
  const source = `import axios, { type AxiosStatic } from 'axios';
const refund = 'https://api.stripe.com/v1/refunds';
export async function reassignedBeforeRequest(next: AxiosStatic) {
  let client = axios;
  client.interceptors.request.use((config) => {
    client = next;
    config.headers.delete('idempotency-key');
    return config;
  });
  return client.post(refund, {}, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
}
export async function immutableClient() {
  const client = axios;
  client.interceptors.request.use((config) => { config.headers.delete('idempotency-key'); return config; });
  return client.post(refund, {}, { headers: { 'Idempotency-Key': crypto.randomUUID() } });
}`;
  assert.deepEqual(paymentLines(source), [15]);
});

test('a constant Idempotency-Key header or Axios default is reported as reused across payments', () => {
  const source = `import axios from 'axios';
const endpoint = 'https://api.stripe.com/v1/refunds';
const sharedKey = 'refund-key';
export async function literalHeaders(orderId: string) {
  await fetch(endpoint, { method: 'POST', headers: { 'Idempotency-Key': 'refund-key' } }); // finding
  await fetch(endpoint, { method: 'POST', headers: { 'Idempotency-Key': sharedKey } }); // finding
  await axios.post(endpoint, {}, { headers: { 'Idempotency-Key': \`refund-key\` } }); // finding
  await axios.post(endpoint, {}, { headers: { post: { 'Idempotency-Key': sharedKey } } }); // finding
  await fetch(endpoint, { method: 'POST', headers: { 'Idempotency-Key': orderId } });
  await axios.post(endpoint, {}, { headers: { 'Idempotency-Key': \`refund-\${orderId}\` } });
}
export async function literalDefault() {
  axios.defaults.headers.post['Idempotency-Key'] = 'refund-key';
  return axios.post(endpoint, {}); // finding
}`;
  const expected = source.split('\n').flatMap((line, index) => (line.endsWith('// finding') ? [index + 1] : []));
  const findings = paymentFindings(source);
  assert.deepEqual(
    findings.map((finding) => finding.line),
    expected,
  );
  for (const finding of findings) assert.match(finding.message, /must be unique per operation/);
});
