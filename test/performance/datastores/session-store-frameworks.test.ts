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
