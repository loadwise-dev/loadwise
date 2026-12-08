import { test } from 'node:test';
import assert from 'node:assert/strict';
import { defaultFindingsOf, findingsOf } from './exposure-helpers.js';

const ruleId = 'cors-credentials-any-origin';
const reported = (source: string) => defaultFindingsOf(ruleId, source).length;

test('hono/cors with an origin callback that echoes the request origin and credentials is reported', () => {
  const header = "import { cors } from 'hono/cors';\ndeclare const app: any; declare const allowed: string[];\n";
  for (const origin of [
    '(origin) => origin',
    '(origin, c) => { return origin; }',
    'function (origin) { return origin; }',
  ])
    assert.equal(reported(`${header}app.use(cors({ origin: ${origin}, credentials: true }));`), 1, origin);
  for (const line of [
    "app.use(cors({ origin: '*', credentials: true }));",
    'app.use(cors({ origin: (origin) => origin }));',
    'app.use(cors({ origin: (origin) => (allowed.includes(origin) ? origin : null), credentials: true }));',
    "app.use(cors({ origin: 'https://app.example.com', credentials: true }));",
  ])
    assert.equal(reported(header + line), 0, line);
});

test('h3 handleCors and appendCorsHeaders with an always-true origin and credentials are reported', () => {
  const header =
    "import { handleCors, appendCorsHeaders } from 'h3';\ndeclare const event: any; declare const allowed: string[];\n";
  assert.equal(reported(`${header}handleCors(event, { origin: () => true, credentials: true });`), 1);
  assert.equal(
    reported(`${header}appendCorsHeaders(event, { origin: (origin) => { return true; }, credentials: true });`),
    1,
  );
  for (const line of [
    "handleCors(event, { origin: '*', credentials: true });",
    'handleCors(event, { origin: () => true });',
    'handleCors(event, { origin: (origin) => allowed.includes(origin), credentials: true });',
  ])
    assert.equal(reported(header + line), 0, line);
});

test('h3 origin regexes are checked for anchoring', () => {
  const source =
    "import { handleCors } from 'h3';\ndeclare const event: any;\nhandleCors(event, { origin: [/example\\.com/], credentials: true });";
  assert.equal(defaultFindingsOf('cors-origin-regex-unanchored', source).length, 1);
  const anchored = source.replace('/example\\.com/', '/^https:\\/\\/app\\.example\\.com$/');
  assert.equal(findingsOf('cors-origin-regex-unanchored', anchored).length, 0);
});

test('@adonisjs/cors defineConfig with an any-origin value is reported, credentials defaulting to true', () => {
  const header = "import { defineConfig } from '@adonisjs/cors';\ndeclare const app: { inDev: boolean };\n";
  for (const options of [
    '{ origin: true, credentials: true }',
    "{ origin: '*' }",
    '{ enabled: true, origin: () => true }',
    '{ origin: (origin) => origin }',
  ])
    assert.equal(reported(`${header}export default defineConfig(${options});`), 1, options);
  for (const options of [
    '{ origin: true, credentials: false }',
    '{ enabled: false, origin: true }',
    "{ origin: ['https://app.example.com'] }",
    '{ origin: app.inDev ? true : [] }',
  ])
    assert.equal(reported(`${header}export default defineConfig(${options});`), 0, options);
});

test('a Response that echoes the request origin with credentials is reported', () => {
  const headers =
    "{ 'Access-Control-Allow-Origin': request.headers.get('origin') ?? '', 'Access-Control-Allow-Credentials': 'true' }";
  const sources = [
    `export function GET(request: Request) {\n  return new Response('ok', { headers: ${headers} });\n}`,
    `export function GET(request: Request) {\n  return Response.json({ ok: true }, { headers: ${headers} });\n}`,
  ];
  for (const source of sources) assert.equal(reported(source), 1, source);
});

test('a Response with a listed origin, no credentials or an allowlist check is clean', () => {
  const respond = (headers: string, guard = '') =>
    `declare const allowed: string[];\nexport function GET(request: Request) {\n  const origin = request.headers.get('origin') ?? '';\n${guard}  return new Response('ok', { headers: ${headers} });\n}`;
  const credentials = "'Access-Control-Allow-Credentials': 'true'";
  for (const source of [
    respond(`{ 'Access-Control-Allow-Origin': 'https://app.example.com', ${credentials} }`),
    respond("{ 'Access-Control-Allow-Origin': origin }"),
    respond(
      `{ 'Access-Control-Allow-Origin': origin, ${credentials} }`,
      '  if (!allowed.includes(origin)) return new Response(null, { status: 403 });\n',
    ),
  ])
    assert.equal(reported(source), 0, source);
  assert.equal(reported(respond(`{ 'Access-Control-Allow-Origin': origin, ${credentials} }`)), 1);
});

test('options or headers with a spread that may override them are clean', () => {
  const adonis = "import { defineConfig } from '@adonisjs/cors';\n";
  for (const options of [
    '{ origin: true, credentials: true, ...{ credentials: false } }',
    '{ origin: true, credentials: true, ...{ enabled: false } }',
  ])
    assert.equal(reported(`${adonis}export default defineConfig(${options});`), 0, options);
  const source = [
    'export function GET(request: Request) {',
    "  return new Response('ok', { headers: { 'Access-Control-Allow-Origin': request.headers.get('origin') ?? '', 'Access-Control-Allow-Credentials': 'true', ...{ 'Access-Control-Allow-Origin': 'https://app.example.com' } } });",
    '}',
  ].join('\n');
  assert.equal(reported(source), 0);
});

test('a Response origin that only compares the header, or is guarded where it is sent, is clean', () => {
  const compared = [
    'export function GET(request: Request) {',
    "  const origin = request.headers.get('origin') === 'https://app.example.com' ? 'https://app.example.com' : '';",
    "  return new Response('ok', { headers: { 'Access-Control-Allow-Origin': origin, 'Access-Control-Allow-Credentials': 'true' } });",
    '}',
  ].join('\n');
  assert.equal(reported(compared), 0);
  const guardedLater = (guard: string) =>
    [
      'declare const allowed: string[];',
      'export function GET(request: Request) {',
      "  const origin = request.headers.get('origin') ?? '';",
      "  const headers = { 'Access-Control-Allow-Origin': origin, 'Access-Control-Allow-Credentials': 'true' };",
      guard,
      '  return Response.json({ ok: true }, { headers });',
      '}',
    ].join('\n');
  assert.equal(
    reported(guardedLater('  if (!allowed.includes(origin)) return new Response(null, { status: 403 });')),
    0,
  );
  assert.equal(reported(guardedLater('')), 1);
});

test('an allowlist check on a local copy of the origin covers a header that reads it again', () => {
  const source = (guard: string) =>
    [
      'declare const allowed: string[];',
      'export function GET(request: Request) {',
      "  const origin = request.headers.get('origin') ?? '';",
      guard,
      "  return new Response('ok', { headers: { 'Access-Control-Allow-Origin': request.headers.get('origin') ?? '', 'Access-Control-Allow-Credentials': 'true' } });",
      '}',
    ].join('\n');
  assert.equal(reported(source('  if (!allowed.includes(origin)) return new Response(null, { status: 403 });')), 0);
  assert.equal(reported(source('')), 1);
});

test('the request origin held through a chain of local consts is still an echo', () => {
  const source = [
    'export function GET(request: Request) {',
    "  const requestOrigin = request.headers.get('origin');",
    '  const origin = requestOrigin;',
    "  return new Response('ok', { headers: { 'Access-Control-Allow-Origin': origin, 'Access-Control-Allow-Credentials': 'true' } });",
    '}',
  ].join('\n');
  assert.equal(reported(source), 1);
});
