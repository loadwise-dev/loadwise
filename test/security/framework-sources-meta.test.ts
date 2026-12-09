// Request data of SvelteKit server modules, Nuxt server routes with auto-imported h3 helpers and
// AdonisJS controllers reaches SQL text; the same code outside those file conventions does not.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { sinkArgument, sourceFileNamed } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import type { ProgramAdapter, SinkKind } from '../../lib/shared/types.js';
import type { LocatedFinding } from '../types/security.js';
import { analyzeFile } from '../../lib/security/analyze.js';
import { createTaint } from '../../lib/security/taint/index.js';

const RULE_ID = 'prisma-raw-unsafe-dynamic';
const prelude = 'declare const prisma: any;\n';
const preludeLines = prelude.split('\n').length - 1;

function findingsIn(fileName: string, body: string, files: Record<string, string>) {
  return withProgram('', { ...files, [fileName]: prelude + body }, (program: ProgramAdapter) =>
    analyzeFile(program, sourceFileNamed(program, fileName)),
  );
}

// Lines (relative to `body`) of default findings of the rule in a file called `fileName`.
function taintedLines(fileName: string, body: string, files: Record<string, string> = {}) {
  return findingsIn(fileName, body, files)
    .filter((finding: LocatedFinding) => finding.ruleId === RULE_ID && !finding.contextualReason)
    .map((finding: LocatedFinding) => finding.line - preludeLines);
}

// Lines of every mass-assignment finding, contextual ones included: a direct write of request data
// is reported as contextual.
function massAssignmentLines(fileName: string, body: string) {
  return findingsIn(fileName, body, {})
    .filter((finding: LocatedFinding) => finding.ruleId === 'mass-assignment')
    .map((finding: LocatedFinding) => finding.line - preludeLines);
}

// The source label of the argument of the first `sink(...)` call, traced for one sink kind.
function tracedLabel(fileName: string, body: string, sinkKind: SinkKind) {
  const source = 'declare function sink(value: unknown): void;\n' + body;
  return withProgram('', { [fileName]: source }, (program: ProgramAdapter) =>
    createTaint(program).trace(sinkArgument(sourceFileNamed(program, fileName)), sinkKind),
  )?.label;
}

function ruleLines(ruleId: string, fileName: string, body: string) {
  return findingsIn(fileName, body, {})
    .filter((finding: LocatedFinding) => finding.ruleId === ruleId)
    .map((finding: LocatedFinding) => finding.line - preludeLines);
}

test('untyped SvelteKit endpoint handlers in +server files read the request event', () => {
  const body = [
    "export const GET = async ({ url }: any) => prisma.$queryRawUnsafe(`SELECT ${url.searchParams.get('a')}`);",
    'export async function POST({ request }: any) {',
    '  const payload = await request.json();',
    '  return prisma.$queryRawUnsafe(`SELECT ${payload.b}`);',
    '}',
    'export function fallback(event: any) { return prisma.$queryRawUnsafe(`SELECT ${event.params.c}`); }',
    'export function load({ params }: any) { return prisma.$queryRawUnsafe(`SELECT ${params.d}`); }',
    'function helper({ url }: any) { return prisma.$queryRawUnsafe(`SELECT ${url.searchParams.get("e")}`); }',
    'export const other = helper;',
  ].join('\n');
  assert.deepEqual(taintedLines('src/routes/api/items/+server.ts', body), [1, 4, 6]);
  assert.deepEqual(taintedLines('src/lib/items.ts', body), []);
});

test('SvelteKit server load functions and form actions read the request event, universal loads do not', () => {
  const body = [
    'export async function load({ params, url }: any) {',
    "  return prisma.$queryRawUnsafe(`SELECT ${params.id} ${url.searchParams.get('sort')}`);",
    '}',
    'export const actions = {',
    '  default: async ({ request }: any) => {',
    '    const form = await request.json();',
    '    return prisma.$queryRawUnsafe(`SELECT ${form.name}`);',
    '  },',
    "  async rename(event: any) { return prisma.$queryRawUnsafe(`SELECT ${event.url.searchParams.get('to')}`); },",
    '} satisfies Record<string, unknown>;',
    'const handlers = { default: async ({ request }: any) => prisma.$queryRawUnsafe(await request.text()) };',
    'export { handlers };',
  ].join('\n');
  assert.deepEqual(taintedLines('src/routes/items/+page.server.ts', body), [2, 7, 9]);
  assert.deepEqual(taintedLines('src/routes/+layout.server.ts', body), [2]);
  assert.deepEqual(taintedLines('src/routes/items/+page.ts', body), []);
});

test('auto-imported h3 helpers inside Nuxt server event handlers are request data', () => {
  const body = [
    'export default defineEventHandler(async (event) => {',
    '  const query = getQuery(event);',
    '  await prisma.$queryRawUnsafe(`SELECT ${query.a}`);',
    "  await prisma.$queryRawUnsafe(`SELECT ${getRouterParam(event, 'id')}`);",
    '  const payload = await readBody(event);',
    '  await prisma.$queryRawUnsafe(`SELECT ${payload.c}`);',
    "  await prisma.$queryRawUnsafe(`SELECT ${getHeader(event, 'x-d')}`);",
    '});',
    'export function outside(event: unknown) { return prisma.$queryRawUnsafe(`SELECT ${getQuery(event).e}`); }',
  ].join('\n');
  assert.deepEqual(taintedLines('server/api/items/[id].get.ts', body), [3, 4, 6, 7]);
  assert.deepEqual(taintedLines('server/routes/items.ts', body), [3, 4, 6, 7]);
  assert.deepEqual(taintedLines('server/utils/items.ts', body), []);
  assert.deepEqual(taintedLines('src/handlers/items.ts', body), []);
});

test('Nuxt auto-import recognition stays quiet for project-declared or foreign-imported helpers', () => {
  const local = [
    'function getQuery(event: unknown) { return { a: String(event) }; }',
    'export default defineEventHandler((event) => prisma.$queryRawUnsafe(`SELECT ${getQuery(event).a}`));',
  ].join('\n');
  assert.deepEqual(taintedLines('server/api/items.ts', local), []);
  const foreign = [
    "import { getQuery } from '../utils/query';",
    'export default defineEventHandler((event) => prisma.$queryRawUnsafe(`SELECT ${getQuery(event).a}`));',
  ].join('\n');
  assert.deepEqual(taintedLines('server/api/items.ts', foreign), []);
  const wrapper = [
    "import { defineEventHandler } from '../utils/handler';",
    'export default defineEventHandler((event) => prisma.$queryRawUnsafe(`SELECT ${getQuery(event).a}`));',
  ].join('\n');
  assert.deepEqual(taintedLines('server/api/items.ts', wrapper), []);
  const nuxtImports = [
    "import { getQuery, defineEventHandler } from '#imports';",
    'export default defineEventHandler((event) => prisma.$queryRawUnsafe(`SELECT ${getQuery(event).a}`));',
  ].join('\n');
  assert.deepEqual(taintedLines('server/api/items.ts', nuxtImports), [2]);
  // Nuxt's generated types declare the auto-imports as globals; those declarations are not the project's.
  const generated = {
    '.nuxt/types/imports.d.ts':
      'declare global { const getQuery: (event: unknown) => any; const defineEventHandler: <T>(handler: T) => T; }\nexport {};',
  };
  const autoImported =
    'export default defineEventHandler((event) => prisma.$queryRawUnsafe(`SELECT ${getQuery(event).a}`));';
  assert.deepEqual(taintedLines('server/api/items.ts', autoImported, generated), [1]);
  // A project's own ambient declaration of the name is not h3's helper.
  const ambient = { 'types/globals.d.ts': 'declare global { const getQuery: (event: unknown) => any; }\nexport {};' };
  assert.deepEqual(taintedLines('server/api/items.ts', autoImported, ambient), []);
  const aliased = [
    "import { defineEventHandler as handle } from 'h3';",
    'export default handle((event) => prisma.$queryRawUnsafe(`SELECT ${getQuery(event).a}`));',
  ].join('\n');
  assert.deepEqual(taintedLines('server/api/items.ts', aliased), [2]);
});

test('an AdonisJS HttpContext parameter reads request methods and route params', () => {
  const body = [
    "import type { HttpContext } from '@adonisjs/core/http';",
    "import type { HttpContext as Other } from './context';",
    'export default class ItemsController {',
    '  async index({ request, params }: HttpContext) {',
    "    await prisma.$queryRawUnsafe(`SELECT ${request.input('a')}`);",
    '    await prisma.$queryRawUnsafe(`SELECT ${request.qs().b}`);',
    '    await prisma.$queryRawUnsafe(`SELECT ${request.all().c}`);',
    '    await prisma.$queryRawUnsafe(`SELECT ${params.id}`);',
    "    await prisma.$queryRawUnsafe(`SELECT ${request.header('x-e')}`);",
    '    await prisma.$queryRawUnsafe(`SELECT ${request.ip()}`);',
    '  }',
    "  async show(ctx: Other) { await prisma.$queryRawUnsafe(`SELECT ${ctx.request.input('f')}`); }",
    '}',
  ].join('\n');
  assert.deepEqual(taintedLines('start/routes.ts', body), [5, 6, 7, 8, 9]);
});

test('an untyped AdonisJS controller action reads request data only under app/controllers', () => {
  const body = [
    'export default class ItemsController {',
    '  async store({ request, response }: any) {',
    "    await prisma.$queryRawUnsafe(`SELECT ${request.only(['a']).a}`);",
    '    return response;',
    '  }',
    '  async show({ params }) { await prisma.$queryRawUnsafe(`SELECT ${params.id}`); }',
    "  async plain(request: any) { await prisma.$queryRawUnsafe(`SELECT ${request.input('b')}`); }",
    '}',
  ].join('\n');
  assert.deepEqual(taintedLines('app/controllers/items_controller.ts', body), [3, 6]);
  assert.deepEqual(taintedLines('app/services/items_service.ts', body), []);
});

test('private, protected and static helpers of an AdonisJS controller are not actions', () => {
  const body = [
    'export default class ItemsController {',
    '  async index({ params }: any) { await prisma.$queryRawUnsafe(`SELECT ${params.a}`); }',
    '  async #run({ params }: any) { await prisma.$queryRawUnsafe(`SELECT ${params.b}`); }',
    '  private async load({ params }: any) { await prisma.$queryRawUnsafe(`SELECT ${params.c}`); }',
    '  protected async find({ request }: any) { await prisma.$queryRawUnsafe(`SELECT ${request.input("d")}`); }',
    '  static async build({ params }: any) { await prisma.$queryRawUnsafe(`SELECT ${params.e}`); }',
    '}',
  ].join('\n');
  assert.deepEqual(taintedLines('app/controllers/items_controller.ts', body), [2]);
});

test('an AdonisJS request.only allowlist is not a whole-body write, request.all is', () => {
  const body = [
    'export default class ItemsController {',
    "  async store({ request }: any) { await prisma.user.create({ data: request.only(['name']) }); }",
    '  async update({ request }: any) { await prisma.user.create({ data: request.all() }); }',
    '}',
  ].join('\n');
  assert.deepEqual(massAssignmentLines('app/controllers/items_controller.ts', body), [3]);
});

test('a universal SvelteKit load is request data only for URL and redirect sinks', () => {
  const load = "export async function load({ url }: any) { sink(url.searchParams.get('next')); }";
  for (const fileName of ['src/routes/items/+page.ts', 'src/routes/+layout.js']) {
    assert.equal(tracedLabel(fileName, load, 'url'), "url.searchParams.get('next')");
    assert.equal(tracedLabel(fileName, load, 'redirect'), "url.searchParams.get('next')");
    assert.equal(tracedLabel(fileName, load, 'sql'), undefined);
    assert.equal(tracedLabel(fileName, load, 'path'), undefined);
  }
  assert.equal(tracedLabel('src/lib/items.ts', load, 'url'), undefined);
  const helper = 'export function helper({ params }: any) { sink(params.id); }';
  assert.equal(tracedLabel('src/routes/items/+page.ts', helper, 'url'), undefined);
  const listed = 'const read = ({ params }: any) => sink(params.id);\nexport { read as load };';
  assert.equal(tracedLabel('src/routes/items/+page.ts', listed, 'redirect'), 'params.id');
  const fetched = 'export async function load({ params }: any) { return fetch(`https://${params.host}/api`); }';
  assert.deepEqual(ruleLines('ssrf-request-url', 'src/routes/items/+page.ts', fetched), [1]);
  assert.deepEqual(ruleLines('ssrf-request-url', 'src/lib/items.ts', fetched), []);
});

test('SvelteKit url.href is request data, url.origin and url.host are not', () => {
  const read = (field: string) => `export function GET({ url }: any) { sink(url.${field}); }`;
  assert.equal(tracedLabel('src/routes/api/+server.ts', read('href'), 'url'), 'url.href');
  assert.equal(tracedLabel('src/routes/api/+server.ts', read('origin'), 'url'), undefined);
  assert.equal(tracedLabel('src/routes/api/+server.ts', read('host'), 'url'), undefined);
  const universal = 'export function load({ url }: any) { sink(url.origin); }';
  assert.equal(tracedLabel('src/routes/+page.ts', universal, 'redirect'), undefined);
});

test('SvelteKit handlers exported through an export list or named in actions are request data', () => {
  const endpoints = [
    "async function handle({ url }: any) { return prisma.$queryRawUnsafe(`SELECT ${url.searchParams.get('a')}`); }",
    'function read({ params }: any) { return prisma.$queryRawUnsafe(`SELECT ${params.b}`); }',
    'function helper({ params }: any) { return prisma.$queryRawUnsafe(`SELECT ${params.c}`); }',
    'export { handle as GET, read as fallback, helper };',
  ].join('\n');
  assert.deepEqual(taintedLines('src/routes/api/+server.ts', endpoints), [1, 2]);
  assert.deepEqual(taintedLines('src/lib/api.ts', endpoints), []);
  const actions = [
    'const save = async ({ request }: any) => prisma.$queryRawUnsafe(await request.text());',
    'async function rename(event: any) { return prisma.$queryRawUnsafe(`SELECT ${event.params.id}`); }',
    'function unrelated(event: any) { return prisma.$queryRawUnsafe(`SELECT ${event.params.x}`); }',
    'export const actions = { default: save, rename };',
    'export const others = { unrelated };',
  ].join('\n');
  assert.deepEqual(taintedLines('src/routes/items/+page.server.ts', actions), [1, 2]);
  assert.deepEqual(taintedLines('src/routes/items/+layout.server.ts', actions), []);
  const listed = [
    'const save = async ({ request }: any) => prisma.$queryRawUnsafe(await request.text());',
    'const handlers = { default: save };',
    'export { handlers as actions };',
  ].join('\n');
  assert.deepEqual(taintedLines('src/routes/items/+page.server.ts', listed), [1]);
});

test('SvelteKit ignores type-only handler exports', () => {
  const endpoint = 'function handle({ params }: any) { sink(params.id); }';
  assert.equal(tracedLabel('src/routes/+server.ts', endpoint + '\nexport { type handle as GET };', 'url'), undefined);
});

test('named SvelteKit actions and Nuxt handlers allow TypeScript registration wrappers', () => {
  const action = [
    'function save({ params }: any) { sink(params.id); }',
    'export const actions = { default: (save! satisfies typeof save) };',
  ].join('\n');
  assert.equal(tracedLabel('src/routes/+page.server.ts', action, 'url'), 'params.id');
  const handler = [
    'function read(event: unknown) { sink(getQuery(event).id); }',
    'export default defineEventHandler((read! satisfies typeof read));',
  ].join('\n');
  assert.equal(tracedLabel('server/api/items.ts', handler, 'url'), 'getQuery(event).id');
});

test('a Nuxt event handler declared apart and passed by name reads auto-imported h3 helpers', () => {
  const body = [
    'const handler = async (event: any) => prisma.$queryRawUnsafe(`SELECT ${getQuery(event).a}`);',
    'async function other(event: any) { return prisma.$queryRawUnsafe(`SELECT ${getQuery(event).b}`); }',
    'function plain(event: any) { return prisma.$queryRawUnsafe(`SELECT ${getQuery(event).c}`); }',
    'export default defineEventHandler(handler);',
    'export const second = eventHandler(other);',
    'export const third = wrap(plain);',
  ].join('\n');
  assert.deepEqual(taintedLines('server/api/items.ts', body), [1, 2]);
  assert.deepEqual(taintedLines('server/utils/items.ts', body), []);
});

test('h3 helpers called through a namespace import, and getRequestURL, are request data', () => {
  const body = [
    "import * as h3 from 'h3';",
    "import * as local from './query';",
    'export function read(event: any) { return prisma.$queryRawUnsafe(`SELECT ${h3.getQuery(event).a}`); }',
    'export function mine(event: any) { return prisma.$queryRawUnsafe(`SELECT ${local.getQuery(event).b}`); }',
    'export function path(event: any) { return prisma.$queryRawUnsafe(`SELECT ${h3.getRequestURL(event).pathname}`); }',
    'export function host(event: any) { return prisma.$queryRawUnsafe(`SELECT ${h3.getRequestURL(event).host}`); }',
  ].join('\n');
  assert.deepEqual(taintedLines('src/handlers/items.ts', body), [3, 5]);
  const redirect = [
    "import { getRequestURL } from 'h3';",
    "export function go(event: any) { sink(getRequestURL(event).searchParams.get('next')); }",
  ].join('\n');
  assert.equal(tracedLabel('server/api/go.ts', redirect, 'redirect'), "getRequestURL(event).searchParams.get('next')");
  const origin =
    "import { getRequestURL } from 'h3';\nexport function go(event: any) { sink(getRequestURL(event).origin); }";
  assert.equal(tracedLabel('server/api/go.ts', origin, 'redirect'), undefined);
});

test('h3 URL targets trace whole URL values for navigation sinks', () => {
  const fileName = 'server/api/preview.ts';
  const direct = [
    "import { getRequestURL } from 'h3';",
    'export function preview(event: unknown) { sink(getRequestURL(event)); }',
  ].join('\n');
  const aliased = [
    "import { getRequestURL as requestURL } from 'h3';",
    'export function preview(event: unknown) { const target = requestURL(event); sink(target); }',
  ].join('\n');
  for (const sinkKind of ['url', 'redirect'] as const) {
    assert.equal(tracedLabel(fileName, direct, sinkKind), 'getRequestURL(event)');
    assert.equal(tracedLabel(fileName, aliased, sinkKind), 'requestURL(event)');
  }
});

test('a complete fixed h3 destination reassignment must reach the sink', () => {
  const fileName = 'server/api/preview.ts';
  const labelFor = (statements: string, sinkKind: SinkKind) =>
    tracedLabel(
      fileName,
      "import { getRequestURL } from 'h3';\n" +
        `export function preview(event: unknown, next: string, enabled: boolean) {
          const target = getRequestURL(event);
          ${statements}
          sink(target);
        }`,
      sinkKind,
    );
  const rewrite = "target.href = 'https://example.test/preview';";
  const captured = [
    "import { getRequestURL } from 'h3';",
    'export function preview(event: unknown, next: string) {',
    '  const target = getRequestURL(event);',
    "  target.href = 'https://example.test/preview';",
    '  rewrite();',
    '  sink(target);',
    '  function rewrite() { target.href = next; }',
    '}',
  ].join('\n');
  assert.equal(tracedLabel(fileName, captured, 'redirect'), 'getRequestURL(event)');
  for (const kind of ['url', 'redirect'] as const) {
    assert.equal(labelFor(rewrite, kind), undefined);
    assert.equal(labelFor("target['href'] = 'https://example.test/preview';", kind), undefined);
    assert.equal(labelFor("target.host = 'example.test';", kind), 'getRequestURL(event)');
    assert.equal(labelFor(`if (enabled) { ${rewrite} }`, kind), 'getRequestURL(event)');
    assert.equal(labelFor(`${rewrite} target.href = next;`, kind), 'getRequestURL(event)');
    assert.equal(labelFor(`${rewrite} mutate(target);`, kind), 'getRequestURL(event)');
    assert.equal(labelFor("target.href = 'https://';", kind), 'getRequestURL(event)');
  }
});

test('HTTP clients and redirects report only the still request-derived h3 destination', () => {
  const body = [
    "import { getRequestURL, sendRedirect } from 'h3';",
    'export function fixedFetch(event: unknown) {',
    '  const target = getRequestURL(event);',
    "  target.href = 'https://example.test/preview';",
    '  return fetch(target);',
    '}',
    'export function fixedRedirect(event: unknown) {',
    '  const target = getRequestURL(event);',
    "  target.href = 'https://example.test/preview';",
    '  return sendRedirect(event, target);',
    '}',
    'export function partialFetch(event: unknown) {',
    '  const target = getRequestURL(event);',
    "  target.host = 'example.test';",
    '  return fetch(target);',
    '}',
    'export function partialRedirect(event: unknown) {',
    '  const target = getRequestURL(event);',
    "  target.host = 'example.test';",
    '  return sendRedirect(event, target);',
    '}',
  ].join('\n');
  const fileName = 'server/api/preview.ts';
  assert.deepEqual(ruleLines('ssrf-request-url', fileName, body), [15]);
  assert.deepEqual(ruleLines('open-redirect', fileName, body), [20]);
});

test('the h3 URL object model preserves field-specific and sink-specific limits', () => {
  const fileName = 'server/api/preview.ts';
  const labelFor = (value: string, sinkKind: SinkKind) =>
    tracedLabel(
      fileName,
      "import { getRequestURL } from 'h3';\n" +
        `export function preview(event: unknown) { const target = getRequestURL(event); sink(${value}); }`,
      sinkKind,
    );
  assert.equal(labelFor('target', 'sql'), undefined);
  assert.equal(labelFor('target', 'path'), undefined);
  assert.equal(labelFor('target.host', 'url'), undefined);
  assert.equal(labelFor("target['origin']", 'redirect'), undefined);
  assert.equal(labelFor('target.searchParams', 'url'), undefined);
  assert.equal(labelFor('target.pathname', 'sql'), 'target.pathname');
  const unrelated = "function getRequestURL() { return new URL('https://example.test/'); }\nsink(getRequestURL());";
  assert.equal(tracedLabel(fileName, unrelated, 'url'), undefined);
});
