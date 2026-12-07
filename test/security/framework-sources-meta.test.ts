// Request data of SvelteKit server modules, Nuxt server routes with auto-imported h3 helpers and
// AdonisJS controllers reaches SQL text; the same code outside those file conventions does not.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { sourceFileNamed } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';
import type { LocatedFinding } from '../types/security.js';
import { analyzeFile } from '../../lib/security/analyze.js';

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
