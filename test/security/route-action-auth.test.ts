import { test } from 'node:test';
import assert from 'node:assert/strict';
import { withProgram } from '../performance/helpers.js';
import { createAnalyzer } from '../../lib/security/analyze.js';
import * as phase5Rules from '../../lib/security/phase5-rules.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';

const collectPhase5SecurityFindings = createAnalyzer([phase5Rules]);

type FileMap = Record<string, string>;

// Scans `target` in a program made of `files`, keeping only `ruleId` findings.
function scanFile(target: string, files: FileMap, ruleId: string, adapt = (program: ProgramAdapter) => program) {
  return withProgram('', files, (program: ProgramAdapter) => {
    const sourceFile = program.getSourceFiles?.().find((file) => file.fileName.endsWith(target));
    assert.ok(sourceFile, `${target} is in the program`);
    return collectPhase5SecurityFindings(adapt(program), sourceFile).filter((finding) => finding.ruleId === ruleId);
  });
}

function scanRoute(
  target: string,
  source: string,
  extra: FileMap = {},
  adapt?: (program: ProgramAdapter) => ProgramAdapter,
) {
  return scanFile(target, { [target]: source, ...extra }, 'server-action-missing-auth', adapt);
}

// The TypeScript 7 program lists project sources only through getToolingSourceFiles.
function toolingOnly(program: ProgramAdapter): ProgramAdapter {
  return { ...program, getSourceFiles: undefined, getToolingSourceFiles: () => program.getSourceFiles?.() ?? [] };
}

const remixDelete = [
  "import { redirect } from '@remix-run/node';",
  "import type { ActionFunctionArgs } from '@remix-run/node';",
  'export async function action({ request, params }: ActionFunctionArgs) {',
  '  AUTH',
  '  await prisma.note.delete({ where: { id: params.noteId } });',
  "  return redirect('/notes');",
  '}',
].join('\n');

test('server-action-missing-auth: reports a Remix action that deletes without a session check', () => {
  const findings = scanRoute('app/routes/notes.$noteId.ts', remixDelete.replace('AUTH', ''));
  assert.equal(findings.length, 1);
  assert.equal(findings[0].contextualReason, undefined);
});

test('server-action-missing-auth: a parent loader check does not protect a Remix action', () => {
  const source = [
    'export async function loader({ request }: LoaderFunctionArgs) {',
    '  return requireUser(request);',
    '}',
    remixDelete.replace('AUTH', ''),
  ].join('\n');
  assert.equal(scanRoute('app/routes/notes.$noteId.ts', source).length, 1);
});

test('server-action-missing-auth: allows Remix actions with a session check, public routes and creates', () => {
  const guarded = remixDelete.replace('AUTH', 'const userId = await requireUserId(request);');
  assert.deepEqual(scanRoute('app/routes/notes.$noteId.ts', guarded), []);
  const authenticator = remixDelete.replace(
    'AUTH',
    "await authenticator.isAuthenticated(request, { failureRedirect: '/login' });",
  );
  assert.deepEqual(scanRoute('app/routes/notes.$noteId.ts', authenticator), []);
  assert.deepEqual(scanRoute('app/routes/webhooks.stripe.ts', remixDelete.replace('AUTH', '')), []);
  const create = remixDelete.replace('AUTH', '').replace('prisma.note.delete', 'prisma.note.create');
  assert.deepEqual(scanRoute('app/routes/notes.$noteId.ts', create), []);
  // No route module evidence: an `action` export elsewhere is not a Remix action.
  const plain = remixDelete.replace('AUTH', '').replaceAll(/^import.*$/gm, '');
  assert.deepEqual(scanRoute('lib/jobs/cleanup.ts', plain), []);
});

test('server-action-missing-auth: an auth check after the write does not protect it', () => {
  const late = [
    "import type { ActionFunctionArgs } from '@remix-run/node';",
    'export async function action({ request, params }: ActionFunctionArgs) {',
    '  await prisma.note.delete({ where: { id: params.noteId } });',
    '  await requireUserId(request);',
    '}',
  ].join('\n');
  assert.equal(scanRoute('app/routes/notes.$noteId.ts', late).length, 1);
});

test('server-action-missing-auth: reports an action exported through an export list', () => {
  const listed = [
    "import type { ActionFunctionArgs } from '@remix-run/node';",
    'async function removeNote({ params }: ActionFunctionArgs) {',
    '  await prisma.note.delete({ where: { id: params.noteId } });',
    '}',
    'export { removeNote as action };',
  ].join('\n');
  assert.equal(scanRoute('app/routes/notes.$noteId.ts', listed).length, 1);
});

test('server-action-missing-auth: a bare sign segment is not a public route, sign-up is', () => {
  const source = remixDelete.replace('AUTH', '');
  assert.equal(scanRoute('app/routes/documents.$id.sign.ts', source).length, 1);
  assert.deepEqual(scanRoute('app/routes/sign-up.ts', source), []);
});

const reactRouterUpdate = [
  "import type { Route } from './+types/todo';",
  'MIDDLEWARE',
  'export const action = async ({ params }: Route.ActionArgs) => {',
  '  await db.update(todos).set({ done: true }).where(eq(todos.id, params.id));',
  '};',
].join('\n');

test('server-action-missing-auth: reports a React Router action that updates with Drizzle', () => {
  assert.equal(scanRoute('src/routes/todo.ts', reactRouterUpdate.replace('MIDDLEWARE', '')).length, 1);
});

test('server-action-missing-auth: React Router middleware makes the finding contextual', () => {
  const withMiddleware = reactRouterUpdate.replace('MIDDLEWARE', 'export const middleware = [authMiddleware];');
  const findings = scanRoute('src/routes/todo.ts', withMiddleware);
  assert.equal(findings.length, 1);
  assert.match(findings[0].contextualReason ?? '', /middleware/);
});

const svelteKitActions = [
  "import type { Actions } from './$types';",
  'export const actions = {',
  '  delete: async ({ params, ARGS }) => {',
  '    CHECK',
  '    await prisma.note.delete({ where: { id: params.id } });',
  '  },',
  '} satisfies Actions;',
].join('\n');
const svelteKitPage = 'src/routes/notes/[id]/+page.server.ts';

test('server-action-missing-auth: reports a SvelteKit form action that deletes without locals.user', () => {
  const findings = scanRoute(svelteKitPage, svelteKitActions.replace(', ARGS', '').replace('CHECK', ''));
  assert.equal(findings.length, 1);
  assert.equal(findings[0].contextualReason, undefined);
});

test('server-action-missing-auth: allows SvelteKit form actions that read the session from locals', () => {
  const checked = svelteKitActions
    .replace('ARGS', 'locals')
    .replace('CHECK', "if (!locals.user) redirect(303, '/login');");
  assert.deepEqual(scanRoute(svelteKitPage, checked), []);
  const destructured = svelteKitActions
    .replace('ARGS', 'locals: { user }')
    .replace('CHECK', "if (!user) error(401, 'Unauthorized');");
  assert.deepEqual(scanRoute(svelteKitPage, destructured), []);
  const fromLocals = svelteKitActions
    .replace('ARGS', 'locals')
    .replace('CHECK', "const { user } = locals; if (!user) error(401, 'Unauthorized');");
  assert.deepEqual(scanRoute(svelteKitPage, fromLocals), []);
  const elementAccess = svelteKitActions
    .replace('ARGS', 'locals')
    .replace('CHECK', "if (!locals['session']) error(401, 'Unauthorized');");
  assert.deepEqual(scanRoute(svelteKitPage, elementAccess), []);
});

test('server-action-missing-auth: reports SvelteKit actions that reference a top-level handler', () => {
  const referenced = [
    'const remove = async ({ params }) => {',
    '  await prisma.note.delete({ where: { id: params.id } });',
    '};',
    'async function archiveNote({ params }) {',
    '  await prisma.note.update({ where: { id: params.id }, data: { archived: true } });',
    '}',
    'export const actions = { remove, archive: archiveNote };',
  ].join('\n');
  assert.equal(scanRoute(svelteKitPage, referenced).length, 2);
});

test('server-action-missing-auth: a SvelteKit hooks.server gate makes the finding contextual', () => {
  const hooks = {
    'src/hooks.server.ts': [
      'export const handle = async ({ event, resolve }) => {',
      "  event.locals.user = await getUserFromSession(event.cookies.get('session'));",
      '  return resolve(event);',
      '};',
    ].join('\n'),
  };
  const findings = scanRoute(svelteKitPage, svelteKitActions.replace(', ARGS', '').replace('CHECK', ''), hooks);
  assert.equal(findings.length, 1);
  assert.match(findings[0].contextualReason ?? '', /hooks\.server/);
  const native = scanRoute(
    svelteKitPage,
    svelteKitActions.replace(', ARGS', '').replace('CHECK', ''),
    hooks,
    toolingOnly,
  );
  assert.match(native[0]?.contextualReason ?? '', /hooks\.server/);
});

test('route action auth follows calls in execution order and ignores unused function bodies', () => {
  const first = 'function verifySession() { requireUser(request); }';
  const write = 'records.updateOne({});';
  const route = (body: string) => 'export function action() { ' + body + ' }';
  const target = 'app/routes/notes.ts';
  assert.equal(scanRoute(target, route(first + write)).length, 1);
  assert.equal(scanRoute(target, route('verifySession();' + write + first)).length, 0);
  assert.equal(
    scanRoute(target, route('persist(); requireUser(request); function persist() { ' + write + ' }')).length,
    1,
  );
  assert.equal(scanRoute(target, route('register(() => requireUser(request));' + write)).length, 1);
});

test('route action auth distinguishes auth checks from writes and assignments', () => {
  const route = (body: string) => 'export function action() { ' + body + ' }';
  const target = 'app/routes/notes.ts';
  assert.equal(scanRoute(target, route('User.destroy({ where: {} });')).length, 1);
  assert.equal(scanRoute(target, route("require('catalog'); records.updateOne({});")).length, 1);
  assert.equal(scanRoute(target, route('locals.user = profile; records.updateOne({});')).length, 1);
  assert.deepEqual(scanRoute(target, route('const user = locals.user; records.updateOne({});')), []);
});

test('route action auth examines later writes outside the guarded branch', () => {
  const source = [
    'export function action() {',
    '  if (option) { requireUser(request); records.updateOne({}); }',
    '  records.deleteOne({});',
    '}',
  ].join('\n');
  const target = 'app/routes/notes.ts';
  assert.equal(scanRoute(target, source).length, 1);
  assert.equal(scanRoute(target, source.replace('records.updateOne({});', '')).length, 1);
  assert.deepEqual(scanRoute(target, source.replace('  records.deleteOne({});', '')), []);
});

test('route action auth retains checks on all paths that reach a write', () => {
  const route = (body: string) => 'export function action() { ' + body + ' }';
  const target = 'app/routes/notes.ts';
  assert.deepEqual(
    scanRoute(target, route('if (option) requireUser(); else getSession(); records.updateOne({});')),
    [],
  );
  assert.deepEqual(scanRoute(target, route('if (option) return; else getSession(); records.updateOne({});')), []);
  assert.deepEqual(scanRoute(target, route('switch (option) { case 1: requireUser(); records.updateOne({}); }')), []);
  assert.equal(scanRoute(target, route('switch (option) { case 1: records.updateOne({}); }')).length, 1);
  assert.equal(scanRoute(target, route('option && requireUser(); records.updateOne({});')).length, 1);
});

test('route action auth follows loop conditions before the body while keeping optional iterations separate', () => {
  const route = (body: string) => 'export function action() { ' + body + ' }';
  const target = 'app/routes/notes.ts';
  assert.deepEqual(scanRoute(target, route('while (requireUser()) { records.updateOne({}); }')), []);
  assert.deepEqual(scanRoute(target, route('for (requireUser(); option;) { records.updateOne({}); }')), []);
  assert.equal(scanRoute(target, route('for (; option; requireUser()) { records.updateOne({}); }')).length, 1);
  assert.equal(scanRoute(target, route('while (option) { requireUser(); } records.updateOne({});')).length, 1);
});

test('route action auth follows aliases without trusting conditional or asynchronous guards', () => {
  const route = (body: string) => 'export async function action() { ' + body + ' }';
  const target = 'app/routes/notes.ts';
  const call = 'guard(); records.updateOne({});';
  assert.equal(scanRoute(target, route(call + 'function guard() { if (option) return; requireUser(); }')).length, 1);
  assert.equal(
    scanRoute(target, route('persist(); function persist() { if (option) return; records.updateOne({}); }')).length,
    1,
  );
  const helper = 'async function guard() { await initialize(); requireUser(); }';
  assert.equal(scanRoute(target, route(call + helper)).length, 1);
  assert.equal(scanRoute(target, route(call + 'async function guard() { requireUser(); }')).length, 1);
  assert.deepEqual(
    scanRoute(target, route('await loadData(); records.updateOne({});' + helper.replace('guard', 'loadData'))),
    [],
  );
  assert.deepEqual(
    scanRoute(
      target,
      route(
        'first(); requireUser(); records.updateOne({}); function first() { second(); } function second() { first(); }',
      ),
    ),
    [],
  );
});

test('route action auth reads static property keys and direct Knex delete calls', () => {
  const route = (body: string) => 'export function action() { ' + body + ' }';
  const target = 'app/routes/notes.ts';
  assert.equal(scanRoute(target, route("records['update']({ ['where']: {} });")).length, 1);
  assert.equal(scanRoute(target, route("records.delete({ 'where': {} });")).length, 1);
  const configured = "import knex from 'knex'; const db = knex({});";
  assert.equal(scanRoute(target, configured + route("db('notes').del();")).length, 1);
  assert.deepEqual(scanRoute(target, route("cache('notes').del();")), []);
});

test('route action auth resolves immutable exports and transparent wrappers', () => {
  const handler = 'function handler() { records.updateOne({}); }';
  const target = 'app/routes/notes.ts';
  assert.equal(scanRoute(target, handler + 'const alias = handler; export const action = alias;').length, 1);
  assert.equal(
    scanRoute(target, handler + 'const wrap = (callback) => callback; export const action = wrap(handler);').length,
    1,
  );
  assert.deepEqual(scanRoute(target, handler + 'export const action = withAuth(handler);'), []);
  const svelteSource = handler + 'const formActions = { save: handler }; export { formActions as actions };';
  assert.equal(scanRoute(svelteKitPage, svelteSource).length, 1);
});

test('route action auth follows project helpers and re-exports at the route location', () => {
  const target = 'app/routes/notes.ts';
  const extras = {
    'app/routes/handlers.ts': 'export function persist() { records.updateOne({}); }',
  };
  assert.equal(
    scanRoute(target, "import { persist } from './handlers'; export function action() { persist(); }", extras).length,
    1,
  );
  const findings = scanRoute(target, "export { persist as action } from './handlers';", extras);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].file.endsWith(target));
  assert.equal(findings[0].line, 1);
  assert.deepEqual(
    scanRoute(target, "export { checked as action } from './handlers';", {
      'app/routes/handlers.ts': 'export function checked() { requireUser(request); records.updateOne({}); }',
    }),
    [],
  );
});

test('route action auth exempts the public leaf without exempting a protected child', () => {
  const source = 'export function action() { records.updateOne({}); }';
  assert.deepEqual(scanRoute('app/routes/account/reset.ts', source), []);
  assert.deepEqual(scanRoute('app/routes/reset/route.tsx', source), []);
  assert.deepEqual(scanRoute('app/routes/reset/route.jsx', source), []);
  assert.equal(scanRoute('app/routes/reset/admin/route.tsx', source).length, 1);
  assert.equal(scanRoute('app/routes/login/admin.ts', source).length, 1);
  assert.equal(scanRoute('app/routes/login.admin.ts', source).length, 1);
  assert.equal(scanRoute('app/routes/admin/auth-settings.ts', source).length, 1);
});

function scanMercurius(source: string) {
  return scanFile('server.ts', { 'server.ts': source }, 'graphql-batching-unbounded');
}

test('graphql-batching-unbounded: reports Mercurius batching without a depth or cost limit', () => {
  const imported = [
    "import mercurius from 'mercurius';",
    'app.register(mercurius, { schema, resolvers, allowBatchedQueries: true });',
  ].join('\n');
  assert.equal(scanMercurius(imported).length, 1);
  assert.equal(scanMercurius("app.register(require('mercurius'), { schema, allowBatchedQueries: true });").length, 1);
});

test('graphql-batching-unbounded: an unused depth-limit import does not bound Mercurius', () => {
  const unused = [
    "import depthLimit from 'graphql-depth-limit';",
    "import mercurius from 'mercurius';",
    'app.register(mercurius, { schema, allowBatchedQueries: true });',
  ].join('\n');
  assert.equal(scanMercurius(unused).length, 1);
});

test('graphql-batching-unbounded: allows Mercurius batching with a limit, or without batching', () => {
  const withOptions = (options: string) =>
    ["import mercurius from 'mercurius';", `app.register(mercurius, { schema, ${options} });`].join('\n');
  assert.deepEqual(scanMercurius(withOptions('allowBatchedQueries: true, queryDepth: 7')), []);
  assert.deepEqual(scanMercurius(withOptions('allowBatchedQueries: true, onlyPersisted: true')), []);
  assert.deepEqual(
    scanMercurius(
      [
        "import depthLimit from 'graphql-depth-limit';",
        withOptions('allowBatchedQueries: true, validationRules: [depthLimit(5)]'),
      ].join('\n'),
    ),
    [],
  );
  assert.deepEqual(scanMercurius(withOptions('allowBatchedQueries: true, validationRules: rules')), []);
  assert.deepEqual(
    scanMercurius(
      [
        "import limit from 'graphql-depth-limit';",
        withOptions('allowBatchedQueries: true, validationRules: [limit(5)]'),
      ].join(' '),
    ),
    [],
  );
  assert.deepEqual(scanMercurius(withOptions('allowBatchedQueries: false')), []);
  // Another plugin with the same option name is not Mercurius.
  assert.deepEqual(scanMercurius('app.register(otherPlugin, { allowBatchedQueries: true });'), []);
});

test('route action auth ignores compound and nested locals assignment targets', () => {
  const route = (body: string) => 'export function action() { ' + body + ' records.updateOne({}); }';
  const target = 'app/routes/notes.ts';
  assert.equal(scanRoute(target, route('locals.user ||= profile;')).length, 1);
  assert.equal(scanRoute(target, route('event.locals.session.id = next;')).length, 1);
  assert.equal(scanRoute(target, route('event["locals"]["session"].id++;')).length, 1);
  assert.deepEqual(scanRoute(target, route('cache[locals.session.id] = next;')), []);
});

test('route action auth checks a default only when the helper call uses it', () => {
  const helper = 'function beforeWrite(current = requireUser()) {}';
  const route = (argument: string) =>
    helper + `export function action() { beforeWrite(${argument}); records.updateOne({}); }`;
  const target = 'app/routes/notes.ts';
  assert.equal(scanRoute(target, route('profile')).length, 1);
  assert.equal(scanRoute(target, route('null')).length, 1);
  assert.deepEqual(scanRoute(target, route('')), []);
  assert.deepEqual(scanRoute(target, route('undefined')), []);
});

test('route action auth follows stable object helpers without assuming mutable methods', () => {
  const target = 'app/routes/notes.ts';
  const stable = 'const helpers = { persist() { records.updateOne({}); } };';
  const call = 'export function action() { helpers.persist(); }';
  assert.equal(scanRoute(target, stable + call).length, 1);
  assert.equal(scanRoute(target, stable + call.replace('.persist', '["persist"]')).length, 1);
  assert.deepEqual(scanRoute(target, stable + 'helpers.persist = readOnly;' + call), []);
  assert.deepEqual(scanRoute(target, stable + 'register(helpers);' + call), []);
});

test('route action auth recognizes Knex delete aliases on proven builders', () => {
  const imported = "import createKnex from 'knex'; const db = createKnex({});";
  const route = (body: string) => imported + 'export function action() { ' + body + ' }';
  const target = 'app/routes/notes.ts';
  assert.equal(scanRoute(target, route("db('notes').delete();")).length, 1);
  assert.equal(scanRoute(target, route("const query = db('notes'); query.del();")).length, 1);
  assert.equal(scanRoute(target, route("const query = db('notes'); query['delete']();")).length, 1);
  assert.deepEqual(scanRoute(target, route('const cache = new Map(); cache.delete(key);')), []);
});

test('route action auth recognizes local guard names only when the call can enforce the check', () => {
  const target = 'app/routes/notes.ts';
  const guard = 'function requireUser() { if (!sessionAvailable) throw new Error(); }';
  const action = 'export async function action() { requireUser(); records.updateOne({}); }';
  assert.deepEqual(scanRoute(target, guard + action), []);
  assert.equal(scanRoute(target, 'async ' + guard + action).length, 1);
  assert.deepEqual(
    scanRoute(target, 'async ' + guard + action.replace(' requireUser();', ' await requireUser();')),
    [],
  );
});

test('route action auth retains checks executed on the way to the next statement', () => {
  const route = (body: string) => 'export function action() { ' + body + ' records.updateOne({}); }';
  const target = 'app/routes/notes.ts';
  assert.deepEqual(scanRoute(target, route('do { requireUser(); } while (flag);')), []);
  assert.equal(scanRoute(target, route('do { if (flag) break; requireUser(); } while (flag);')).length, 1);
  assert.deepEqual(scanRoute(target, route('true && requireUser();')), []);
  assert.equal(scanRoute(target, route('false && requireUser();')).length, 1);
  assert.deepEqual(scanRoute(target, route('null ?? requireUser();')), []);
  assert.deepEqual(scanRoute(target, route('try { requireUser(); } catch (error) { throw error; }')), []);
  assert.equal(scanRoute(target, route('try { requireUser(); } catch {}')).length, 1);
  assert.equal(scanRoute(target, route('try { requireUser(); } finally { records.deleteOne({}); }')).length, 1);
  assert.deepEqual(
    scanRoute(target, route('switch (flag) { case 1: requireUser(); break; default: getSession(); }')),
    [],
  );
  assert.equal(scanRoute(target, route('switch (flag) { case 1: requireUser(); break; }')).length, 1);
});

test('route action auth keeps conditionally evaluated helper guards separate', () => {
  const target = 'app/routes/notes.ts';
  const route = (guard: string) => 'export function action() { ' + guard + ' records.updateOne({}); }';
  for (const assignment of ['||=', '&&=', '??=']) {
    assert.equal(scanRoute(target, route('flag ' + assignment + ' requireUser();')).length, 1);
  }
  const helper = 'function accept({ current = requireUser() }) {}';
  assert.equal(scanRoute(target, helper + route('accept({ current: profile });')).length, 1);
  assert.equal(
    scanRoute(target, route('requireUser(); function requireUser() { if (flag) return; check(); }')).length,
    1,
  );
});

test('route action auth resolves final unconditional module-level function replacements', () => {
  const target = 'app/routes/notes.ts';
  const initial = 'function handler() { requireUser(); records.updateOne({}); }';
  const replacement = 'const persist = () => records.updateOne({});';
  assert.equal(scanRoute(target, initial + replacement + 'handler = persist; export { handler as action };').length, 1);
  assert.equal(
    scanRoute(target, initial.replace('function handler', 'export function action') + replacement + 'action = persist;')
      .length,
    1,
  );
  assert.deepEqual(
    scanRoute(target, initial + replacement + 'const action = handler; handler = persist; export { action };'),
    [],
  );
  assert.deepEqual(
    scanRoute(target, initial + replacement + 'if (flag) handler = persist; export { handler as action };'),
    [],
  );
});

test('route action auth traces stored Knex chains and CommonJS client factories', () => {
  const target = 'app/routes/notes.ts';
  const factory = "import createKnex from 'knex'; const db = createKnex({});";
  const cjs = "const db = require('knex')({});";
  const remove = "export function action() { const builder = db('notes').where('id', id); builder.del(); }";
  assert.equal(scanRoute(target, factory + remove).length, 1);
  assert.equal(scanRoute(target, factory + remove.replace('.del()', '.delete()')).length, 1);
  assert.equal(scanRoute(target, cjs + "export function action() { db('notes').del(); }").length, 1);
  assert.deepEqual(scanRoute(target, "const db = require('cache')({});" + remove), []);
});

test('route action auth recognizes additional filters on a proven Knex builder', () => {
  const target = 'app/routes/notes.ts';
  const imported = "import createKnex from 'knex'; const db = createKnex({});";
  const route = (filter: string) =>
    imported + 'export function action() { const builder = db("notes").' + filter + '; builder.del(); }';
  assert.equal(scanRoute(target, route('whereRaw(condition)')).length, 1);
  assert.equal(scanRoute(target, route('whereNull("deletedAt").orWhere("active", true)')).length, 1);
  assert.deepEqual(scanRoute(target, route('whereNull("deletedAt")').replace("from 'knex'", "from 'cache'")), []);
});

test('route action auth follows project star exports and proven mutable module handlers', () => {
  const target = 'app/routes/notes.ts';
  const module = 'export function action() { records.updateOne({}); }';
  const files = { 'app/routes/handlers.ts': module };
  const findings = scanRoute(target, "export * from './handlers';", files);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].file.endsWith(target));
  assert.equal(findings[0].line, 1);
  const mutable = 'export let action = () => requireUser(); action = () => records.updateOne({});';
  assert.equal(scanRoute(target, mutable).length, 1);
  assert.deepEqual(
    scanRoute(target, mutable.replace('action = () => records', 'if (flag) action = () => records')),
    [],
  );
});

test('route action auth carries destructuring defaults only when a supplied literal omits the field', () => {
  const target = 'app/routes/notes.ts';
  const helper = 'function prepare({ current = requireUser() }) {}';
  const route = (argument: string) =>
    helper + 'export function action() { prepare(' + argument + '); records.updateOne({}); }';
  assert.deepEqual(scanRoute(target, route('{}')), []);
  assert.deepEqual(scanRoute(target, route('{ current: undefined }')), []);
  assert.equal(scanRoute(target, route('{ current: profile }')).length, 1);
  assert.equal(scanRoute(target, route('{ ...options }')).length, 1);
});

test('route action auth waits for typed asynchronous dependency guards', () => {
  const target = 'app/routes/notes.ts';
  const files = { 'node_modules/route-auth-sdk/index.d.ts': 'export function requireUser(): Promise<void>;' };
  const source =
    "import { requireUser } from 'route-auth-sdk'; export async function action() { requireUser(); records.updateOne({}); }";
  assert.equal(scanRoute(target, source, files).length, 1);
  assert.deepEqual(scanRoute(target, source.replace('{ requireUser();', '{ await requireUser();'), files), []);
});

test('route action auth distinguishes credential predicates from unrelated failures', () => {
  const target = 'app/routes/notes.ts';
  const local = 'function requireUser() { if (maintenanceMode) throw new Error(); }';
  const route = 'export function action() { requireUser(); records.updateOne({}); }';
  assert.equal(scanRoute(target, local + route).length, 1);
  assert.deepEqual(
    scanRoute(
      target,
      local.replace('maintenanceMode', '!sessionAvailable').replace('requireUser', 'auth') +
        route.replace('requireUser', 'auth'),
    ),
    [],
  );
});

test('route action auth only trusts locals evidence in helpers given route locals', () => {
  const target = 'src/routes/notes/+page.server.ts';
  const helper = 'function inspect(locals) { const user = locals.user; }';
  const route = (argument: string) =>
    helper + 'export const actions = { save({ locals }) { inspect(' + argument + '); records.updateOne({}); } };';
  assert.equal(scanRoute(target, route('incomingData')).length, 1);
  assert.equal(scanRoute(target, route('locals.payload')).length, 1);
  assert.deepEqual(scanRoute(target, route('locals')), []);
  assert.deepEqual(scanRoute(target, route('event.locals').replace('save({ locals })', 'save(event)')), []);
});

test('route action auth retains do-loop condition checks after local continue paths', () => {
  const route = (body: string) => 'export function action() { ' + body + ' records.updateOne({}); }';
  const target = 'app/routes/notes.ts';
  assert.deepEqual(scanRoute(target, route('do { if (flag) continue; } while (requireUser());')), []);
  assert.equal(scanRoute(target, route('do { if (flag) continue; break; } while (requireUser());')).length, 1);
  assert.equal(scanRoute(target, route('do { if (flag) continue; requireUser(); } while (ready);')).length, 1);
  assert.equal(
    scanRoute(
      target,
      'export function action() { do { if (flag) continue; requireUser(); } while (records.deleteOne({})); }',
    ).length,
    1,
  );
});

test('route action auth requires missing-credential predicates in local guard helpers including authorize', () => {
  const target = 'app/routes/notes.ts';
  const action = 'export function action() { requireUser(); records.updateOne({}); }';
  assert.equal(scanRoute(target, 'function requireUser() { if (user) throw new Error(); }' + action).length, 1);
  assert.equal(
    scanRoute(target, 'function requireUser() { if (user !== null) throw new Error(); }' + action).length,
    1,
  );
  assert.deepEqual(
    scanRoute(target, 'function requireUser() { if (session === null) throw new Error(); }' + action),
    [],
  );
  assert.deepEqual(
    scanRoute(target, "function requireUser() { if (typeof user === 'undefined') throw new Error(); }" + action),
    [],
  );
  assert.deepEqual(
    scanRoute(
      target,
      'function authorize() { if (!sessionAvailable) throw new Error(); } export function action() { authorize(); records.updateOne({}); }',
    ),
    [],
  );
});

test('route action auth requires await for unknown-returning external auth helpers', () => {
  const target = 'app/routes/notes.ts';
  const files = { 'node_modules/route-auth-sdk/index.d.ts': 'export function requireUser(): unknown;' };
  const source =
    "import { requireUser } from 'route-auth-sdk'; export async function action() { requireUser(); records.updateOne({}); }";
  assert.equal(scanRoute(target, source, files).length, 1);
  assert.deepEqual(scanRoute(target, source.replace('{ requireUser();', '{ await requireUser();'), files), []);
});

test('route action auth recognizes extended Knex filter chains on deletes', () => {
  const target = 'app/routes/notes.ts';
  const imported = "import createKnex from 'knex'; const db = createKnex({});";
  const route = (filter: string) => imported + 'export function action() { db("notes").' + filter + '.del(); }';
  assert.equal(scanRoute(target, route('whereBetween("age", [1, 10])')).length, 1);
  assert.equal(scanRoute(target, route('whereNotIn("id", ids)')).length, 1);
  assert.equal(scanRoute(target, route('whereNot("archived", true).limit(5)')).length, 1);
});

test('route action auth inspects writes inside transaction callbacks', () => {
  const target = 'app/routes/notes.ts';
  const unguarded = [
    "import type { ActionFunctionArgs } from '@remix-run/node';",
    'export async function action({ params }: ActionFunctionArgs) {',
    '  await prisma.$transaction(async (tx) => {',
    '    await tx.note.delete({ where: { id: params.noteId } });',
    '  });',
    '}',
  ].join('\n');
  assert.equal(scanRoute(target, unguarded).length, 1);
  assert.deepEqual(
    scanRoute(
      target,
      unguarded.replace('await prisma.$transaction', 'await requireUser(request); await prisma.$transaction'),
    ),
    [],
  );
});

test('route action auth does not exempt compound webhook management routes', () => {
  const source = remixDelete.replace('AUTH', '');
  assert.equal(scanRoute('app/routes/webhook-settings.ts', source).length, 1);
  assert.equal(scanRoute('app/routes/manage-webhooks.ts', source).length, 1);
  assert.deepEqual(scanRoute('app/routes/webhook.ts', source), []);
  assert.deepEqual(scanRoute('app/routes/webhooks.github.ts', source), []);
  assert.deepEqual(
    scanRoute('src/routes/webhooks/+page.server.ts', svelteKitActions.replace(', ARGS', '').replace('CHECK', '')),
    [],
  );
});

test('route action auth follows equivalent star exports and star-exported middleware', () => {
  const target = 'app/routes/notes.ts';
  const impl = [
    "import type { ActionFunctionArgs } from 'react-router';",
    'export const middleware = [authMiddleware];',
    'export async function action({ params }: ActionFunctionArgs) {',
    '  await prisma.note.delete({ where: { id: params.noteId } });',
    '}',
  ].join('\n');
  const files = {
    'app/routes/impl.ts': impl,
    'app/routes/barrel-a.ts': "export { action, middleware } from './impl';",
    'app/routes/barrel-b.ts': "export { action } from './impl';",
  };
  const findings = scanRoute(target, "export * from './barrel-a'; export * from './barrel-b';", files);
  assert.equal(findings.length, 1);
  assert.match(findings[0].contextualReason ?? '', /middleware/);
});

test('route action auth preserves captured SvelteKit locals across nested no-arg helpers', () => {
  const target = 'src/routes/notes/+page.server.ts';
  const captured = [
    'export const actions = {',
    '  save({ locals }) {',
    "    function check() { if (!locals.user) throw new Error('Unauthorized'); }",
    '    check();',
    '    records.updateOne({});',
    '  },',
    '};',
  ].join('\n');
  assert.deepEqual(scanRoute(target, captured), []);
  const shadowed = captured
    .replace('function check()', 'function check(locals)')
    .replace('check();', 'check(payload);');
  assert.equal(scanRoute(target, shadowed).length, 1);
});

test('route action auth ignores non-invoking project $transaction methods', () => {
  const target = 'app/routes/notes.ts';
  const nonInvoking = [
    'const store = { $transaction(fn) { return fn; } };',
    'const callback = () => { records.updateOne({}); };',
    'export function action() { store.$transaction(callback); }',
  ].join('\n');
  assert.deepEqual(scanRoute(target, nonInvoking), []);
  const guardedInvoking = [
    'const store = { $transaction(fn) { requireUser(); return fn(); } };',
    'const callback = () => { records.updateOne({}); };',
    'export function action() { store.$transaction(callback); }',
  ].join('\n');
  assert.deepEqual(scanRoute(target, guardedInvoking), []);
  const unguardedInvoking = [
    'const store = { $transaction(fn) { return fn(); } };',
    'const callback = () => { records.updateOne({}); };',
    'export function action() { store.$transaction(callback); }',
  ].join('\n');
  assert.equal(scanRoute(target, unguardedInvoking).length, 1);
});

test('route action auth carries loop-body guards into for incrementors without leaking past the loop', () => {
  const target = 'app/routes/notes.ts';
  const route = (body: string) =>
    'function step() { records.updateOne({}); return 1; } export function action() { ' + body + ' }';
  assert.deepEqual(scanRoute(target, route('for (let i = 0; i < 1; i += step()) { requireUser(); }')), []);
  assert.deepEqual(
    scanRoute(target, route('for (let i = 0; i < 1; i += step()) { requireUser(); if (flag) continue; }')),
    [],
  );
  assert.equal(
    scanRoute(target, route('for (let i = 0; i < 1; i += step()) { if (flag) continue; requireUser(); }')).length,
    1,
  );
  assert.equal(scanRoute(target, route('for (let i = 0; i < 1; i++) { requireUser(); } step();')).length, 1);
});

test('route action auth preserves case-expression guards on direct entry only', () => {
  const target = 'app/routes/notes.ts';
  const route = (body: string) => 'export function action() { ' + body + ' }';
  assert.deepEqual(scanRoute(target, route('switch (kind) { case requireUser(): records.updateOne({}); }')), []);
  assert.equal(
    scanRoute(target, route('switch (kind) { case 1: noop(); case requireUser(): records.updateOne({}); }')).length,
    1,
  );
});

test('route action auth retains a do-loop body guard before its first possible jump', () => {
  const route = (body: string) => 'export function action() { ' + body + ' records.updateOne({}); }';
  const target = 'app/routes/notes.ts';
  assert.deepEqual(scanRoute(target, route('do { requireUser(); if (stop) break; continue; } while (ready);')), []);
  assert.equal(scanRoute(target, route('do { if (stop) break; requireUser(); } while (ready);')).length, 1);
  assert.equal(scanRoute(target, route('do { if (skip) continue; requireUser(); } while (ready);')).length, 1);
  assert.deepEqual(
    scanRoute(target, route('do { if (stop) { requireUser(); break; } requireUser(); } while (ready);')),
    [],
  );
  assert.deepEqual(
    scanRoute(target, route('do { requireUser(); switch (kind) { case 1: break; } } while (ready);')),
    [],
  );
  assert.deepEqual(
    scanRoute(
      target,
      route('outer: do { requireUser(); for (let i = 0; i < 1; i++) { continue outer; } } while (ready);'),
    ),
    [],
  );
  assert.equal(scanRoute(target, route('do {} while (isAuthenticated());')).length, 1);
  assert.deepEqual(scanRoute(target, route('do {} while ((requireUser(), isAuthenticated()));')), []);
  assert.equal(
    scanRoute(
      target,
      'function isAuthenticated(): boolean { return false; } export function action() { do {} while (isAuthenticated()); records.updateOne({}); }',
    ).length,
    1,
  );
  assert.deepEqual(
    scanRoute(
      target,
      [
        'declare function isAuthenticated(): boolean;',
        'function checkAccess() { if (!isAuthenticated()) throw new Error(); return false; }',
        'export function action() { do {} while (checkAccess()); records.updateOne({}); }',
      ].join('\n'),
    ),
    [],
  );
  // A break confined to a loop inside the rejection branch still reaches the throw.
  assert.deepEqual(
    scanRoute(
      target,
      [
        'declare function isAuthenticated(): boolean;',
        'function checkAccess() { if (!isAuthenticated()) { do { break; } while (false); throw new Error(); } return false; }',
        'export function action() { do {} while (checkAccess()); records.updateOne({}); }',
      ].join('\n'),
    ),
    [],
  );
  // A switch that rejects on every clause it can enter is a rejection branch too.
  assert.deepEqual(
    scanRoute(
      target,
      [
        'declare function isAuthenticated(): boolean;',
        'declare const reason: string;',
        "function checkAccess() { if (!isAuthenticated()) { switch (reason) { case 'expired': throw new Error('expired'); default: throw new Error('unauthenticated'); } } return false; }",
        'export function action() { do {} while (checkAccess()); records.updateOne({}); }',
      ].join('\n'),
    ),
    [],
  );
  assert.deepEqual(
    scanRoute(
      target,
      [
        'declare function isAuthenticated(): boolean;',
        'declare const reason: string;',
        "function checkAccess() { if (!isAuthenticated()) { switch (reason) { case 'stale': case 'expired': throw new Error('stale'); default: throw new Error('unauthenticated'); } } return false; }",
        'export function action() { do {} while (checkAccess()); records.updateOne({}); }',
      ].join('\n'),
    ),
    [],
  );
  // A switch that can complete normally does not release the condition guard.
  for (const rejection of [
    "switch (reason) { case 'expired': throw new Error('expired'); default: break; }",
    "switch (reason) { case 'expired': throw new Error('expired'); }",
    "switch (reason) { default: { if (flag) break; throw new Error('unauthenticated'); } }",
    "try { switch (reason) { default: throw new Error('unauthenticated'); } } catch (error) { noop(); }",
  ]) {
    assert.equal(
      scanRoute(
        target,
        [
          'declare function isAuthenticated(): boolean;',
          'declare const reason: string;',
          'function noop(): void {}',
          `function checkAccess() { if (!isAuthenticated()) { ${rejection} } return false; }`,
          'export function action() { do {} while (checkAccess()); records.updateOne({}); }',
        ].join('\n'),
      ).length,
      1,
      rejection,
    );
  }
  // A return that can bypass the throw keeps the branch from counting as a rejection.
  assert.equal(
    scanRoute(
      target,
      [
        'declare function isAuthenticated(): boolean;',
        'function checkAccess() { if (!isAuthenticated()) { if (flag) return false; throw new Error(); } return false; }',
        'export function action() { do {} while (checkAccess()); records.updateOne({}); }',
      ].join('\n'),
    ).length,
    1,
  );
  assert.equal(
    scanRoute(
      target,
      [
        'declare function isAuthenticated(): boolean;',
        'function checkAccess() { return isAuthenticated(); }',
        'export function action() { do {} while (checkAccess()); records.updateOne({}); }',
      ].join('\n'),
    ).length,
    1,
  );
  assert.equal(
    scanRoute(
      target,
      [
        'declare function isAuthenticated(): boolean;',
        'const checkAccess = () => isAuthenticated();',
        'export function action() { do {} while (checkAccess()); records.updateOne({}); }',
      ].join('\n'),
    ).length,
    1,
  );
  assert.equal(
    scanRoute(
      target,
      [
        'declare function isAuthenticated(): boolean;',
        'function checkAccess() { const ok = isAuthenticated(); return ok; }',
        'export function action() { do {} while (checkAccess()); records.updateOne({}); }',
      ].join('\n'),
    ).length,
    1,
  );
  assert.equal(
    scanRoute(
      target,
      [
        'declare function isAuthenticated(): boolean;',
        'function checkAccess() { if (!isAuthenticated()) return false; return true; }',
        'export function action() { do {} while (checkAccess()); records.updateOne({}); }',
      ].join('\n'),
    ).length,
    1,
  );
  assert.deepEqual(
    scanRoute(
      target,
      [
        'declare function isAuthenticated(): boolean;',
        'function checkAccess() { if (isAuthenticated()) return false; else throw new Error(); }',
        'export function action() { do {} while (checkAccess()); records.updateOne({}); }',
      ].join('\n'),
    ),
    [],
  );
  assert.deepEqual(
    scanRoute(
      target,
      'function guard() { do { requireUser(); return; } while (false); } export function action() { guard(); records.updateOne({}); }',
    ),
    [],
  );
});

test('route action auth recognizes a do-loop predicate that rejects through try/finally', () => {
  const target = 'app/routes/notes.ts';
  const attempt = (branch: string) =>
    [
      'declare function isAuthenticated(): boolean;',
      'declare function cleanup(): void;',
      'declare const flag: boolean;',
      `function checkAccess() { if (!isAuthenticated()) { ${branch} } return false; }`,
      'export function action() { do {} while (checkAccess()); records.updateOne({}); }',
    ].join('\n');
  // A cleanup-only finally still lets the throw escape, so the branch proves the rejection.
  assert.deepEqual(scanRoute(target, attempt('try { throw new Error(); } finally { cleanup(); }')), []);
  assert.deepEqual(
    scanRoute(target, attempt('try { throw new Error(); } catch { throw new Error(); } finally { cleanup(); }')),
    [],
  );
  // A catch that swallows the throw or a finally that returns completes the branch normally.
  assert.equal(
    scanRoute(target, attempt('try { throw new Error(); } catch { cleanup(); } finally { cleanup(); }')).length,
    1,
  );
  assert.equal(scanRoute(target, attempt('try { throw new Error(); } finally { return false; }')).length, 1);
  assert.equal(scanRoute(target, attempt('try { if (flag) throw new Error(); } finally { cleanup(); }')).length, 1);
});

test('route action auth keeps resolved non-Boolean results out of the Boolean-only name fallback', () => {
  const target = 'app/routes/notes.ts';
  const synchronous = (type: string) =>
    [
      'declare class Session { user: string }',
      `declare function hasSession(): ${type};`,
      'export function action() { do {} while (hasSession()); records.updateOne({}); }',
    ].join('\n');
  // A resolved synchronous non-Boolean result is ordinary evidence, like `getSession()`.
  assert.deepEqual(scanRoute(target, synchronous('Session')), []);
  assert.deepEqual(scanRoute(target, synchronous('Session | undefined')), []);
  assert.equal(scanRoute(target, synchronous('boolean')).length, 1);
  assert.equal(scanRoute(target, synchronous('unknown')).length, 1);
  assert.equal(
    scanRoute(
      target,
      [
        'declare function hasSession(): Promise<boolean>;',
        'export async function action() { do {} while (await hasSession()); records.updateOne({}); }',
      ].join('\n'),
    ).length,
    1,
  );
  assert.equal(
    scanRoute(
      target,
      'declare function hasSession(); export function action() { do {} while (hasSession()); records.updateOne({}); }',
    ).length,
    1,
  );
});

test('route action auth evaluates helper returns after finally runs', () => {
  const target = 'app/routes/notes.ts';
  const guarded =
    'function guard() { try { return; } finally { requireUser(); } } export function action() { guard(); records.updateOne({}); }';
  assert.deepEqual(scanRoute(target, guarded), []);
  assert.equal(scanRoute(target, guarded.replace('finally { requireUser(); }', 'finally {}')).length, 1);
});

test('route action auth snapshots assignment RHS values and ignores named default exports', () => {
  const target = 'app/routes/notes.ts';
  const assigned = [
    'const guarded = () => { requireUser(); records.updateOne({}); };',
    'const unguarded = () => { records.updateOne({}); };',
    'let current = guarded;',
    'let handler;',
    'handler = current;',
    'current = unguarded;',
    'export { handler as action };',
  ].join('\n');
  assert.deepEqual(scanRoute(target, assigned), []);
  const files = { 'app/routes/default-only.ts': 'export default function action() { records.updateOne({}); }' };
  assert.deepEqual(scanRoute(target, "export * from './default-only';", files), []);
});

test('route action auth drops callback bindings for reassigned parameters', () => {
  const target = 'app/routes/notes.ts';
  const reassigned = [
    'function run(fn) {',
    '  fn = () => {};',
    '  return fn();',
    '}',
    'const callback = () => { records.updateOne({}); };',
    'export function action() { run(callback); }',
  ].join('\n');
  assert.deepEqual(scanRoute(target, reassigned), []);
  const unchanged = [
    'function run(fn) {',
    '  return fn();',
    '}',
    'const callback = () => { records.updateOne({}); };',
    'export function action() { run(callback); }',
  ].join('\n');
  assert.equal(scanRoute(target, unchanged).length, 1);

  const authBeforeReassign = [
    'declare function requireUser(): void;',
    'function check() { requireUser(); }',
    'function run(fn) {',
    '  fn();',
    '  fn = () => {};',
    '}',
    'export function action() {',
    '  run(check);',
    '  records.updateOne({});',
    '}',
  ].join('\n');
  assert.deepEqual(scanRoute(target, authBeforeReassign), []);

  const authAfterReassign = [
    'declare function requireUser(): void;',
    'function check() { requireUser(); }',
    'function run(fn) {',
    '  fn = () => {};',
    '  fn();',
    '}',
    'export function action() {',
    '  run(check);',
    '  records.updateOne({});',
    '}',
  ].join('\n');
  assert.equal(scanRoute(target, authAfterReassign).length, 1);

  const branchReassign = [
    'function run(fn, ok) {',
    '  if (ok) { fn = () => {}; }',
    '  return fn();',
    '}',
    'const callback = () => { records.updateOne({}); };',
    'export function action({ request }) { run(callback, request.url.length > 0); }',
  ].join('\n');
  assert.deepEqual(scanRoute(target, branchReassign), []);

  const helperClear = [
    'function run(fn) {',
    '  function clear() { fn = () => {}; }',
    '  clear();',
    '  fn();',
    '}',
    'const callback = () => { records.updateOne({}); };',
    'export function action() { run(callback); }',
  ].join('\n');
  assert.deepEqual(scanRoute(target, helperClear), []);

  const switchCaseLabelReassign = [
    'function run(fn, kind) {',
    '  switch (kind) {',
    '    case ((fn = () => {}), 0):',
    '      break;',
    '    case 1:',
    '      fn();',
    '  }',
    '}',
    'const callback = () => { records.updateOne({}); };',
    'export function action({ request }) { run(callback, request.url.length); }',
  ].join('\n');
  assert.deepEqual(scanRoute(target, switchCaseLabelReassign), []);

  const tryReturnFinally = [
    'function run(fn) {',
    '  try {',
    '    fn = () => {};',
    '    return;',
    '  } finally {',
    '    fn();',
    '  }',
    '}',
    'const callback = () => { records.updateOne({}); };',
    'export function action() { run(callback); }',
  ].join('\n');
  assert.deepEqual(scanRoute(target, tryReturnFinally), []);

  const tryThrowCatch = [
    'function run(fn) {',
    '  try {',
    '    fn = () => {};',
    '    throw 0;',
    '  } catch {',
    '    fn();',
    '  }',
    '}',
    'const callback = () => { records.updateOne({}); };',
    'export function action() { run(callback); }',
  ].join('\n');
  assert.deepEqual(scanRoute(target, tryThrowCatch), []);

  const catchReturnAfterTry = [
    'declare function mayThrow(): void;',
    'function run(fn) {',
    '  try {',
    '    mayThrow();',
    '  } catch {',
    '    fn = () => {};',
    '    return;',
    '  }',
    '  fn();',
    '}',
    'const callback = () => { records.updateOne({}); };',
    'export function action() { run(callback); }',
  ].join('\n');
  assert.equal(scanRoute(target, catchReturnAfterTry).length, 1);

  const catchBeforeReassign = [
    'declare function requireUser(): void;',
    'declare function mayThrow(): void;',
    'function check() { requireUser(); }',
    'function run(fn) {',
    '  try {',
    '    mayThrow();',
    '    fn = () => {};',
    '  } catch {',
    '    fn();',
    '    records.updateOne({});',
    '  }',
    '}',
    'export function action() { run(check); }',
  ].join('\n');
  assert.deepEqual(scanRoute(target, catchBeforeReassign), []);

  const catchReturnBeforeEmptyFinally = [
    'declare function requireUser(): void;',
    'declare function mayThrow(): void;',
    'function check() { requireUser(); }',
    'function run(fn) {',
    '  try {',
    '    mayThrow();',
    '  } catch {',
    '    fn = () => {};',
    '    return;',
    '  } finally {}',
    '  fn();',
    '  records.updateOne({});',
    '}',
    'export function action() { run(check); }',
  ].join('\n');
  assert.deepEqual(scanRoute(target, catchReturnBeforeEmptyFinally), []);

  const catchReturnBeforeReassigningFinally = [
    'declare function requireUser(): void;',
    'declare function mayThrow(): void;',
    'function check() { requireUser(); }',
    'function run(fn) {',
    '  try {',
    '    mayThrow();',
    '  } catch {',
    '    fn = () => {};',
    '    return;',
    '  } finally {',
    '    fn = () => {};',
    '  }',
    '  fn();',
    '  records.updateOne({});',
    '}',
    'export function action() { run(check); }',
  ].join('\n');
  assert.equal(scanRoute(target, catchReturnBeforeReassigningFinally).length, 1);

  const returningBranchInFinally = [
    'declare function requireUser(): void;',
    'declare const stop: boolean;',
    'function check() { requireUser(); }',
    'function run(fn) {',
    '  try {} finally {',
    '    if (stop) {',
    '      fn = () => {};',
    '      return;',
    '    }',
    '  }',
    '  fn();',
    '  records.updateOne({});',
    '}',
    'export function action() { run(check); }',
  ].join('\n');
  assert.deepEqual(scanRoute(target, returningBranchInFinally), []);

  const allReturningBranchesInFinally = [
    'declare const stop: boolean;',
    'function run(fn: () => void) {',
    '  function clear() {',
    '    try {} finally {',
    '      if (stop) { fn = () => {}; return; }',
    '      else { fn = () => {}; return; }',
    '    }',
    '  }',
    '  clear();',
    '  fn();',
    '}',
    'const callback = () => { records.updateOne({}); };',
    'export function action() { run(callback); }',
  ].join('\n');
  assert.deepEqual(scanRoute(target, allReturningBranchesInFinally), []);
});

test('route action auth invalidates destructuring-reassigned callbacks and checks invoked callbacks and constructors', () => {
  const target = 'app/routes/notes.ts';
  const destructured = [
    'declare function requireUser(): void;',
    'function check() { requireUser(); }',
    'function run(fn: () => void) {',
    '  [fn] = [() => {}];',
    '  fn();',
    '  records.updateOne({});',
    '}',
    'export function action() { run(check); }',
  ].join('\n');
  assert.equal(scanRoute(target, destructured).length, 1);

  const objectDestructured = [
    'declare function requireUser(): void;',
    'function check() { requireUser(); }',
    'function run(fn: () => void) {',
    '  ({ fn } = { fn: () => {} });',
    '  fn();',
    '  records.updateOne({});',
    '}',
    'export function action() { run(check); }',
  ].join('\n');
  assert.equal(scanRoute(target, objectDestructured).length, 1);

  const invokedCallback = [
    'export function action() {',
    '  [1, 2].forEach(() => { records.updateOne({}); });',
    '}',
  ].join('\n');
  assert.equal(scanRoute(target, invokedCallback).length, 1);

  const constructorWrite = [
    'class Saver { constructor() { records.updateOne({}); } }',
    'export function action() { new Saver(); }',
  ].join('\n');
  assert.equal(scanRoute(target, constructorWrite).length, 1);
});

test('route action auth rejects unawaited any guards, optional auth calls, and unrelated locals', () => {
  const target = 'app/routes/notes.ts';
  const unawaitedAny = [
    'declare function requireUser(): any;',
    'export async function action() {',
    '  requireUser();',
    '  records.updateOne({});',
    '}',
  ].join('\n');
  assert.equal(scanRoute(target, unawaitedAny).length, 1);

  const optionalAuth = [
    'declare const auth: { requireUser?: () => void } | undefined;',
    'export function action() {',
    '  auth?.requireUser?.();',
    '  records.updateOne({});',
    '}',
  ].join('\n');
  assert.equal(scanRoute(target, optionalAuth).length, 1);

  const svelteTarget = 'src/routes/notes/+page.server.ts';
  const unrelatedLocals = [
    'export const actions = {',
    '  async save({ request }) {',
    '    const locals = await request.json();',
    '    if (locals.user) records.updateOne({});',
    '  },',
    '};',
  ].join('\n');
  assert.equal(scanRoute(svelteTarget, unrelatedLocals).length, 1);

  const unrelatedPayloadLocals = [
    'export const actions = {',
    '  async save({ request }) {',
    '    const payload = await request.json();',
    '    if (payload.locals.user) records.updateOne({});',
    '  },',
    '};',
  ].join('\n');
  assert.equal(scanRoute(svelteTarget, unrelatedPayloadLocals).length, 1);
});

test('SvelteKit unresolved imported spreads stay anchored in the page module', () => {
  const target = 'src/routes/notes/+page.server.ts';
  const route = "import { sharedActions } from './shared.js';\nexport const actions = { ...sharedActions };";
  const shared = '\n'.repeat(200) + 'declare const remote: any;\nexport const sharedActions = { ...remote };';
  const findings = scanRoute(target, route, { 'src/routes/notes/shared.ts': shared });
  assert.equal(findings.length, 1);
  assert.equal(findings[0].line, 2);
  assert.equal(findings[0].column, route.split('\n')[1].indexOf('...') + 1);
  assert.match(findings[0].contextualReason ?? '', /spread/);
});

test('route action auth handles Remix middleware, SvelteKit spreads, compound routes, and budget exhaustion', () => {
  const remixWithMiddleware = [
    "import type { ActionFunctionArgs } from '@remix-run/node';",
    'export const middleware = [authMiddleware];',
    'export async function action({ params }: ActionFunctionArgs) {',
    '  await prisma.note.delete({ where: { id: params.noteId } });',
    '}',
  ].join('\n');
  const remixFindings = scanRoute('app/routes/notes.ts', remixWithMiddleware);
  assert.equal(remixFindings.length, 1);
  assert.equal(remixFindings[0].contextualReason, undefined);

  const svelteTarget = 'src/routes/notes/+page.server.ts';
  const staticSpread = [
    'const commonActions = { save: async () => { records.updateOne({}); } };',
    'export const actions = { ...commonActions };',
  ].join('\n');
  const staticSpreadFindings = scanRoute(svelteTarget, staticSpread);
  assert.equal(staticSpreadFindings.length, 1);
  assert.equal(staticSpreadFindings[0].contextualReason, undefined);

  const unresolvedSpread = [
    'declare const commonActions: Record<string, () => Promise<void>>;',
    'export const actions = { ...commonActions };',
  ].join('\n');
  const unresolvedSpreadFindings = scanRoute(svelteTarget, unresolvedSpread);
  assert.equal(unresolvedSpreadFindings.length, 1);
  assert.match(unresolvedSpreadFindings[0].contextualReason ?? '', /spread/);

  const unguarded = 'export function action() { records.updateOne({}); }';
  assert.equal(scanRoute('app/routes/login-settings.ts', unguarded).length, 1);
  assert.equal(scanRoute('app/routes/invite-settings.ts', unguarded).length, 1);

  const deepChain = Array.from({ length: 20 }, (_, index) => `const a${index + 1} = a${index};`).join('\n');
  const budgetSource = `const a0 = () => {};\n${deepChain}\nexport const action = a20;`;
  const budgetFindings = scanRoute('app/routes/notes.ts', budgetSource);
  assert.equal(budgetFindings.length, 1);
  assert.match(budgetFindings[0].contextualReason ?? '', /budget/);
});

test('handles parenthesis-free constructors, class field initializers, deferred callback isolation, locals aliases, receiver contracts, and spread chains', () => {
  const parenFreeCtor = [
    'class Saver {',
    '  constructor(user = requireUser()) {',
    '    records.updateOne({});',
    '  }',
    '}',
    'export function action() { new Saver; }',
  ].join('\n');
  assert.equal(scanRoute('app/routes/notes.ts', parenFreeCtor).length, 0);

  const fieldInitGuarded = [
    'class Saver {',
    '  session = requireUser();',
    '  constructor() {',
    '    records.updateOne({});',
    '  }',
    '}',
    'export function action() { new Saver(); }',
  ].join('\n');
  assert.equal(scanRoute('app/routes/notes.ts', fieldInitGuarded).length, 0);

  const fieldInitUnguarded = [
    'class Saver {',
    '  label = "x";',
    '  constructor() {',
    '    records.updateOne({});',
    '  }',
    '}',
    'export function action() { new Saver(); }',
  ].join('\n');
  assert.equal(scanRoute('app/routes/notes.ts', fieldInitUnguarded).length, 1);

  const deferredCallbackIsolation = [
    'function check() { requireUser(); }',
    'function run(fn: () => void) {',
    '  Promise.resolve().then(() => { fn = () => {}; });',
    '  fn();',
    '  records.updateOne({});',
    '}',
    'export function action() { run(check); }',
  ].join('\n');
  assert.equal(scanRoute('app/routes/notes.ts', deferredCallbackIsolation).length, 0);

  const localsAliasGuarded = [
    'export const actions = {',
    '  save(event: { locals: { user?: { id: string } } }) {',
    '    const locals = event.locals;',
    "    if (!locals.user) throw new Error('Unauthorized');",
    '    records.updateOne({});',
    '  },',
    '};',
  ].join('\n');
  assert.equal(scanRoute('src/routes/notes/+page.server.ts', localsAliasGuarded).length, 0);

  const jsonLocalsShadow = [
    'export const actions = {',
    '  async save({ request }: { request: Request }) {',
    '    const locals = await request.json();',
    "    if (!locals.user) throw new Error('Unauthorized');",
    '    records.updateOne({});',
    '  },',
    '};',
  ].join('\n');
  assert.equal(scanRoute('src/routes/notes/+page.server.ts', jsonLocalsShadow).length, 1);

  const deferredMethodMap = [
    'class Deferred { map(fn: () => void) { return fn; } }',
    'const deferred = new Deferred();',
    'const write = () => { records.updateOne({}); };',
    'export function action() { deferred.map(write); }',
  ].join('\n');
  assert.equal(scanRoute('app/routes/notes.ts', deferredMethodMap).length, 0);

  const arrayMethodMap = ['export function action() {', '  [1, 2].map(() => { records.updateOne({}); });', '}'].join(
    '\n',
  );
  assert.equal(scanRoute('app/routes/notes.ts', arrayMethodMap).length, 1);

  const repeatedSpreadRestoresGuard = [
    'const common = { save: () => { requireUser(); records.updateOne({}); } };',
    'const override = { save: () => { records.updateOne({}); } };',
    'export const actions = { ...common, ...override, ...common };',
  ].join('\n');
  assert.equal(scanRoute('src/routes/notes/+page.server.ts', repeatedSpreadRestoresGuard).length, 0);

  const spreadChain = Array.from({ length: 20 }, (_, index) => `const s${index + 1} = { ...s${index} };`).join('\n');
  const spreadBudgetSource = `const s0 = { save: () => {} };\n${spreadChain}\nexport const actions = s20;`;
  const spreadBudgetFindings = scanRoute('src/routes/notes/+page.server.ts', spreadBudgetSource);
  assert.equal(spreadBudgetFindings.length, 1);
  assert.match(spreadBudgetFindings[0].contextualReason ?? '', /budget/);
});

test('route action auth bounds locals alias chains, deduplicates cached spreads, and marks pre-truncation entries uncertain', () => {
  const svelteTarget = 'src/routes/notes/+page.server.ts';

  const localsChain = Array.from({ length: 24 }, (_, index) => `    const a${index + 1} = a${index};`).join('\n');
  const localsBudgetSource = [
    'export const actions = {',
    '  save(event: { locals: { user?: { id: string } } }) {',
    '    const a0 = event.locals;',
    localsChain,
    "    if (!a24.user) throw new Error('Unauthorized');",
    '    records.updateOne({});',
    '  },',
    '};',
  ].join('\n');
  const localsBudgetFindings = scanRoute(svelteTarget, localsBudgetSource);
  assert.equal(localsBudgetFindings.length, 1);
  assert.match(localsBudgetFindings[0].contextualReason ?? '', /budget/);

  const repeatedSpreads = Array.from(
    { length: 12 },
    (_, index) => `const s${index + 1} = { ...s${index}, ...s${index}, ...s${index} };`,
  ).join('\n');
  const repeatedSpreadSource = [
    'declare const external: Record<string, () => Promise<void>>;',
    'const s0 = { ...external };',
    repeatedSpreads,
    'export const actions = s12;',
  ].join('\n');
  const repeatedSpreadFindings = scanRoute(svelteTarget, repeatedSpreadSource);
  assert.equal(repeatedSpreadFindings.length, 1);
  assert.match(repeatedSpreadFindings[0].contextualReason ?? '', /spread/);

  const deepSpreads = Array.from({ length: 16 }, (_, index) => `const s${index + 1} = { ...s${index} };`).join('\n');
  const truncatedOverrideSource = [
    'const guarded = () => { requireUser(); records.updateOne({}); };',
    'const unsafe = () => { records.updateOne({}); };',
    'const s0 = { save: guarded };',
    deepSpreads,
    'export const actions = { save: unsafe, ...s16, extra: () => { records.updateOne({}); } };',
  ].join('\n');
  const truncatedOverrideFindings = scanRoute(svelteTarget, truncatedOverrideSource);
  const definiteFindings = truncatedOverrideFindings.filter((finding) => finding.contextualReason === undefined);
  const budgetFindings = truncatedOverrideFindings.filter((finding) => /budget/.test(finding.contextualReason ?? ''));
  assert.equal(definiteFindings.length, 1);
  assert.ok(budgetFindings.length >= 1);

  const explicitPostSpreadOverride = [
    'const guarded = () => { requireUser(); records.updateOne({}); };',
    'const unsafe = () => { records.updateOne({}); };',
    'const s0 = { save: unsafe };',
    deepSpreads,
    'export const actions = { save: unsafe, ...s16, save: guarded };',
  ].join('\n');
  const postOverrideFindings = scanRoute(svelteTarget, explicitPostSpreadOverride);
  assert.equal(postOverrideFindings.filter((finding) => finding.contextualReason === undefined).length, 0);
  assert.equal(postOverrideFindings.length, 1);
  assert.match(postOverrideFindings[0].contextualReason ?? '', /budget/);

  const repeatedTruncatedSpreads = Array.from(
    { length: 17 },
    (_, index) => `const s${index + 1} = { ...s${index}, ...s${index}, ...s${index} };`,
  ).join('\n');
  const repeatedTruncatedSource = [
    'const s0 = { save: () => { records.updateOne({}); } };',
    repeatedTruncatedSpreads,
    'export const actions = s17;',
  ].join('\n');
  const repeatedTruncatedFindings = scanRoute(svelteTarget, repeatedTruncatedSource);
  assert.equal(repeatedTruncatedFindings.length, 1);
  assert.match(repeatedTruncatedFindings[0].contextualReason ?? '', /budget/);

  const repeatedTruncatedOverrideSource = [
    'const guarded = () => { requireUser(); records.updateOne({}); };',
    'const unsafe = () => { records.updateOne({}); };',
    'const s0 = { save: unsafe };',
    repeatedTruncatedSpreads,
    'export const actions = { pre: unsafe, ...s17, ...s17, pre: guarded, extra: () => { records.updateOne({}); } };',
  ].join('\n');
  const repeatedTruncatedOverrideFindings = scanRoute(svelteTarget, repeatedTruncatedOverrideSource);
  assert.equal(repeatedTruncatedOverrideFindings.filter((finding) => finding.contextualReason === undefined).length, 1);
  assert.ok(repeatedTruncatedOverrideFindings.some((finding) => /budget/.test(finding.contextualReason ?? '')));
});
