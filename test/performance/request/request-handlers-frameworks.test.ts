// Handler shapes of Next.js, Hono, Fastify, tRPC, Koa, SvelteKit, Remix, Nuxt and AdonisJS: a list
// query returned from a recognised handler is reported by `unbounded-list-query`, the same query in
// an ordinary function is not. The request inputs of those handlers feed
// `request-number-unvalidated` and `whole-payload-in-memory`.
import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { withProgram } from '../helpers.js';
import type { Finding, ProgramAdapter } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';
import { lineOf } from '../../types/finding-fix.js';
import { sourceFileAt } from '../../types/schema-lookups.js';
import { requireNativeSourceFile } from '../../types/native-program.js';
import { requireNative } from '../../../lib/performance/engine/native-runtime.js';
import { selectNativeSyntax } from '../../../lib/performance/engine/compiler.js';
import { adaptProgram } from '../../../lib/performance/engine/native-checker.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import nativeSyntax from '../../../lib/performance/engine/native-syntax.js';
import { packagePath } from '../../../lib/shared/package-root.js';

const RULE_ID = 'unbounded-list-query';
const useNative = process.env.PERF_CHECK_TEST_NATIVE === '1';
const virtualRoot = packagePath('test/performance/virtual-project');
const prismaStub = {
  'node_modules/@prisma/client/index.d.ts': "export * from '.prisma/client';",
  'node_modules/.prisma/client/index.d.ts': `export interface UserDelegate {
      findMany(args?: object): Promise<{ id: number }[]>;
    }
    export declare class PrismaClient { user: UserDelegate }`,
};
const prelude = `import type { PrismaClient } from '@prisma/client';
declare const prisma: PrismaClient;
`;
const preludeLines = prelude.split('\n').length - 1;

function lintNative(fileName: string, source: string, files: FileMap) {
  const { API, ModuleKind, ModuleResolutionKind } = requireNative('typescript/sync');
  const { ScriptTarget } = requireNative('typescript/ast');
  const { createFileSystemWithLib } = requireNative('typescript/fs');
  selectNativeSyntax(nativeSyntax);
  const entries = Object.entries({ [fileName]: source, ...files }).map(([name, contents]) => [
    path.join(virtualRoot, name),
    contents,
  ]);
  const rootFiles = entries
    .filter(([name]) => !name.includes(path.sep + 'node_modules' + path.sep) && /\.[cm]?[jt]sx?$/.test(name))
    .map(([name]) => name);
  const api = new API();
  try {
    const snapshot = api.createSnapshot({
      fileSystem: createFileSystemWithLib(entries),
      createPrograms: [
        {
          rootFiles,
          compilerOptions: {
            target: ScriptTarget.ES2022,
            module: ModuleKind.NodeNext,
            moduleResolution: ModuleResolutionKind.NodeNext,
            strict: true,
            allowJs: true,
            skipLibCheck: true,
            types: [],
            lib: ['es2022'],
          },
        },
      ],
    });
    try {
      const program = snapshot.operation.createdPrograms[0];
      try {
        const adapted = adaptProgram(program, { strict: true });
        return analyzeFile(adapted, requireNativeSourceFile(program, path.join(virtualRoot, fileName)));
      } finally {
        program.dispose();
      }
    } finally {
      snapshot.dispose();
    }
  } finally {
    api.close();
  }
}

function lintTypeScript(fileName: string, source: string, files: FileMap) {
  return withProgram('', { [fileName]: source, ...files }, (program: ProgramAdapter) => {
    return analyzeFile(program, sourceFileAt(program, path.join(virtualRoot, fileName)));
  });
}

// Lines (relative to `body`) of `ruleId` findings, unbounded list queries by default, in a file
// called `fileName`.
function reportedLines(fileName: string, body: string, extraFiles: FileMap = {}, directive = '', ruleId = RULE_ID) {
  const files = { ...prismaStub, ...extraFiles };
  const source = directive + prelude + body;
  const offset = preludeLines + directive.split('\n').length - 1;
  const findings = useNative ? lintNative(fileName, source, files) : lintTypeScript(fileName, source, files);
  return findings
    .filter((finding: Finding) => finding.ruleId === ruleId)
    .map((finding: Finding) => lineOf(finding) - offset);
}

const honoStub = {
  'node_modules/hono/index.d.ts': 'export declare class Hono { get(path: string, ...handlers: unknown[]): this }',
};
const fastifyStub = {
  'node_modules/fastify/index.d.ts': 'declare const fastify: () => unknown; export default fastify;',
};

test('Next App Router handlers are recognised in route files whatever the parameter names', () => {
  const body = [
    'export async function GET(incoming: Request, { params }: { params: { id: string } }) {',
    '  return Response.json(await prisma.user.findMany());',
    '}',
    'export const POST = async (input: Request) => Response.json(await prisma.user.findMany());',
    'export const HEAD = async function (input: Request) { return prisma.user.findMany(); };',
    'async function helper() { return prisma.user.findMany(); }',
    'export const LIMIT = async () => prisma.user.findMany();',
  ].join('\n');
  assert.deepEqual(reportedLines('app/api/users/route.ts', body), [2, 4, 5]);
  assert.deepEqual(reportedLines('src/lib/users.ts', body), []);
});

test('Next Pages API default exports are handlers whatever the parameter names', () => {
  const direct =
    'export default async function (incoming: any, response: any) { response.json(await prisma.user.findMany()); }';
  const named = [
    'async function list(a: any, response: any) { response.json(await prisma.user.findMany()); }',
    'export default list;',
  ].join('\n');
  assert.deepEqual(reportedLines('pages/api/users.ts', direct), [1]);
  assert.deepEqual(reportedLines('pages/api/users.ts', named), [1]);
  assert.deepEqual(reportedLines('lib/users.ts', direct), []);
});

test('server actions are the exported async functions of a use-server file or functions with the directive', () => {
  const fileLevel = [
    'export async function listUsers() { return prisma.user.findMany(); }',
    'export const listAgain = async () => prisma.user.findMany();',
    'async function internal() { return prisma.user.findMany(); }',
  ].join('\n');
  assert.deepEqual(reportedLines('actions.ts', fileLevel, {}, "'use server';\n"), [1, 2]);
  const functionLevel = [
    'export function Page() {',
    '  async function load() {',
    "    'use server';",
    '    return prisma.user.findMany();',
    '  }',
    '  return load;',
    '}',
  ].join('\n');
  assert.deepEqual(reportedLines('page.ts', functionLevel), [4]);
  const plain = 'export async function listUsers() { return prisma.user.findMany(); }';
  assert.deepEqual(reportedLines('actions.ts', plain), []);
});

test('Hono callbacks are handlers when they use the context, found by import or by the c.req shape', () => {
  const body = [
    "import { Hono } from 'hono';",
    "const app = new Hono().basePath('/api');",
    "app.get('/users', async (c) => c.json(await prisma.user.findMany()));",
    "app.post('/users', async (store) => prisma.user.findMany());",
    "app.on('GET', '/all', async (c) => c.json(await prisma.user.findMany()));",
    "const cache = new Map<string, number>(); cache.get('/k');",
  ].join('\n');
  assert.deepEqual(reportedLines('main.ts', body, honoStub), [3, 5]);
  const untyped = [
    'declare const app: any;',
    "app.get('/other', async (ctx: any) => { const query = ctx.req.query('q'); return prisma.user.findMany({ where: { query } }); });",
    "app.get('/helper', async (store: any) => prisma.user.findMany());",
  ].join('\n');
  assert.deepEqual(reportedLines('main.ts', untyped), []);
});

test('Fastify route calls, route options and plugins are handlers', () => {
  const body = [
    "import fastify from 'fastify';",
    'const server: any = fastify();',
    "server.get('/users', async (request: any) => prisma.user.findMany());",
    "server.get('/typed', { schema: {} }, async (incoming: any, reply: any) => reply.send(await prisma.user.findMany()));",
    "server.route({ method: 'GET', url: '/route', handler: async (request: any) => prisma.user.findMany() });",
    "server.route({ method: 'GET', url: '/short', async handler(request: any) { return prisma.user.findMany(); } });",
    "export default async function (fastify: any, opts: object) { fastify.get('/p', async (request: any) => prisma.user.findMany()); }",
    'async function plain() { return prisma.user.findMany(); }',
  ].join('\n');
  assert.deepEqual(reportedLines('main.ts', body, fastifyStub), [3, 4, 5, 6, 7]);
  const unrelated = [
    'declare const cache: any;',
    "cache.get('/users', async (request: any) => prisma.user.findMany());",
  ].join('\n');
  assert.deepEqual(reportedLines('main.ts', unrelated), []);
});

test('tRPC resolvers on procedure builders are handlers', () => {
  const body = [
    'declare const publicProcedure: any, t: any, protectedProcedure: any, client: any, schema: object;',
    'const router = {',
    '  list: publicProcedure.input(schema).query(async ({ input, ctx }: any) => prisma.user.findMany()),',
    '  save: protectedProcedure.input(schema).mutation(async (options: any) => prisma.user.findMany()),',
    '  feed: t.procedure.subscription(async () => prisma.user.findMany()),',
    '  other: client.fetch.query(async () => prisma.user.findMany()),',
    '};',
  ].join('\n');
  assert.deepEqual(reportedLines('main.ts', body), [3, 4, 5]);
});

test('Express handlers keep working next to the new shapes', () => {
  const body = [
    'declare const app: { get(path: string, handler: (req: any, res: any) => void): void };',
    "app.get('/users', async (req, res) => res.json(await prisma.user.findMany()));",
  ].join('\n');
  assert.deepEqual(reportedLines('main.ts', body), [2]);
});

test('Fastify hook options can send a response from an array of callbacks', () => {
  const body = [
    "import fastify from 'fastify';",
    'const server: any = fastify();',
    "server.get('/users', { preHandler: [async (incoming: any, reply: any) => reply.send(await prisma.user.findMany())] }, () => {});",
    "server.addHook('preHandler', async (incoming: any, reply: any) => reply.send(await prisma.user.findMany()));",
    "server.addHook('onReady', async () => { await prisma.user.findMany(); });",
    "server.addHook('onRoute', () => prisma.user.findMany());",
    "server.addHook('onResponse', async () => prisma.user.findMany());",
    "server.addHook('preHandler', async () => { return prisma.user.findMany(); });",
    "server.addHook('preSerialization', async () => prisma.user.findMany());",
    "server.route({ method: 'GET', url: '/r', async onResponse() { return prisma.user.findMany(); }, async handler() { return prisma.user.findMany(); } });",
    "server.addHook('notARequestHook', async (incoming: any, reply: any) => reply.send(await prisma.user.findMany()));",
    'declare const bus: any;',
    "bus.addHook('preSerialization', async (incoming: any) => prisma.user.findMany());",
    "bus.get('/offline', { preSerialization: [async (incoming: any) => prisma.user.findMany()] });",
    'function setupOffline(shadowedServer: any, shadowedFactory: any) {',
    "  shadowedServer.addHook('preSerialization', async (incoming: any) => prisma.user.findMany());",
    '  const queue = shadowedFactory();',
    "  queue.addHook('preSerialization', async (incoming: any) => prisma.user.findMany());",
    '}',
  ].join('\n');
  assert.deepEqual(reportedLines('main.ts', body, fastifyStub), [3, 4, 9, 10]);
  const unrelated = [
    'declare const bus: any;',
    "bus.addHook('preSerialization', async (event: any) => prisma.user.findMany());",
  ].join('\n');
  assert.deepEqual(reportedLines('main.ts', unrelated), []);
});

test('Fastify request hooks recognize a CommonJS instance factory', () => {
  const body = [
    "const createServer = require('fastify');",
    'const server: any = createServer();',
    "server.addHook('preSerialization', async () => prisma.user.findMany());",
  ].join('\n');
  assert.deepEqual(reportedLines('main.ts', body, fastifyStub), [3]);
  const shadowed = [
    "import { fastify as factory } from 'fastify';",
    'const instance: any = factory();',
    'function configure(instance: any) {',
    "  instance.addHook('preSerialization', async () => prisma.user.findMany());",
    '}',
  ].join('\n');
  assert.deepEqual(reportedLines('main.ts', shadowed, fastifyStub), []);
});

test('Fastify request hooks recognize type providers on freshly constructed servers', () => {
  const body = [
    "import fastify from 'fastify';",
    'type Provider = {};',
    'const server: any = fastify().withTypeProvider<Provider>();',
    "server.addHook('preSerialization', async () => prisma.user.findMany());",
    "fastify().withTypeProvider<Provider>().addHook('preSerialization', async () => prisma.user.findMany());",
    'declare const createBus: () => any;',
    'const bus = createBus().withTypeProvider<Provider>();',
    "bus.addHook('preSerialization', async () => prisma.user.findMany());",
    'const base: any = fastify();',
    'base.withTypeProvider = createBus;',
    'const replaced = base.withTypeProvider();',
    "replaced.addHook('preSerialization', async () => prisma.user.findMany());",
    'let mutable: any = fastify().withTypeProvider<Provider>();',
    "mutable.addHook('preSerialization', async () => prisma.user.findMany());",
    'const withArgument: any = fastify().withTypeProvider(createBus);',
    "withArgument.addHook('preSerialization', async () => prisma.user.findMany());",
    'const optional: any = fastify()?.withTypeProvider();',
    "optional.addHook('preSerialization', async () => prisma.user.findMany());",
  ].join('\n');
  assert.deepEqual(reportedLines('main.ts', body, fastifyStub), [4, 5]);
});

test('Nest controllers recognize imported aliases and namespaces and ignore unrelated aliases', () => {
  const body = [
    "import { Get as HttpGet, Body as Input } from '@nestjs/common';",
    "import * as Nest from '@nestjs/common';",
    "import { Get as OtherGet } from './custom';",
    'class Controller {',
    '  @HttpGet() list() { return prisma.user.findMany(); }',
    '  @Nest.Get() listMore() { return prisma.user.findMany(); }',
    '  @Input() plain() { return prisma.user.findMany(); }',
    '  @OtherGet() unrelated() { return prisma.user.findMany(); }',
    '  helper() { return prisma.user.findMany(); }',
    '}',
    'function wrap(HttpGet: () => any) {',
    '  class Local { @HttpGet() helper() { return prisma.user.findMany(); } }',
    '}',
  ].join('\n');
  assert.deepEqual(reportedLines('main.ts', body), [5, 6]);
});

const numberLines = (fileName: string, body: string) =>
  reportedLines(fileName, `declare const items: number[];\n${body}`, {}, '', 'request-number-unvalidated');

test('Koa route callbacks that use the context are handlers, and ctx.body sends the response', () => {
  const body = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    "router.get('/users', async (ctx) => { ctx.body = await prisma.user.findMany(); });",
    'router.use(async (ctx, next) => { ctx.body = { users: await prisma.user.findMany() }; });',
    "router.get('/response', async (ctx) => { ctx.response.body = await prisma.user.findMany(); });",
    'declare const cache: any;',
    "cache.get('/users', async (ctx: any) => { const users = await prisma.user.findMany(); return users; });",
    "router.get('/count', async (ctx) => { ctx.status = 200; return prisma.user.findMany(); });",
    'const named = async (ctx) => { ctx.body = await prisma.user.findMany(); };',
    "router.get('/named', named);",
    "router.register('/registered', ['GET'], async (ctx) => { ctx.body = await prisma.user.findMany(); });",
    "cache.register('/fake', ['GET'], async (ctx) => { ctx.body = await prisma.user.findMany(); });",
    'const unregistered = async (ctx) => { ctx.body = await prisma.user.findMany(); };',
    "function wrapper(unregistered: any) { router.get('/shadowed', unregistered); }",
    "cache.get('/not-koa', async (ctx) => { ctx.body = await prisma.user.findMany(); });",
    'cache.use(async (ctx) => { ctx.body = await prisma.user.findMany(); });',
    "function shadowed(router: any) { router.get('/fake', async (ctx) => { ctx.body = await prisma.user.findMany(); }); }",
    "import Koa from 'koa';",
    'const app = new Koa();',
    'app.use(async (ctx) => { ctx.body = await prisma.user.findMany(); });',
    'let reassignedInForOf = async (ctx: any) => { ctx.body = await prisma.user.findMany(); };',
    'for (reassignedInForOf of [async (ctx: any) => { ctx.body = []; }]) {}',
    "router.get('/reassigned-loop', reassignedInForOf);",
    'let keptMutable = async (ctx: any) => { ctx.body = await prisma.user.findMany(); };',
    "router.get('/kept-mutable', keptMutable);",
    'router.use(async (ctx, proceed) => { ctx.body = await prisma.user.findMany(); await proceed(); });',
    'router.use(async (ctx, proceed, extra) => { ctx.body = await prisma.user.findMany(); await proceed(); });',
    "router.get('/deferred', async (ctx) => { const users = await prisma.user.findMany(); const deferred = () => { ctx.body = users; }; });",
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes.ts', body), [3, 4, 5, 9, 11, 20, 24, 26]);

  const importedRouter = [
    "import type Router from '@koa/router';",
    "import { router as rawRouter } from './router';",
    'const typedRouter: Router = rawRouter;',
    "typedRouter.get('/typed', async (ctx) => { ctx.body = await prisma.user.findMany(); });",
    "(rawRouter as Router).get('/cast', async (ctx) => { ctx.body = await prisma.user.findMany(); });",
    "export function mount(r: Router) { r.get('/param', async (ctx) => { ctx.body = await prisma.user.findMany(); }); }",
    "rawRouter.get('/untyped', async (ctx) => { ctx.body = await prisma.user.findMany(); });",
  ].join('\n');
  assert.deepEqual(reportedLines('src/imported-routes.ts', importedRouter), [4, 5, 6]);
});

test('SvelteKit server modules export handlers, loads and form actions; universal loads are not', () => {
  const endpoint = [
    "import { json } from '@sveltejs/kit';",
    'export const GET = async ({ url }: any) => json(await prisma.user.findMany());',
    'export async function POST() { return json(await prisma.user.findMany()); }',
    'export async function helper() { return json(await prisma.user.findMany()); }',
    'export async function DELETE() { json(await prisma.user.findMany()); return new Response(); }',
    'const getOptions = async () => json(await prisma.user.findMany());',
    'export { getOptions as OPTIONS };',
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes/users/+server.ts', endpoint), [2, 3, 6]);
  assert.deepEqual(reportedLines('src/lib/users.ts', endpoint), []);
  const defaults = [
    "import { json } from '@sveltejs/kit';",
    'export default async function GET(request: Request) { return json(await prisma.user.findMany()); }',
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes/users/+server.ts', defaults), []);
  const defaultLoad = 'export default async function load() { return { users: await prisma.user.findMany() }; }';
  assert.deepEqual(reportedLines('src/routes/users/+page.server.ts', defaultLoad), []);

  const page = [
    'export const load = (async () => ({ users: await prisma.user.findMany() })) satisfies (() => unknown);',
    'export const actions = { async list() { return { users: await prisma.user.findMany() }; } };',
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes/users/+page.server.ts', page), [1, 2]);
  assert.deepEqual(reportedLines('src/routes/users/+page.ts', page), []);
  const aliasedActions = [
    'const mutations = { async list() { return { users: await prisma.user.findMany() }; } };',
    'export { mutations as actions };',
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes/users/+page.server.ts', aliasedActions), [1]);
  const referencedActions = [
    'const create = async () => ({ users: await prisma.user.findMany() });',
    'async function update() { return { users: await prisma.user.findMany() }; }',
    'const helper = async () => ({ users: await prisma.user.findMany() });',
    'export const actions = { create, edit: update };',
    'export const other = { helper };',
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes/users/+page.server.ts', referencedActions), [1, 2]);
});

test('framework response options do not carry a query result into the response', () => {
  const responseInit = [
    "import { json } from '@sveltejs/kit';",
    'export async function GET() { return json({ ok: true }, await prisma.user.findMany()); }',
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes/users/+server.ts', responseInit), []);
});

test('Remix and React Router loaders and actions are handlers when the module imports the framework', () => {
  const remix = [
    "import { json } from '@remix-run/node';",
    'export async function loader() { return json(await prisma.user.findMany()); }',
    'export const action = async () => ({ users: await prisma.user.findMany() });',
  ].join('\n');
  assert.deepEqual(reportedLines('app/routes/users.tsx', remix), [2, 3]);
  assert.deepEqual(reportedLines('src/shared/report.tsx', remix), []);
  const defaultLoader = [
    "import { json } from '@remix-run/node';",
    'export default async function loader() { return json(await prisma.user.findMany()); }',
  ].join('\n');
  assert.deepEqual(reportedLines('app/routes/users.tsx', defaultLoader), []);
  const listed = [
    "import { json } from '@remix-run/node';",
    'const fetchEntries = () => json(prisma.user.findMany());',
    'export { fetchEntries as loader };',
  ].join('\n');
  assert.deepEqual(reportedLines('app/routes/users.tsx', listed), [2]);

  const reactRouter = [
    "import type { Route } from './+types/users';",
    'export async function loader() { return { users: await prisma.user.findMany() }; }',
  ].join('\n');
  assert.deepEqual(reportedLines('app/routes/users.tsx', reactRouter), [2]);
  const unrelated = 'export async function loader() { return { users: await prisma.user.findMany() }; }';
  assert.deepEqual(reportedLines('app/routes/users.tsx', unrelated), []);
  const javascript = [
    "import * as router from 'react-router';",
    'export async function loader() { return router.data(await prisma.user.findMany()); }',
  ].join('\n');
  assert.deepEqual(reportedLines('app/routes/users.jsx', javascript), [2]);
  assert.deepEqual(reportedLines('src/shared/users.jsx', javascript), []);
});

test('Nuxt and h3 event handlers are handlers when imported or auto-imported in a server folder', () => {
  const autoImported = 'export default defineEventHandler(async () => prisma.user.findMany());';
  const ambient = 'declare const defineEventHandler: (handler: () => unknown) => unknown;\n';
  assert.deepEqual(reportedLines('server/api/users.get.ts', ambient + autoImported), []);
  assert.deepEqual(reportedLines('server/api/users.get.ts', autoImported), [1]);
  assert.deepEqual(reportedLines('src/users.ts', autoImported), []);
  const imported = ["import { eventHandler } from 'h3';", 'export default eventHandler(() => prisma.user.findMany());'];
  assert.deepEqual(reportedLines('src/users.ts', imported.join('\n')), [2]);
  const namespace = [
    "import * as h3 from 'h3';",
    'export default h3.defineEventHandler(() => prisma.user.findMany());',
    'function helper(h3: any) { return h3.defineEventHandler(() => prisma.user.findMany()); }',
  ].join('\n');
  assert.deepEqual(reportedLines('src/users.ts', namespace), [2]);
  const named = [
    "import { defineEventHandler as register } from 'h3';",
    'function render() { return prisma.user.findMany(); }',
    'const list = () => prisma.user.findMany();',
    'const unregistered = () => prisma.user.findMany();',
    'register((render));',
    'register(list);',
    'function helper(unregistered: any) { register(unregistered); }',
  ].join('\n');
  assert.deepEqual(reportedLines('src/users.ts', named), [2, 3]);
  const namedAuto = 'const render = () => prisma.user.findMany();\nexport default defineEventHandler(render);';
  assert.deepEqual(reportedLines('server/api/users.get.ts', namedAuto), [1]);
  assert.deepEqual(reportedLines('src/users.ts', namedAuto), []);
  const cjsReassigned = [
    "let h3 = require('h3');",
    'h3 = { defineEventHandler: (fn: any) => fn };',
    'const offline = h3.defineEventHandler(async () => prisma.user.findMany());',
  ].join('\n');
  assert.deepEqual(reportedLines('src/tool.ts', cjsReassigned), []);
  const cjsUntouched = [
    "let h3 = require('h3');",
    'export default h3.defineEventHandler(async () => prisma.user.findMany());',
  ].join('\n');
  assert.deepEqual(reportedLines('src/users.ts', cjsUntouched), [2]);
});

test('Adonis controller actions are handlers; helpers and other folders are not', () => {
  const body = [
    "import type { HttpContext } from '@adonisjs/core/http';",
    'export default class UsersController {',
    '  async index({ response }: HttpContext) { return prisma.user.findMany(); }',
    '  async show(ctx: HttpContext) { return prisma.user.findMany(); }',
    '  private async helper(ctx: HttpContext) { return prisma.user.findMany(); }',
    '  static async listAll(ctx: HttpContext) { return prisma.user.findMany(); }',
    '  async plain(limit: number) { return prisma.user.findMany(); }',
    '}',
  ].join('\n');
  assert.deepEqual(reportedLines('app/controllers/users_controller.ts', body), [3, 4]);
  assert.deepEqual(reportedLines('app/services/users_service.ts', body), []);
});

test('request numbers are read from Koa, Hono, Next.js, SvelteKit and Remix inputs', () => {
  const koa = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    "router.get('/a', async (ctx) => { ctx.body = items.slice(0, Number(ctx.query.limit)); });",
    "router.get('/b', async (ctx) => { ctx.body = items.slice(0, Number(ctx.state.limit)); });",
  ].join('\n');
  assert.deepEqual(numberLines('src/routes.ts', koa), [4]);
  const hono = [
    "import { Hono } from 'hono';",
    'const app = new Hono();',
    "app.get('/a', (c) => c.json(items.slice(0, Number(c.req.query('limit')))));",
    "app.get('/b', async (c) => c.json(items[Number((await c.req.json()).index)]));",
    "app.get('/c', (c: any) => c.json(items.slice(0, Number(c.req.valid('query').limit))));",
  ].join('\n');
  assert.deepEqual(numberLines('src/app.ts', hono), [4, 5]);
  const next = [
    'export async function GET(request: any) {',
    "  const limit = Number(request.nextUrl.searchParams.get('limit'));",
    '  return Response.json(items.slice(0, limit));',
    '}',
    'export async function POST(request: any) {',
    "  return Response.json(items[Number(new URL(request.url).searchParams.get('index'))]);",
    '}',
  ].join('\n');
  assert.deepEqual(numberLines('app/api/items/route.ts', next), [3, 7]);
  const shadowedUrl = [
    "import { URL } from './custom-url';",
    'export function GET(request: any) {',
    "  return items[Number(new URL(request.url).searchParams.get('index'))];",
    '}',
  ].join('\n');
  assert.deepEqual(numberLines('app/api/items/route.ts', shadowedUrl), []);
  const classUrl = [
    'declare class URL { constructor(url: string); searchParams: Map<string, number>; }',
    'export function GET(request: any) {',
    "  return items[Number(new URL(request.url).searchParams.get('index'))];",
    '}',
  ].join('\n');
  assert.deepEqual(numberLines('app/api/items/route.ts', classUrl), []);

  const svelteKit = [
    "export const GET = ({ url }: any) => Response.json(items.slice(0, Number(url.searchParams.get('limit'))));",
    'export async function POST({ request, locals }: any) {',
    '  const form = await request.formData();',
    "  return Response.json([items[Number(form.get('index'))], items[Number(locals.index)]]);",
    '}',
  ].join('\n');
  assert.deepEqual(numberLines('src/routes/items/+server.ts', svelteKit), [2, 5]);
  const remix = [
    "import { json } from '@remix-run/node';",
    'export async function loader({ params }: any) { return json(items[Number(params.index)]); }',
  ].join('\n');
  assert.deepEqual(numberLines('app/routes/items.tsx', remix), [3]);
});

test('request numbers are read from h3 and Adonis inputs, and validated reads stay quiet', () => {
  const nuxt = [
    'export default defineEventHandler(async (event) => [',
    '  items.slice(0, Number(getQuery(event).limit)),',
    "  items[Number(getRouterParam(event, 'index'))],",
    '  items.slice(0, Number((await getValidatedQuery(event, schema)).limit)),',
    ']);',
  ].join('\n');
  assert.deepEqual(numberLines('server/api/items.get.ts', nuxt), [3, 4]);
  const aliasedH3 = [
    "import { defineEventHandler, getQuery as readQuery } from 'h3';",
    "import * as h3 from 'h3';",
    'export default defineEventHandler((event) => [',
    '  items.slice(0, Number(readQuery(event).limit)),',
    "  items[Number(h3.getRouterParam(event, 'index'))],",
    ']);',
    'export const local = defineEventHandler((event, readQuery) => items[Number(readQuery(event).index)]);',
  ].join('\n');
  assert.deepEqual(numberLines('src/items.ts', aliasedH3), [5, 6]);

  const adonis = [
    "import type { HttpContext } from '@adonisjs/core/http';",
    'declare const validator: any;',
    'export default class ItemsController {',
    "  async index({ request }: HttpContext) { return items.slice(0, Number(request.input('limit'))); }",
    '  async show({ request }: HttpContext) { return items[Number(request.qs().index)]; }',
    '  async list({ request }: HttpContext) {',
    '    const { limit } = await request.validateUsing(validator);',
    '    return items.slice(0, Number(limit));',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(numberLines('app/controllers/items_controller.ts', adonis), [5, 6]);
  const adonisAliases = [
    "import type { HttpContext as Context } from '@adonisjs/core/http';",
    "import type * as http from '@adonisjs/core/http';",
    "import type { HttpContext as Other } from './unrelated';",
    'export default class ItemsController {',
    '  async aliased(ctx: Context) { return items[Number(ctx.request.qs().index)]; }',
    '  async qualified(ctx: http.HttpContext) { return items[Number(ctx.request.qs().index)]; }',
    '  async untyped(ctx) { return items[Number(ctx.request.qs().index)]; }',
    '  async unrelated(ctx: Other) { return items[Number(ctx.request.qs().index)]; }',
    '  async helper(ctx) { return items[Number(ctx.cache.index)]; }',
    '}',
  ].join('\n');
  assert.deepEqual(numberLines('app/controllers/items_controller.ts', adonisAliases), [6, 7, 8]);
});

test('whole-payload-in-memory follows destructured SvelteKit request fields without matching property names', () => {
  const body = [
    "import { readFile } from 'node:fs/promises';",
    'export async function GET({ params, locals }: any) {',
    '  const report = await readFile(`reports/${params.name}`);',
    '  const cached = await readFile(`cache/${locals.name}`);',
    "  const options = { params: '/srv/banner.bin' };",
    '  const banner = await readFile(options.params);',
    "  const { filePath, requestParams } = { filePath: '/srv/banner.bin', requestParams: params };",
    '  const mixedConst = await readFile(filePath);',
    '  void requestParams;',
    '  return new Response(report.toString() + cached.toString() + banner.toString() + mixedConst.toString());',
    '}',
  ].join('\n');
  const files = {
    'node_modules/@types/node/index.d.ts':
      "declare module 'node:fs/promises' { export function readFile(path: string): Promise<Buffer>; }",
  };
  assert.deepEqual(reportedLines('src/routes/reports/+server.ts', body, files, '', 'whole-payload-in-memory'), [3]);
});

test('request-number-unvalidated ignores shadowed local bindings of destructured request parameters', () => {
  const body = [
    'export function GET({ params }: any) {',
    '  {',
    '    const params = { index: 0 };',
    '    return items[Number(params.index)];',
    '  }',
    '}',
    'export function POST({ params }: any) {',
    '  return items[Number(params.index)];',
    '}',
  ].join('\n');
  assert.deepEqual(numberLines('src/routes/items/+server.ts', body), [9]);
});

test('request-number-unvalidated does not mix same-named local declarations across sibling blocks', () => {
  const body = [
    'export function GET({ params, url }: any) {',
    '  {',
    "    const params = url.searchParams.get('index');",
    '    console.log(params);',
    '  }',
    '  {',
    '    const params = { index: 0 };',
    '    return items[Number(params.index)];',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(numberLines('src/routes/items/+server.ts', body), []);
});

test('rest bindings in destructured SvelteKit parameters are not treated as named request fields', () => {
  const body = [
    "import { readFile } from 'node:fs/promises';",
    'export async function GET({ params: routeParams, ...params }: any) {',
    '  const report = await readFile(`reports/${routeParams.name}`);',
    '  const banner = await readFile(params.locals.bannerPath);',
    '  return new Response(report.toString() + banner.toString());',
    '}',
    'export function POST({ params: routeParams, ...params }: any) {',
    '  return [items[Number(routeParams.index)], items[Number(params.locals.limit)]];',
    '}',
  ].join('\n');
  const files = {
    'node_modules/@types/node/index.d.ts':
      "declare module 'node:fs/promises' { export function readFile(path: string): Promise<Buffer>; }",
  };
  assert.deepEqual(reportedLines('src/routes/reports/+server.ts', body, files, '', 'whole-payload-in-memory'), [3]);
  assert.deepEqual(numberLines('src/routes/items/+server.ts', body), [9]);
});

test('CommonJS require bindings, router.register arrays/variables, and mutable Koa/h3 bindings are recognised', () => {
  const cjsKoa = [
    "const Router = require('@koa/router');",
    'let router = new Router();',
    "const methods = ['get', 'post'];",
    'let named = async (ctx: any) => {',
    '  ctx.body = await prisma.user.findMany();',
    '};',
    'let reassigned = async (ctx: any) => {',
    '  ctx.body = await prisma.user.findMany();',
    '};',
    'reassigned = async (ctx: any) => { ctx.body = []; };',
    "router.register('/users', methods, [named, reassigned, async (ctx: any) => {",
    '  ctx.body = await prisma.user.findMany();',
    '}]);',
    'let lateRouter = new Router();',
    'lateRouter = {} as any;',
    "lateRouter.get('/ignored', async (ctx: any) => { ctx.body = await prisma.user.findMany(); });",
  ].join('\n');
  const koaFiles = {
    'node_modules/@koa/router/index.d.ts':
      'export default class Router { get(...args: unknown[]): this; register(path: string, methods: string[], middleware: unknown): this }',
  };
  assert.deepEqual(reportedLines('src/koa-cjs.ts', cjsKoa, koaFiles), [5, 12]);

  const cjsH3 = [
    "const { defineEventHandler } = require('h3');",
    "const h3 = require('h3');",
    'let named = async () => prisma.user.findMany();',
    'export const a = defineEventHandler(named);',
    'export const b = h3.defineEventHandler(async () => prisma.user.findMany());',
    'function shadowed() {',
    '  const defineEventHandler = (fn: () => unknown) => fn;',
    '  return defineEventHandler(async () => prisma.user.findMany());',
    '}',
  ].join('\n');
  const h3Files = {
    'node_modules/h3/index.d.ts': 'export declare function defineEventHandler(handler: unknown): unknown;',
  };
  assert.deepEqual(reportedLines('src/h3-cjs.ts', cjsH3, h3Files), [3, 5]);
});

test('whole-payload-in-memory tracks destructured local path aliases from request-derived objects', () => {
  const body = [
    "import { readFile } from 'node:fs/promises';",
    'export async function GET({ params }: any) {',
    '  const { name } = params;',
    '  const report = await readFile(name);',
    '  return new Response(report.toString());',
    '}',
  ].join('\n');
  const files = {
    'node_modules/@types/node/index.d.ts':
      "declare module 'node:fs/promises' { export function readFile(path: string): Promise<Buffer>; }",
  };
  assert.deepEqual(reportedLines('src/routes/reports/+server.ts', body, files, '', 'whole-payload-in-memory'), [4]);
});

test('Koa RegExp/array/variable routes, logical body assignments, and parenthesized h3 handlers are recognised', () => {
  const koaBody = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    "const usersPath = '/users';",
    "const methods = ['get'];",
    'router.get(/^\\/items/, async (ctx: any) => {',
    '  ctx.body ??= await prisma.user.findMany();',
    '});',
    "router.get(['/a', '/b'], async (ctx: any) => {",
    '  ctx.body ||= await prisma.user.findMany();',
    '});',
    'router.get(usersPath, async (ctx: any) => {',
    '  ctx.body &&= await prisma.user.findMany();',
    '});',
    'router.register(/^\\/reg/, methods, async (ctx: any) => {',
    '  ctx.body ??= await prisma.user.findMany();',
    '});',
  ].join('\n');
  const koaFiles = {
    'node_modules/@koa/router/index.d.ts':
      'export default class Router { get(...args: unknown[]): this; register(path: unknown, methods: string[], middleware: unknown): this }',
  };
  assert.deepEqual(reportedLines('src/koa-variants.ts', koaBody, koaFiles), [6, 9, 12, 15]);

  const h3Body = [
    "import { defineEventHandler } from 'h3';",
    'export default defineEventHandler((async () => prisma.user.findMany()));',
    'export const cast = defineEventHandler((async () => prisma.user.findMany()) as any);',
  ].join('\n');
  const h3Files = {
    'node_modules/h3/index.d.ts': 'export declare function defineEventHandler(handler: unknown): unknown;',
  };
  assert.deepEqual(reportedLines('src/h3-paren.ts', h3Body, h3Files), [2, 3]);
});

test('Koa cyclic route-array initializers do not overflow and repeated alias DAGs remain recognised', () => {
  const koaBody = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'const paths: unknown[] = [paths];',
    'router.get(paths, async (ctx: any) => {',
    '  ctx.body = await prisma.user.findMany();',
    '});',
    "const p0 = ['/a'];",
    'const p1 = [p0, p0];',
    'const p2 = [p1, p1];',
    'const p3 = [p2, p2];',
    'router.get(p3, async (ctx: any) => {',
    '  ctx.body = await prisma.user.findMany();',
    '});',
  ].join('\n');
  const koaFiles = {
    'node_modules/@koa/router/index.d.ts': 'export default class Router { get(...args: unknown[]): this }',
  };
  assert.deepEqual(reportedLines('src/koa-cycles.ts', koaBody, koaFiles), [12]);
});

test('a local object member passed to a registration is a handler', () => {
  const koaBody = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'const handlers = {',
    '  list: async (ctx) => { ctx.body = await prisma.user.findMany(); },',
    '};',
    "router.get('/users', handlers.list);",
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes.ts', koaBody), [4]);

  const h3Body = [
    "import { defineEventHandler } from 'h3';",
    'const handlers = {',
    '  list: () => prisma.user.findMany(),',
    '};',
    'export default defineEventHandler(handlers.list);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-member.ts', h3Body), [3]);

  // A member no registration names stays unresolved.
  const unregistered = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'const handlers = {',
    '  list: async (ctx) => { ctx.body = await prisma.user.findMany(); },',
    '};',
    "router.get('/users', handlers.show);",
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes.ts', unregistered), []);
});

test('h3 object-form handlers take the callback from the options handler property', () => {
  const inline = [
    "import { defineEventHandler } from 'h3';",
    'export default defineEventHandler({ handler: async () => prisma.user.findMany() });',
  ].join('\n');
  assert.deepEqual(reportedLines('src/users.ts', inline), [2]);

  const named = [
    "import { defineEventHandler } from 'h3';",
    'const list = () => prisma.user.findMany();',
    'export default defineEventHandler({ handler: list });',
  ].join('\n');
  assert.deepEqual(reportedLines('src/users.ts', named), [2]);

  // Other options members are hooks, not the response callback.
  const otherMember = [
    "import { defineEventHandler } from 'h3';",
    'export default defineEventHandler({ onRequest: () => prisma.user.findMany() });',
  ].join('\n');
  assert.deepEqual(reportedLines('src/users.ts', otherMember), []);
});

test('h3 send and the Adonis response senders carry the body to the response', () => {
  const h3Body = [
    "import { defineEventHandler, send } from 'h3';",
    'export default defineEventHandler((event) => send(event, prisma.user.findMany()));',
  ].join('\n');
  assert.deepEqual(reportedLines('src/users.ts', h3Body), [2]);

  const h3Alias = [
    "import { defineEventHandler, send } from 'h3';",
    'export default defineEventHandler(async (event) => {',
    '  const rows = await prisma.user.findMany();',
    '  return send(event, rows);',
    '});',
  ].join('\n');
  assert.deepEqual(reportedLines('src/users.ts', h3Alias), [3]);

  const adonis = [
    "import type { HttpContext } from '@adonisjs/core/http';",
    'export default class UsersController {',
    '  async show({ response }: HttpContext) { return response.ok(prisma.user.findMany()); }',
    '  async store({ response }: HttpContext) { return response.created(prisma.user.findMany()); }',
    '}',
  ].join('\n');
  assert.deepEqual(reportedLines('app/controllers/users_controller.ts', adonis), [3, 4]);

  // The response object is also reachable through the context, and `accepted` sends the body too.
  const adonisContext = [
    "import type { HttpContext } from '@adonisjs/core/http';",
    'export default class UsersController {',
    '  async index(ctx: HttpContext) { return ctx.response.ok(prisma.user.findMany()); }',
    '  async accept({ response }: HttpContext) { return response.accepted(prisma.user.findMany()); }',
    '}',
  ].join('\n');
  assert.deepEqual(reportedLines('app/controllers/items_controller.ts', adonisContext), [3, 4]);

  // `ok` on an unrelated object is not a response sender.
  const customSender = [
    "import express from 'express';",
    'const app = express();',
    "app.get('/x', (req: any, res: any) => { const response = { ok: (value: unknown) => value }; return response.ok(prisma.user.findMany()); });",
  ].join('\n');
  const expressStub = {
    'node_modules/express/index.d.ts': 'declare const express: any; export default express;',
  };
  assert.deepEqual(reportedLines('src/express-ok.ts', customSender, expressStub), []);

  // A `send` that does not come from h3 is not a response sink.
  const unrelated = [
    "import { defineEventHandler } from 'h3';",
    'declare const send: (channel: string, payload: unknown) => void;',
    'export default defineEventHandler((event) => { send(String(event), prisma.user.findMany()); });',
  ].join('\n');
  assert.deepEqual(reportedLines('src/users.ts', unrelated), []);
});

test('a redeclared var handler replaces the callback registered before it', () => {
  const redeclared = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'var handler = async (ctx) => { ctx.body = await prisma.user.findMany(); };',
    'var handler = async (ctx) => { ctx.body = []; };',
    "router.get('/users', handler);",
  ].join('\n');
  assert.deepEqual(reportedLines('src/redeclared.ts', redeclared), []);

  // The same name inside a nested function is a different `var` binding.
  const nested = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'var handler = async (ctx) => { ctx.body = await prisma.user.findMany(); };',
    'function reset() {',
    '  var handler = async (ctx) => { ctx.body = []; };',
    '  return handler;',
    '}',
    "router.get('/users', handler);",
  ].join('\n');
  assert.deepEqual(reportedLines('src/nested.ts', nested), [3]);
});

test('a Koa callback that only reads ctx.query or ctx.params is a handler', () => {
  const body = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    "router.get('/query', async (ctx) => items.slice(0, Number(ctx.query.limit)));",
    "router.get('/params', async (ctx) => items[Number(ctx.params.index)]);",
    "router.get('/state', async (ctx) => items.slice(0, Number(ctx.state.limit)));",
  ].join('\n');
  // `ctx.state` is not client input, and the callback has no other context use, so it stays quiet.
  assert.deepEqual(numberLines('src/routes.ts', body), [4, 5]);
});

test('nested destructured request parameters are request input', () => {
  const load = ['export async function load({ params: { id } }: any) {', '  return items[Number(id)];', '}'].join('\n');
  assert.deepEqual(numberLines('src/routes/items/+page.server.ts', load), [3]);

  const renamed = [
    'export function GET({ params: { id: itemId } }: any) {',
    '  return items[Number(itemId)];',
    '}',
  ].join('\n');
  assert.deepEqual(numberLines('src/routes/items/+server.ts', renamed), [3]);

  const remix = [
    "import { json } from '@remix-run/node';",
    'export async function loader({ params: { id } }: any) {',
    '  return json(items[Number(id)]);',
    '}',
  ].join('\n');
  assert.deepEqual(numberLines('app/routes/items.tsx', remix), [4]);

  // A nested field off a non-input key is not request input.
  const locals = [
    'export function GET({ locals: { limit } }: any) {',
    '  return items.slice(0, Number(limit));',
    '}',
  ].join('\n');
  assert.deepEqual(numberLines('src/routes/items/+server.ts', locals), []);
});

test('callbacks replaced before their registration are not the registered handler', () => {
  const h3Files = {
    'node_modules/h3/index.d.ts': 'export declare function defineEventHandler(handler: unknown): unknown;',
  };
  const reassignedDeclaration = [
    "import { defineEventHandler } from 'h3';",
    'function handler() { return prisma.user.findMany(); }',
    'handler = () => [];',
    'export default defineEventHandler(handler);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-reassigned.ts', reassignedDeclaration, h3Files), []);

  const memberWritten = [
    "import { defineEventHandler } from 'h3';",
    'const handlers = { list: () => prisma.user.findMany() };',
    'handlers.list = () => [];',
    'export default defineEventHandler(handlers.list);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-member-written.ts', memberWritten, h3Files), []);

  const spreadOverride = [
    "import { defineEventHandler } from 'h3';",
    'const handlers = { list: () => prisma.user.findMany(), ...{ list: () => [] } };',
    'export default defineEventHandler(handlers.list);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-spread-override.ts', spreadOverride, h3Files), []);

  const optionsSpread = [
    "import { defineEventHandler } from 'h3';",
    'export default defineEventHandler({ handler: () => prisma.user.findMany(), ...{ handler: () => [] } });',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-options-spread.ts', optionsSpread, h3Files), []);

  // A write after the registration does not replace the callback it reached.
  const writtenAfter = [
    "import { defineEventHandler } from 'h3';",
    'const handlers = { list: () => prisma.user.findMany() };',
    'export default defineEventHandler(handlers.list);',
    'handlers.list = () => [];',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-written-after.ts', writtenAfter, h3Files), [2]);
});

test('whole-payload-in-memory treats the first handler parameter as request-derived whatever its name', () => {
  const body = [
    "import { readFile } from 'node:fs/promises';",
    'export async function GET(response: any) {',
    '  const report = await readFile(response.url);',
    '  return new Response(report.toString());',
    '}',
    'export async function POST(request: any, res: any) {',
    '  const asset = await readFile(res.locals.template);',
    '  return new Response(asset.toString());',
    '}',
  ].join('\n');
  const files = {
    'node_modules/@types/node/index.d.ts':
      "declare module 'node:fs/promises' { export function readFile(path: string): Promise<Buffer>; }",
  };
  // The response object in second position stays excluded.
  assert.deepEqual(reportedLines('src/routes/reports/+server.ts', body, files, '', 'whole-payload-in-memory'), [3]);
});

test('an Adonis response sender must come from the context, not an unrelated local', () => {
  const adonisFiles = {
    'node_modules/@adonisjs/core/http.d.ts':
      'export interface HttpContext { response: any; request: any; params: any }',
  };
  // A function-scoped local named `response` is not the context response object.
  const localVar = [
    "import type { HttpContext } from '@adonisjs/core/http';",
    'export default class UsersController {',
    '  async show({ request }: HttpContext) {',
    '    var response = { ok: (value: unknown) => value };',
    '    return response.ok(prisma.user.findMany());',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(reportedLines('app/controllers/users_controller.ts', localVar, adonisFiles), []);

  // The destructured context response may be aliased, and still sends its argument.
  const aliased = [
    "import type { HttpContext } from '@adonisjs/core/http';",
    'export default class ItemsController {',
    '  async show({ response: res }: HttpContext) { return res.ok(prisma.user.findMany()); }',
    '}',
  ].join('\n');
  assert.deepEqual(reportedLines('app/controllers/items_controller.ts', aliased, adonisFiles), [3]);
});

test('only the effective SvelteKit action member is a handler', () => {
  // A later duplicate replaces the action an earlier property writes.
  const duplicate = [
    'export const actions = {',
    '  list: async () => ({ users: await prisma.user.findMany() }),',
    '  list: async () => ({ users: [] }),',
    '};',
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes/users/+page.server.ts', duplicate), []);

  // A later spread may replace the property written before it.
  const spreadOverride = [
    'const overrides = { list: async () => ({ users: [] }) };',
    'export const actions = {',
    '  list: async () => ({ users: await prisma.user.findMany() }),',
    '  ...overrides,',
    '};',
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes/users/+page.server.ts', spreadOverride), []);

  // A property written after the last spread is the action a read gets.
  const spreadBefore = [
    'const shared = { other: async () => ({ ok: true }) };',
    'export const actions = {',
    '  ...shared,',
    '  list: async () => ({ users: await prisma.user.findMany() }),',
    '};',
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes/users/+page.server.ts', spreadBefore), [4]);
});

test('a local array of middleware passed to router.register reaches its callbacks', () => {
  const array = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'const list = async (ctx: any) => { ctx.body = await prisma.user.findMany(); };',
    'const handlers = [list];',
    "router.register('/x', ['get'], handlers);",
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes.ts', array), [3]);
});

test('middleware arrays stop on cycles, expand once, and read element writes before the registration', () => {
  // An element write the registration sees replaces the callback the initializer put there.
  const elementWritten = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'const list = async (ctx: any) => { ctx.body = await prisma.user.findMany(); };',
    'const middleware = [list];',
    'middleware[0] = async (ctx: any) => { ctx.body = []; };',
    "router.register('/x', ['get'], middleware);",
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes.ts', elementWritten), []);

  // A mutable binding's element write counts the same way.
  const mutableElementWritten = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'const list = async (ctx: any) => { ctx.body = await prisma.user.findMany(); };',
    'let middleware = [list];',
    'middleware[0] = async (ctx: any) => { ctx.body = []; };',
    "router.register('/x', ['get'], middleware);",
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes.ts', mutableElementWritten), []);

  // A write to a nested array before the registration replaces its callbacks too.
  const nestedElementWritten = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'const list = async (ctx: any) => { ctx.body = await prisma.user.findMany(); };',
    'const inner = [list];',
    'const outer = [inner];',
    'inner[0] = async (ctx: any) => { ctx.body = []; };',
    "router.register('/x', ['get'], outer);",
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes.ts', nestedElementWritten), []);

  // A write after the registration does not replace the callback it reached.
  const writtenAfter = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'const list = async (ctx: any) => { ctx.body = await prisma.user.findMany(); };',
    'const middleware = [list];',
    "router.register('/x', ['get'], middleware);",
    'middleware[0] = async (ctx: any) => { ctx.body = []; };',
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes.ts', writtenAfter), [3]);

  // Nor does a write in a function that never runs before the registration.
  const uncalledElementWritten = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'const list = async (ctx: any) => { ctx.body = await prisma.user.findMany(); };',
    'const middleware = [list];',
    'function reset() { middleware[0] = async (ctx: any) => { ctx.body = []; }; }',
    "router.register('/x', ['get'], middleware);",
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes.ts', uncalledElementWritten), [3]);

  // A repeated array expands once instead of once per reference, so this stays bounded.
  const repeated = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'const list = async (ctx: any) => { ctx.body = await prisma.user.findMany(); };',
    'const a0 = [list];',
  ];
  for (let depth = 1; depth <= 24; depth += 1) repeated.push(`const a${depth} = [a${depth - 1}, a${depth - 1}];`);
  repeated.push("router.register('/x', ['get'], a24);");
  assert.deepEqual(reportedLines('src/routes.ts', repeated.join('\n')), [3]);

  // A cyclic initializer stops instead of recursing without bound.
  const cyclic = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'const list = async (ctx: any) => { ctx.body = await prisma.user.findMany(); };',
    'const middleware = [list, middleware];',
    "router.register('/x', ['get'], middleware);",
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes.ts', cyclic), [3]);
});

test('a function declaration replaced before its registration is not the registered handler', () => {
  const h3Files = {
    'node_modules/h3/index.d.ts': 'export declare function defineEventHandler(handler: unknown): unknown;',
  };
  // The assignment runs before the registration, and hoisting does not undo it.
  const registrationBeforeDeclaration = [
    "import { defineEventHandler } from 'h3';",
    'handler = () => [];',
    'export default defineEventHandler(handler);',
    'function handler() { return prisma.user.findMany(); }',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3.ts', registrationBeforeDeclaration, h3Files), []);

  const writeBeforeDeclaration = [
    "import { defineEventHandler } from 'h3';",
    'handler = () => [];',
    'function handler() { return prisma.user.findMany(); }',
    'export default defineEventHandler(handler);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3.ts', writeBeforeDeclaration, h3Files), []);
});

test('only writes that run before the registration replace the callback', () => {
  const h3Files = {
    'node_modules/h3/index.d.ts': 'export declare function defineEventHandler(handler: unknown): unknown;',
  };
  // A write in a function that never runs does not replace the registered callback.
  const uncalled = [
    "import { defineEventHandler } from 'h3';",
    'function handler() { return prisma.user.findMany(); }',
    'function reset() { handler = () => []; }',
    'export default defineEventHandler(handler);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3.ts', uncalled, h3Files), [2]);

  // A function called before the registration does replace it.
  const called = [
    "import { defineEventHandler } from 'h3';",
    'function handler() { return prisma.user.findMany(); }',
    'function reset() { handler = () => []; }',
    'reset();',
    'export default defineEventHandler(handler);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3.ts', called, h3Files), []);

  // So does an immediately invoked function expression.
  const invoked = [
    "import { defineEventHandler } from 'h3';",
    'let handler = () => prisma.user.findMany();',
    '(() => { handler = () => []; })();',
    'export default defineEventHandler(handler);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3.ts', invoked, h3Files), []);

  // A member write in a function that never runs leaves the registered member in place.
  const memberUncalled = [
    "import Router from '@koa/router';",
    'const router = new Router();',
    'const handlers = { list: async (ctx) => { ctx.body = await prisma.user.findMany(); } };',
    'function reset() { handlers.list = async (ctx) => { ctx.body = []; }; }',
    "router.get('/users', handlers.list);",
  ].join('\n');
  assert.deepEqual(reportedLines('src/routes.ts', memberUncalled), [3]);

  // An anonymous function expression is called by the name of the variable that binds it.
  const expressionMemberCalled = [
    "import { defineEventHandler } from 'h3';",
    'const handlers = { list: () => prisma.user.findMany() };',
    'const reset = function () { handlers.list = () => []; };',
    'reset();',
    'export default defineEventHandler(handlers.list);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-expression.ts', expressionMemberCalled, h3Files), []);

  const expressionReassigned = [
    "import { defineEventHandler } from 'h3';",
    'let handler = () => prisma.user.findMany();',
    'const reset = function () { handler = () => []; };',
    'reset();',
    'export default defineEventHandler(handler);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-expression.ts', expressionReassigned, h3Files), []);

  // A block-scoped function is called in the scope that binds it, not in the registration's scope.
  const blockCalled = [
    "import { defineEventHandler } from 'h3';",
    'let handler = () => prisma.user.findMany();',
    '{',
    '  const reset = function () { handler = async () => []; };',
    '  reset();',
    '}',
    'export default defineEventHandler(handler);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-expression.ts', blockCalled, h3Files), []);

  const blockDeclarationCalled = [
    "import { defineEventHandler } from 'h3';",
    'let handler = () => prisma.user.findMany();',
    '{',
    '  function reset() { handler = async () => []; }',
    '  reset();',
    '}',
    'export default defineEventHandler(handler);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-expression.ts', blockDeclarationCalled, h3Files), []);

  // A same-named function in a deeper block is another binding, so its call does not run the writer.
  const shadowedCall = [
    "import { defineEventHandler } from 'h3';",
    'let handler = () => prisma.user.findMany();',
    '{',
    '  const reset = function () { handler = async () => []; };',
    '  {',
    '    const reset = () => {};',
    '    reset();',
    '  }',
    '}',
    'export default defineEventHandler(handler);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-expression.ts', shadowedCall, h3Files), [2]);

  // A block-scoped function the registration never calls leaves the callback it was declared with.
  const blockUncalled = [
    "import { defineEventHandler } from 'h3';",
    'let handler = () => prisma.user.findMany();',
    '{',
    '  const reset = function () { handler = async () => []; };',
    '}',
    'export default defineEventHandler(handler);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-expression.ts', blockUncalled, h3Files), [2]);

  // Its body runs only when the binding is called, so an uncalled one leaves the callback in place.
  const expressionMemberUncalled = [
    "import { defineEventHandler } from 'h3';",
    'const handlers = { list: () => prisma.user.findMany() };',
    'const reset = function () { handlers.list = () => []; };',
    'export default defineEventHandler(handlers.list);',
  ].join('\n');
  assert.deepEqual(reportedLines('src/h3-expression.ts', expressionMemberUncalled, h3Files), [2]);
});

test('whole-payload-in-memory reads request-chosen Koa paths, not server state', () => {
  const body = [
    "import Router from '@koa/router';",
    "import { readFile } from 'node:fs/promises';",
    'const router = new Router();',
    "router.get('/state', async (ctx) => {",
    '  ctx.body = await readFile(ctx.state.filePath);',
    '});',
    "router.get('/query', async (ctx) => {",
    '  ctx.body = await readFile(ctx.query.filePath);',
    '});',
    "router.get('/request', async (ctx) => {",
    '  ctx.body = await readFile(ctx.request.body.path);',
    '});',
  ].join('\n');
  const files = {
    'node_modules/@types/node/index.d.ts':
      "declare module 'node:fs/promises' { export function readFile(path: string): Promise<Buffer>; }",
  };
  assert.deepEqual(reportedLines('src/koa-paths.ts', body, files, '', 'whole-payload-in-memory'), [8, 11]);
});
