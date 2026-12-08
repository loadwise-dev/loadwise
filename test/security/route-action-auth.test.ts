import { test } from 'node:test';
import assert from 'node:assert/strict';
import { withProgram } from '../performance/helpers.js';
import { collectPhase5SecurityFindings } from '../../lib/security/phase5-rules.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';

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

test('server-action-missing-auth: allows a React Router action behind route middleware', () => {
  const withMiddleware = reactRouterUpdate.replace('MIDDLEWARE', 'export const middleware = [authMiddleware];');
  assert.deepEqual(scanRoute('src/routes/todo.ts', withMiddleware), []);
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
