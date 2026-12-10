import assert from 'node:assert/strict';
import { test } from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

function check(source: string) {
  return lint(source).filter((finding: Finding) => finding.ruleId === 'session-memory-store');
}

test('reports Remix and React Router memory session storage', () => {
  for (const moduleName of ['@remix-run/node', '@remix-run/cloudflare', 'react-router']) {
    const findings = check(
      [
        `import { createMemorySessionStorage } from '${moduleName}';`,
        "export const storage = createMemorySessionStorage({ cookie: { name: '__session' } });",
      ].join('\n'),
    );
    assert.equal(findings.length, 1, moduleName);
    assert.match(findings[0].message, /createMemorySessionStorage/);
  }
});

test('allows environment-switched memory storage and cookie storage', () => {
  const switched = [
    "import { createCookieSessionStorage, createMemorySessionStorage } from '@remix-run/node';",
    'export const storage =',
    "  process.env.NODE_ENV === 'test' ? createMemorySessionStorage() : createCookieSessionStorage({ cookie });",
  ].join('\n');
  assert.deepEqual(check(switched), []);
  const cookie = [
    "import { createCookieSessionStorage } from '@remix-run/node';",
    'export const storage = createCookieSessionStorage({ cookie });',
  ].join('\n');
  assert.deepEqual(check(cookie), []);
  // A local helper with the same name is not the Remix storage.
  assert.deepEqual(check('const createMemorySessionStorage = () => ({}); createMemorySessionStorage();'), []);
});

test('reports memory storage on the production side of an environment check', () => {
  const production = [
    "import { createCookieSessionStorage, createMemorySessionStorage } from '@remix-run/node';",
    'export const storage =',
    "  process.env.NODE_ENV === 'production' ? createMemorySessionStorage() : createCookieSessionStorage({ cookie });",
  ].join('\n');
  assert.equal(check(production).length, 1);
  const developmentOnly = [
    "import { createCookieSessionStorage, createMemorySessionStorage } from '@remix-run/node';",
    'export const storage =',
    "  process.env.NODE_ENV === 'production' ? createCookieSessionStorage({ cookie }) : createMemorySessionStorage();",
  ].join('\n');
  assert.deepEqual(check(developmentOnly), []);
});

test('allows memory storage behind a compound development guard', () => {
  const compound = [
    "import { createMemorySessionStorage } from '@remix-run/node';",
    'export let storage;',
    "if (isDev && process.env.NODE_ENV === 'development') storage = createMemorySessionStorage();",
  ].join(' ');
  assert.deepEqual(check(compound), []);
});

test('reports memory storage called through a namespace import', () => {
  const namespace = [
    "import * as remix from '@remix-run/node';",
    'export const storage = remix.createMemorySessionStorage();',
  ].join('\n');
  assert.equal(check(namespace).length, 1);
});

const adonisConfig = (store: string) =>
  [
    "import env from '#start/env';",
    "import { defineConfig, stores } from '@adonisjs/session';",
    'export default defineConfig({',
    '  enabled: true,',
    `  store: ${store},`,
    '  stores: { cookie: stores.cookie() },',
    '});',
  ].join('\n');

test("reports an Adonis session config whose active store is 'memory'", () => {
  const findings = check(adonisConfig("'memory'"));
  assert.equal(findings.length, 1);
  assert.match(findings[0].message, /Adonis/);
});

test('allows an Adonis session store read from the environment or set to cookie', () => {
  assert.deepEqual(check(adonisConfig("env.get('SESSION_DRIVER')")), []);
  assert.deepEqual(check(adonisConfig("'cookie'")), []);
});

test('reads Adonis store keys and respects the last effective property', () => {
  const config = (options: string) =>
    check(`import { defineConfig } from '@adonisjs/session'; defineConfig(${options});`);
  assert.equal(config("{ 'store': 'memory' }").length, 1);
  assert.equal(config("{ store: 'cookie', ...{ ['store']: 'memory' } }").length, 1);
  assert.deepEqual(config("{ store: 'memory', store: 'cookie' }"), []);
  assert.deepEqual(config("{ store: 'memory', ...{ store: 'redis' } }"), []);
  assert.deepEqual(config("{ store: 'memory', ...unknownOptions }"), []);
  assert.equal(config("{ ...unknownOptions, store: 'memory' }").length, 1);
});

test('resolves factory aliases and only trusts session options which cannot be changed', () => {
  const source = `import * as remix from '@remix-run/node';
import { defineConfig } from '@adonisjs/session';
const createStorage = remix.createMemorySessionStorage;
const configure = defineConfig;
const options = { store: 'memory' };
export const storage = createStorage();
export const config = configure(options);
const changed = { store: 'memory' };
changed.store = 'redis';
export const changedConfig = configure(changed);
export const escaped = { store: 'memory' };
export const escapedConfig = configure(escaped);`;
  assert.deepEqual(
    check(source).map(({ line }) => line),
    [5, 6],
  );
});

test('reads Adonis options when an unrelated export reuses the options name', () => {
  const source = `import { defineConfig } from '@adonisjs/session';
const marker = true;
export { marker as options };
const options = { store: 'memory' };
defineConfig(options);
const escaped = { store: 'memory' };
export { escaped };
defineConfig(escaped);`;
  assert.deepEqual(
    check(source).map(({ line }) => line),
    [4],
  );
});

test('leaves Adonis session configs with getter effects opaque', () => {
  const source = `import { defineConfig } from '@adonisjs/session';
defineConfig({ store: 'memory', get enabled() { this.store = 'cookie'; return true; } });
defineConfig({ store: 'memory', enabled: true });`;
  assert.deepEqual(
    check(source).map(({ line }) => line),
    [3],
  );
});

test('reads a local Adonis spread when options cannot escape or invoke getters', () => {
  const source = `import { defineConfig } from '@adonisjs/session';
const memory = { store: 'memory' };
defineConfig({ ...memory });
const changed = { store: 'memory' };
mutateOptions(changed);
defineConfig({ ...changed });
const getter = { store: 'memory', get other() { this.store = 'cookie'; return true; } };
defineConfig({ ...getter });`;
  assert.deepEqual(
    check(source).map(({ line }) => line),
    [2],
  );
});

test('ignores type-only references to local Adonis session options', () => {
  const source = `import { defineConfig } from '@adonisjs/session';
const options = { store: 'memory' };
type SessionOptions = typeof options;
defineConfig(options);`;
  assert.deepEqual(
    check(source).map(({ line }) => line),
    [2],
  );
});

test('counts instantiation expressions as value references to local Adonis session options', () => {
  const source = `import { defineConfig } from '@adonisjs/session';
const options = {
  store: 'memory',
  useRedis<T>() { this.store = 'redis'; },
};
(options.useRedis<string>)();
defineConfig(options);`;
  assert.deepEqual(check(source), []);
});

test('resolves const aliases of the Adonis store value', () => {
  const source = `import { defineConfig } from '@adonisjs/session';
const memory = 'memory';
defineConfig({ store: memory });
const nested = memory;
defineConfig({ store: nested });
const shared = 'memory';
log(shared);
defineConfig({ store: shared });
const dynamic = process.env.SESSION_DRIVER;
defineConfig({ store: dynamic });
defineConfig({ store: 'redis' });`;
  assert.deepEqual(
    check(source).map(({ line }) => line),
    [3, 5, 8],
  );
});

test('resolves deep single-use Adonis option aliases and overwritten setters', () => {
  const source = `import { defineConfig } from '@adonisjs/session';
const opt1 = { store: 'memory' };
const opt2 = opt1;
const opt3 = opt2;
const opt4 = opt3;
const opt5 = opt4;
defineConfig(opt5);
defineConfig({ set store(_v: string) {}, store: 'memory' });`;
  assert.deepEqual(
    check(source).map(({ line }) => line),
    [2, 8],
  );
});
