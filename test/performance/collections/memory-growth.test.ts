import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import { reasonOf } from '../../types/finding-reason.js';

const CACHE_RULE = 'unbounded-module-cache';
const PAYLOAD_RULE = 'whole-payload-in-memory';
const files = {
  'languages.config.ts': 'declare function loadLocales(): string[]; export default { locales: loadLocales() };',
  'settings.ts': "export default { language: 'fr', userId: 'fixed' } as const;",
  'request.ts':
    'declare function currentLocale(): string; export default { get language() { return currentLocale(); } };',
  'node_modules/@nestjs/common/index.d.ts': `export declare function Controller(path?: string): ClassDecorator;
    export declare function Get(path?: string): MethodDecorator;
    export declare function Injectable(options?: object): ClassDecorator;
    export declare const Scope: { REQUEST: number };`,
};
const fetchTypes = `interface Response { arrayBuffer(): Promise<ArrayBuffer>; text(): Promise<string>; body: unknown }
declare function fetch(url: string): Promise<Response>;
declare const Buffer: { from(value: unknown): Uint8Array; concat(chunks: Uint8Array[]): Uint8Array };
declare const sink: { write(value: unknown): void };
`;

function findings(source: string, rule: string) {
  return lint(source, files).filter((finding: Finding) => finding.ruleId === rule);
}

const cacheFindings = (source: string) => findings(source, CACHE_RULE);
const payloadFindings = (source: string) => findings(source, PAYLOAD_RULE);

test('reports a module-level Map that is filled per key and never evicted', () => {
  const [finding] = cacheFindings(`const userCache = new Map<string, object>();
export async function load(id: string) {
  const hit = userCache.get(id);
  if (hit) return hit;
  const value = { id };
  userCache.set(id, value);
  return value;
}`);
  assert.ok(finding);
  assert.match(finding.message, /`userCache` only grows/);
});

test('reports object caches written by key and singleton service fields', () => {
  const found = cacheFindings(`import { Injectable } from '@nestjs/common';
const lookupCache: Record<string, number> = {};
export function remember(key: string) { lookupCache[key] = key.length; }
export function recall(key: string) { return lookupCache[key]; }
@Injectable()
export class Service {
  private readonly computed = new Map<string, number>();
  private readonly resultCache = new Map<string, string>();
  compute(id: string) {
    const hit = this.computed.get(id);
    if (hit !== undefined) return hit;
    this.computed.set(id, id.length);
    return id.length;
  }
  store(id: string) { this.resultCache.set(id, id); }
  fetch(id: string) { return this.resultCache.get(id); }
}`);
  assert.equal(found.length, 3);
});

test('reports one finding per collection however many writes it has', () => {
  assert.equal(
    cacheFindings(`const memoCache = new Map<string, number>();
export function a(key: string) { memoCache.set(key, 1); }
export function b(key: string) { memoCache.set(key, 2); }
export function c(key: string) { return memoCache.get(key); }`).length,
    1,
  );
});

test('checking whether the cache is empty does not bound insertions', () => {
  for (const condition of ['!userCache.size', 'userCache.size === 0', 'userCache.size > 0']) {
    assert.equal(
      cacheFindings(`const userCache=new Map<string,number>();
export function remember(key:string){ if(${condition}) console.log('status'); userCache.set(key,1); }`).length,
      1,
      condition,
    );
  }
});

test('stays silent when the collection is evicted, measured, reset, exported or handed elsewhere', () => {
  assert.deepEqual(
    cacheFindings(`declare function track(value: unknown): void;
const deleted = new Map<string, number>();
export function a(key: string) { deleted.set(key, 1); setTimeout(() => deleted.delete(key), 1000); }
const capped = new Map<string, number>();
export function b(key: string) { if (capped.size > 100) capped.clear(); capped.set(key, 1); }
let reset = new Map<string, number>();
export function c(key: string) { reset.set(key, 1); }
export function resetAll() { reset = new Map(); }
export const shared = new Map<string, number>();
export function d(key: string) { shared.set(key, 1); }
const passed = new Map<string, number>();
export function e(key: string) { passed.set(key, 1); track(passed); }`),
    [],
  );
});

test('stays silent for fixed keys, request-scoped services and collections that are not caches', () => {
  assert.deepEqual(
    cacheFindings(`import { Injectable, Scope } from '@nestjs/common';
const fixedCache = new Map<string, number>();
export function a() { fixedCache.set('config', 1); }
const names = new Set<string>();
export function b(name: string) { names.add(name); }
@Injectable({ scope: Scope.REQUEST })
export class PerRequest {
  private readonly cache = new Map<string, string>();
  store(id: string) { this.cache.set(id, id); }
}
const rows: string[] = [];
export function c(row: string) { rows.push(row); }`),
    [],
  );
});

test('reports a growing array only when it is named like a cache or history', () => {
  assert.equal(
    cacheFindings(`const requestHistory: string[] = [];
export function record(url: string) { requestHistory.push(url); }`).length,
    1,
  );
});

const fsImports = `import { readFile } from 'node:fs/promises';
import * as fs from 'node:fs';
declare function readUpload(): Promise<unknown>;
`;

test('reports a request-derived path read whole into memory', () => {
  const found = payloadFindings(`${fsImports}
export async function download(req: { params: { name: string } }, res: { send(value: unknown): void }) {
  const target = '/var/files/' + req.params.name;
  res.send(await readFile(target));
  res.send(fs.readFileSync(req.params.name));
}`);
  assert.equal(found.length, 2);
});

test('stays silent for fixed paths and for reads outside request handlers', () => {
  assert.deepEqual(
    payloadFindings(`${fsImports}
export async function health(req: unknown, res: { send(value: unknown): void }) { res.send(await readFile('/etc/version')); }
export async function job(name: string) { return readFile(name); }`),
    [],
  );
});

test('preserves property-level provenance when destructuring around request params', () => {
  assert.deepEqual(
    payloadFindings(`${fsImports}
export async function download(req: { params: { name: string } }, res: { send(value: unknown): void }) {
  const { filePath, requestParams } = {
    filePath: '/srv/banner.bin',
    requestParams: req.params,
  };
  void requestParams;
  res.send(await readFile(filePath));
}`),
    [],
  );
  const direct = payloadFindings(`${fsImports}
export async function download(req: { params: { name: string } }, res: { send(value: unknown): void }) {
  const { name } = req.params;
  res.send(await readFile(name));
}`);
  assert.equal(direct.length, 1);
});

test('reports a downloaded body buffered only to be written out', () => {
  const found = payloadFindings(`${fetchTypes}
export async function save(url: string) {
  const response = await fetch(url);
  const bytes = await response.arrayBuffer();
  sink.write(Buffer.from(bytes));
}`);
  assert.equal(found.length, 1);
  assert.match(found[0].message, /pipeline/);
});

test('stays silent when the downloaded body is used for something else', () => {
  assert.deepEqual(
    payloadFindings(`${fetchTypes}
export async function inspect(url: string) {
  const response = await fetch(url);
  const text = await response.text();
  sink.write(text);
  return text.length;
}`),
    [],
  );
});

test('reports stream chunks concatenated only to be written out', () => {
  const found = payloadFindings(`${fetchTypes}
export async function copy(source: AsyncIterable<Uint8Array>) {
  const chunks: Uint8Array[] = [];
  for await (const chunk of source) chunks.push(chunk);
  sink.write(Buffer.concat(chunks));
}`);
  assert.equal(found.length, 1);
});

test('stays silent when the concatenated buffer is parsed or the chunks are not streamed', () => {
  assert.deepEqual(
    payloadFindings(`${fetchTypes}
declare function parse(value: unknown): unknown;
export async function read(source: AsyncIterable<Uint8Array>) {
  const chunks: Uint8Array[] = [];
  for await (const chunk of source) chunks.push(chunk);
  return parse(Buffer.concat(chunks));
}
export function join(parts: Uint8Array[]) {
  const chunks: Uint8Array[] = [];
  for (const part of parts) chunks.push(part);
  sink.write(Buffer.concat(chunks));
}`),
    [],
  );
});

test('stays silent for registries filled at startup or by has-then-set without answering from the map', () => {
  assert.deepEqual(
    cacheFindings(`import { Injectable } from '@nestjs/common';
@Injectable()
export class Registry {
  private readonly handlerCache = new Map<string, () => void>();
  private readonly hooks = new Map<string, string[]>();
  onModuleInit(names: string[]) { for (const name of names) this.handlerCache.set(name, () => undefined); }
  find(name: string) { return this.handlerCache.get(name); }
  register(key: string, hook: string) {
    if (!this.hooks.has(key)) this.hooks.set(key, []);
    this.hooks.get(key)?.push(hook);
  }
}`),
    [],
  );
});

test('stays silent when the key type is a small literal union, enum or boolean', () => {
  assert.deepEqual(
    cacheFindings(`type Mode = 'fast' | 'slow';
enum Kind { A, B }
const modeCache = new Map<string, number>();
export function a(mode: Mode) { const hit = modeCache.get(mode); if (hit) return hit; modeCache.set(mode, 1); return 1; }
const kindCache = new Map<number, number>();
export function b(kind: Kind) { const hit = kindCache.get(kind); if (hit) return hit; kindCache.set(kind, 1); return 1; }
const flagCache = new Map<boolean, number>();
export function c(flag: boolean) { const hit = flagCache.get(flag); if (hit) return hit; flagCache.set(flag, 1); return 1; }`),
    [],
  );
});

test('a key that does not look request-derived is reported as contextual only', () => {
  const source = (parameter: string) => `const scriptCache = new Map<string, string>();
export function load(${parameter}: string) {
  const hit = scriptCache.get(${parameter});
  if (hit) return hit;
  scriptCache.set(${parameter}, ${parameter});
  return ${parameter};
}`;
  assert.match(reasonOf(cacheFindings(source('script'))[0]), /configuration or code/);
  assert.equal(cacheFindings(source('workspaceId'))[0].contextualReason, undefined);
});

test('module cache evidence follows the binding across same-named properties and shadowing', () => {
  const source = [
    'const userCache = new Map<string, object>();',
    'export function load(id: string) {',
    '  const hit = userCache.get(id); if (hit) return hit;',
    '  const value = { id }; userCache.set(id, value); return value;',
    '}',
  ].join('\n');
  for (const unrelated of [
    'export const option = (config: { userCache: boolean }) => config.userCache;',
    'export function reset(userCache: Map<string, object>) { userCache.clear(); }',
  ])
    assert.deepEqual(
      cacheFindings(source + unrelated).map((finding) => finding.line),
      [4],
    );
  assert.deepEqual(cacheFindings(source + 'export { userCache };'), []);
  assert.deepEqual(cacheFindings(source + 'export { userCache as sharedCache };'), []);
  assert.equal(cacheFindings(source + 'export const exposed = { userCache };').length, 0);
});

test('telemetry size reads and seeded maps do not mask unbounded growth, while constant tables stay quiet', () => {
  const telemetry = `const userCache = new Map<string, string>();
declare const gauge: { set(n: number): void };
export function load(userId: string) {
  const hit = userCache.get(userId);
  if (hit) return hit;
  userCache.set(userId, userId);
  gauge.set(userCache.size);
  return userId;
}`;
  assert.deepEqual(
    cacheFindings(telemetry).map((finding) => finding.line),
    [6],
  );

  const seeded = `const tenantCache = new Map<string, number>([['default', 1]]);
export function load(tenantId: string) {
  const hit = tenantCache.get(tenantId);
  if (hit !== undefined) return hit;
  tenantCache.set(tenantId, 1);
  return 1;
}`;
  assert.deepEqual(
    cacheFindings(seeded).map((finding) => finding.line),
    [5],
  );

  const truncated = `const historyCache: string[] = [];
export function record(userId: string) {
  historyCache.push(userId);
  historyCache.length = 0;
}`;
  assert.deepEqual(cacheFindings(truncated), []);

  const constantTable = `const lookup = new Map<string, number>([['a', 1], ['b', 2]]);
export function read(id: string) { return lookup.get(id) ?? 0; }`;
  assert.deepEqual(cacheFindings(constantTable), []);
});

test('configured cache keys require every component to use a checked value or literal fallback', () => {
  const source = `const locales = ['fr', 'en'];
const bundles = ['messages'];
const translationCache = new Map<string, object>();
export function translate(input: string, name: string) {
  let locale = input;
  locale = locales.includes(locale) ? locale : 'en';
  const bundle = bundles.includes(name) ? name : 'messages';
  const key = \`\${locale}/\${bundle}\`;
  const hit = translationCache.get(key);
  if (hit) return hit;
  translationCache.set(key, {});
}`;
  assert.ok(cacheFindings(source)[0].contextualReason);
  for (const change of [
    source.replace('? name', '? input'),
    source.replace("'messages';", 'input;'),
    source.replace('const key', 'locale = input; const key'),
    source.replace('const key', '[locale] = [input]; const key'),
    source.replace('const key', '({ locale } = { locale: input }); const key'),
    source.replace('locale = locales', 'if (name) locale = locales'),
    source.replace('locales.includes', 'input.includes'),
  ])
    assert.equal(cacheFindings(change)[0].contextualReason, undefined);
});

test('private locale cache only inherits context from exclusively configured callers', () => {
  const source = `import settings from './settings';
const cache = new Map<string, object>();
function read(language: string) {
  const hit = cache.get(language);
  if (hit) return hit;
  cache.set(language, new Intl.Collator(language));
}
export function show() { return read(settings.language || 'en'); }`;
  assert.ok(cacheFindings(source)[0].contextualReason);
  for (const change of [
    source + 'export { read };',
    source + 'export function raw(input: string) { return read(input); }',
    source.replace('const hit', 'language = getInput(); const hit'),
    source.replace('const hit', '[language] = [getInput()]; const hit'),
    source.replace('const hit', '({ input: [language] } = getInput()); const hit'),
    source.replace('settings.language', 'settings.userId'),
    source.replace('./settings', './request'),
    source.replace('./settings', './missing'),
    source.replace('new Intl.Collator(language)', '{}'),
  ])
    assert.equal(cacheFindings(change)[0].contextualReason, undefined);
});

test('unbounded locale key is firm on server even when resource lookup is normalized', () => {
  const unbounded = cacheFindings(`type SupportedLocale = 'en' | 'fr';
declare function normalizeLocale(input: string): SupportedLocale;
declare function loadBundle(locale: SupportedLocale, ns: string): object;
const i18nCache = new Map<string, object>();
export function getTranslator(locale: string, ns: string) {
  const key = \`\${locale}:\${ns}\`;
  const hit = i18nCache.get(key);
  if (hit) return hit;
  const bundle = loadBundle(normalizeLocale(locale), ns);
  i18nCache.set(key, bundle);
  return bundle;
}`);
  assert.equal(unbounded.length, 1);
  assert.equal(unbounded[0].contextualReason, undefined);
  assert.equal(unbounded[0].line, 10);
  assert.equal(unbounded[0].column, 13);

  const normalizedKey = cacheFindings(`declare function normalizeLocale(input: string): string;
const i18nCache = new Map<string, object>();
export function getTranslator(locale: string) {
  const normalized = normalizeLocale(locale);
  const hit = i18nCache.get(normalized);
  if (hit) return hit;
  const bundle = {};
  i18nCache.set(normalized, bundle);
  return bundle;
}`);
  assert.equal(normalizedKey.length, 1);
  assert.equal(normalizedKey[0].line, 8);
  assert.equal(normalizedKey[0].column, 13);
  assert.match(reasonOf(normalizedKey[0]), /configuration or code/);

  const callKey = cacheFindings(`declare function normalizeLocale(input: string): string;
const i18nCache = new Map<string, object>();
export function getTranslator(locale: string) {
  const hit = i18nCache.get(normalizeLocale(locale));
  if (hit) return hit;
  const bundle = {};
  i18nCache.set(normalizeLocale(locale), bundle);
  return bundle;
}`);
  assert.equal(callKey.length, 1);
  assert.equal(callKey[0].line, 7);
  assert.equal(callKey[0].column, 13);
  assert.match(reasonOf(callKey[0]), /configuration or code/);

  const bounded = cacheFindings(`type SupportedLocale = 'en' | 'fr';
declare function normalizeLocale(input: string): SupportedLocale;
declare function loadBundle(locale: SupportedLocale): object;
const i18nCache = new Map<SupportedLocale, object>();
export function getTranslator(locale: string) {
  const normalized = normalizeLocale(locale);
  const hit = i18nCache.get(normalized);
  if (hit) return hit;
  const bundle = loadBundle(normalized);
  i18nCache.set(normalized, bundle);
  return bundle;
}`);
  assert.deepEqual(bounded, []);
});

test('a key checked against a list with a literal fallback is configured even when the list is imported', () => {
  const source = `import settings from './languages.config';
const SUPPORTED = ['common'];
const translationCache = new Map<string, object>();
export function load(rawLocale: string, rawNs: string) {
  let locale = rawLocale;
  locale = settings.locales.includes(locale) ? locale : 'en';
  const ns = SUPPORTED.includes(rawNs) ? rawNs : 'common';
  const key = \`\${locale}-\${ns}\`;
  const hit = translationCache.get(key);
  if (hit) return hit;
  translationCache.set(key, {});
}`;
  assert.ok(cacheFindings(source)[0].contextualReason);
  for (const change of [
    source.replace('? locale', '? rawLocale'),
    source.replace("'en';", 'rawLocale;'),
    source.replace('settings.locales.includes(locale)', 'rawLocale.length > 2'),
    source.replace('settings.locales.includes', 'settings.locales.concat(rawNs).includes'),
  ])
    assert.equal(cacheFindings(change)[0].contextualReason, undefined);
});

test('a private Intl helper keyed by the imported language property is configured, a getter or an escape is not', () => {
  const source = `import i18n from './i18n';
const catalogues = new Map<string, object>();
function catalogue(language: string) {
  let entry = catalogues.get(language);
  if (!entry) {
    entry = { collator: new Intl.Collator(language), names: new Intl.DisplayNames([language], { type: 'region' }) };
    catalogues.set(language, entry);
  }
  return entry;
}
export const names = () => catalogue(i18n.language || 'en');`;
  const i18nFiles = {
    ...files,
    'i18n.ts': 'declare const i18n: { language: string }; export default i18n;',
  };
  const check = (code: string) => lint(code, i18nFiles).filter((finding: Finding) => finding.ruleId === CACHE_RULE);
  assert.ok(check(source)[0].contextualReason);
  for (const change of [
    source + 'export function raw(input: string) { return catalogue(input); }',
    source + 'export { catalogue };',
    source.replace("'./i18n'", "'./request'"),
    source.replace(
      "{ collator: new Intl.Collator(language), names: new Intl.DisplayNames([language], { type: 'region' }) }",
      '{}',
    ),
  ])
    assert.equal(check(change)[0].contextualReason, undefined);
});
