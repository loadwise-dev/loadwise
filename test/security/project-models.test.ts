import assert from 'node:assert/strict';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { test, type TestContext } from 'node:test';
import { tempProject } from '../shared/temp-project.js';
import { executable } from '../../lib/performance/engine/native-runtime.js';
import type { Finding } from '../../lib/shared/types.js';
import { reviewFirstOptInConfig, withReviewFirstOptIn } from '../shared/show-review-first.js';

const optIn: { rules: Record<string, string> } = JSON.parse(reviewFirstOptInConfig);

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

// Helper names avoid the words the rules already read as a guard or a limiter (valid, allow, safe,
// limit, auth, session), so every finding below is visible until a declaration covers it.
const urls = [
  'export function toTenantPath(target: string): string { return target.trim(); }',
  'export function isTenantTarget(target: string): boolean { return target.length > 0; }',
  "export function expectTenantTarget(target: string): void { if (!target.length) throw new Error('blocked'); }",
  'export function escapeMarkup(text: string): string { return text.trim(); }',
  'export async function isListedTarget(target: string): Promise<boolean> { return target.length > 0; }',
  "export async function expectListedTarget(target: string): Promise<void> { if (!target.length) throw new Error('blocked'); }",
  'export function isKnownTarget(target: string): boolean | Promise<boolean> { return target.length > 0; }',
  'export class UrlPolicy { clean(target: string): string { return target.trim(); } }',
  'export function isScopedTarget(scope: string, target: string, ...extra: string[]): boolean { return scope.length > 0 && target.length > 0; }',
].join('\n');

const middleware = [
  'export function attemptsGuard(req: any, res: any, next: () => void) { next(); }',
  'export function originCheck(req: any, res: any, next: () => void) { next(); }',
  'export async function loadViewer(request: unknown) { return request; }',
  'export function checkViewer(request: unknown): boolean | Promise<boolean> { return !!request; }',
].join('\n');

const routes = [
  "import express from 'express';",
  "import session from 'express-session';",
  "import { toTenantPath as clean, isTenantTarget, expectTenantTarget, UrlPolicy } from './lib';",
  "import * as urls from './lib/urls';",
  "import { attemptsGuard, originCheck } from './lib/middleware';",
  "import { matchesBlocklist } from '@team/security';",
  'const app = express();',
  'const handler = (req: any, res: any) => res.end();',
  'declare function save(body: unknown): void;',
  // 10: a sanitizer imported under another name through a barrel.
  "app.get('/a', (req: any, res: any) => { res.redirect(clean(req.query.next)); });",
  // 11: a validator that returns true for a safe value.
  "app.get('/b', (req: any, res: any) => { const target = req.query.next; if (!isTenantTarget(target)) return res.end(); res.redirect(target); });",
  // 12: a validator that throws on an unsafe value.
  "app.get('/c', (req: any, res: any) => { const target = req.query.next; expectTenantTarget(target); res.redirect(target); });",
  // 13: one part of the value goes around the sanitizer.
  "app.get('/d', (req: any, res: any) => { res.redirect(urls.toTenantPath(req.query.a) + req.query.b); });",
  // 14: a method of a declared class.
  "app.get('/e', (req: any, res: any) => { const policy = new UrlPolicy(); res.redirect(policy.clean(req.query.next)); });",
  // 15: the validator checks another value.
  "app.get('/f', (req: any, res: any) => { const target = req.query.next; if (isTenantTarget(req.query.other)) res.redirect(target); });",
  // 16-17: a local function that only shares the declared name.
  'function toTenantPath(target: string) { return target.trim(); }',
  "app.get('/g', (req: any, res: any) => { res.redirect(toTenantPath(req.query.next)); });",
  // 18: a sanitizer declared for redirects does not cover a request URL.
  "app.get('/h', async (req: any, res: any) => { res.json(await fetch(clean(req.query.url))); });",
  // 19: a validator that returns false for a safe value, imported from a package that is not installed.
  "app.get('/i', async (req: any, res: any) => { const url = req.query.url; if (matchesBlocklist(url)) return res.end(); res.json(await fetch(url)); });",
  // 20: the same validator, used on the branch it rejects.
  "app.get('/j', async (req: any, res: any) => { const url = req.query.url; if (!matchesBlocklist(url)) return res.end(); res.json(await fetch(url)); });",
  // 21: the validated variable is assigned again before the sink.
  "app.get('/k', (req: any, res: any) => { let target = req.query.next; if (!isTenantTarget(target)) return res.end(); target = req.query.other; res.redirect(target); });",
  // 22-23: the sink sits in a helper and each caller passes a sanitized value.
  'function leave(res: any, target: string) { res.redirect(target); }',
  "app.get('/l', (req: any, res: any) => { leave(res, clean(req.query.next)); });",
  // 24-25: a declared rate limiter in the route, and a route without one on an app that mounts none.
  "app.post('/login', attemptsGuard, handler);",
  "app.post('/signup', handler);",
  // 26-28: a declared CSRF protection in the route, and a route without one.
  "app.use(session({ secret: 'x', cookie: {} }));",
  "app.post('/transfer', originCheck, (req: any, res: any) => { if (!req.cookies.session) return res.sendStatus(401); save(req.body); });",
  "app.post('/close', (req: any, res: any) => { if (!req.cookies.session) return res.sendStatus(401); save(req.body); });",
].join('\n');

const adminRouter = [
  "import express from 'express';",
  'export const adminRouter = express.Router();',
  'const handler = (req: any, res: any) => res.end();',
  // 4: the limiter is mounted in another file.
  "adminRouter.post('/reset-password', handler);",
].join('\n');

function adminApp(mount: string) {
  return [
    "import express from 'express';",
    "import { attemptsGuard as guard } from './lib/middleware';",
    "import { adminRouter } from './admin-router';",
    'const admin = express();',
    mount,
  ].join('\n');
}

const deleteNote = 'await prisma.note.delete({ where: { id: params.noteId } });';

function remixAction(...body: string[]) {
  return [
    "import { redirect } from '@remix-run/node';",
    "import { loadViewer as viewer, checkViewer } from '../../src/lib/middleware';",
    'declare const prisma: any;',
    'export async function action({ request, params }: any) {',
    ...body.map((statement) => `  ${statement}`),
    "  return redirect('/notes');",
    '}',
  ].join('\n');
}

// The authentication check runs before the action's own work on every path, or it does not.
const checkedActions = {
  notes: ['await viewer(request);', deleteNote],
  reads: ['const form = await request.formData();', 'await viewer(request);', deleteNote],
  exits: ['if (params.noteId) { await viewer(request); } else { return null; }', deleteNote],
  chained: [`return viewer(request).then(() => ${deleteNote.replace('await ', '').replace(';', '')});`],
};
const uncheckedActions = {
  tags: [deleteNote],
  after: [deleteNote, 'await viewer(request);'],
  branch: ["if (params.preview === '1') await viewer(request);", deleteNote],
  mention: ['const checks = { viewer };', deleteNote],
  swallowed: ['try { await viewer(request); } catch {}', deleteNote],
  // The check returns a promise: without `await` the delete runs before it has decided anything.
  floating: ['viewer(request);', deleteNote],
  // A check that may return a promise is no more finished than one that always does.
  maybeFloating: ['checkViewer(request);', deleteNote],
  // `finally` runs the delete whether the check passed or rejected.
  settled: [`return viewer(request).finally(() => ${deleteNote.replace('await ', '').replace(';', '')});`],
};

/** One route per case: the source, and the line each case is on. */
function routeCases(header: readonly string[], cases: Record<string, string>) {
  const names = Object.keys(cases);
  const source = [...header, ...names.map((name) => cases[name])].join('\n');
  return { source, line: (name: string) => header.length + names.indexOf(name) + 1 };
}

const get = (name: string, body: string) => `app.get('/${name}', async (req: any, res: any) => { ${body} });`;
const sanitizedParts = 'const parts = [clean(req.query.a)];';
const sanitizedField = 'const target = { u: clean(req.query.a) };';
const validated = 'const target = req.query.next; if (!isTenantTarget(target)) return res.end();';

// A value that reaches the sink as the declared function left it stays covered.
const intactValues = {
  list: get('list', `${sanitizedParts} res.redirect(parts.join('/'));`),
  field: get('field', `${sanitizedField} res.redirect(target.u);`),
  text: get('text', 'res.redirect(`${String(clean(req.query.a))}?from=mail`);'),
};
// A value changed or transformed after the declared function is not what was declared safe.
const changedValues = {
  push: get('push', `${sanitizedParts} parts.push(req.query.b); res.redirect(parts.join(''));`),
  fieldWrite: get('field-write', `${sanitizedField} target.u = req.query.b; res.redirect(target.u);`),
  indexWrite: get('index-write', `${sanitizedParts} parts[0] = req.query.b; res.redirect(parts.join(''));`),
  assign: get('assign', `${sanitizedField} Object.assign(target, { u: req.query.b }); res.redirect(target.u);`),
  spread: get('spread', `${sanitizedParts} const all = [...parts]; all.push(req.query.b); res.redirect(all.join(''));`),
  handedOver: get('handed-over', `${sanitizedParts} note(parts); res.redirect(parts.join(''));`),
  decoded: get('decoded', 'res.redirect(decodeURIComponent(clean(req.query.a)));'),
  unescaped: get('unescaped', 'res.redirect(unescape(clean(req.query.a)));'),
  decodedAfterCheck: get('decoded-after-check', `${validated} res.redirect(decodeURIComponent(target));`),
  callback: get('callback', "res.redirect(clean(req.query.a).replace('x', () => req.query.b));"),
  parsedUrl: get(
    'parsed-url',
    'const url = new URL(clean(req.query.a)); url.host = req.query.h; res.redirect(url.href);',
  ),
  base64: get('base64', "res.redirect(Buffer.from(clean(req.query.a), 'base64').toString());"),
  parsedJson: get('parsed-json', 'res.redirect(JSON.parse(clean(req.query.a)));'),
  resultField: get('result-field', 'res.redirect((clean(req.query.a) as any).original);'),
  changedAfterCheck: get('changed-after-check', `${validated} target.push(req.query.b); res.redirect(target);`),
  handedOverAfterCheck: get('handed-over-after-check', `${validated} note(target); res.redirect(target);`),
  // A checked string field is not a stable binding: the object holding it can be handed to code that rewrites it.
  fieldHandedOverAfterCheck: get(
    'field-handed-over-after-check',
    'const options = { x: req.query.next as string }; if (!isTenantTarget(options.x)) return res.end(); note(options); res.redirect(options.x);',
  ),
};
// A validator that returns a promise decides nothing until it is awaited.
const unchecked = 'const target = req.query.next;';
const awaitedChecks = {
  awaitedCheck: get(
    'awaited-check',
    `${unchecked} if (!(await isListedTarget(target))) return res.end(); res.redirect(target);`,
  ),
  awaitedAssert: get('awaited-assert', `${unchecked} await expectListedTarget(target); res.redirect(target);`),
};
const pendingChecks = {
  pendingCheck: get(
    'pending-check',
    `${unchecked} if (!isListedTarget(target)) return res.end(); res.redirect(target);`,
  ),
  pendingAssert: get('pending-assert', `${unchecked} expectListedTarget(target); res.redirect(target);`),
  // Only sometimes a promise is still undecided when the redirect runs.
  maybePendingCheck: get(
    'maybe-pending-check',
    `${unchecked} if (!isKnownTarget(target)) return res.end(); res.redirect(target);`,
  ),
};
const syncChecks = {
  syncCheck: get('sync-check', `${unchecked} if (!isTenantTarget(target)) return res.end(); res.redirect(target);`),
  fieldCheck: get(
    'field-check',
    'const options = { x: req.query.next as string }; if (!isTenantTarget(options.x)) return res.end(); res.redirect(options.x);',
  ),
};
// `isScopedTarget` validates its second run-time argument, wherever spreads and repeats put the value.
const scopedChecks = {
  repeated: get(
    'repeated',
    `${unchecked} if (!isScopedTarget(target, target)) return res.end(); res.redirect(target);`,
  ),
  spreadBefore: get(
    'spread-before',
    `${unchecked} if (!isScopedTarget(...['tenant'], target)) return res.end(); res.redirect(target);`,
  ),
};
const misplacedChecks = {
  shiftedBySpread: get(
    'shifted-by-spread',
    `${unchecked} if (!isScopedTarget(...['tenant', 'team'], target)) return res.end(); res.redirect(target);`,
  ),
  unknownSpread: get(
    'unknown-spread',
    `${unchecked} const scopes: string[] = []; if (!isScopedTarget(...scopes, target)) return res.end(); res.redirect(target);`,
  ),
};
const values = routeCases(
  [
    "import express from 'express';",
    "import { toTenantPath as clean, isTenantTarget, isListedTarget, expectListedTarget, isKnownTarget, isScopedTarget } from './lib';",
    'const app = express();',
    'declare function note(value: unknown): void;',
  ],
  {
    ...intactValues,
    ...changedValues,
    ...awaitedChecks,
    ...pendingChecks,
    ...syncChecks,
    ...scopedChecks,
    ...misplacedChecks,
  },
);

const guardCall = 'await attemptsGuard(req, res, () => {});';
const post = (path: string, body: string) => `app.post('/${path}', async (req: any, res: any) => { ${body} });`;
const limitedRoutes = {
  ahead: "app.post('/login', attemptsGuard, handler);",
  called: post('reset-password', `${guardCall} res.end();`),
};
const unlimitedRoutes = {
  behind: "app.post('/signin', handler, attemptsGuard);",
  // The first handler may already have done the work by the time the second one calls the limiter.
  laterHandler: `app.post('/sign-up', handler, async (req: any, res: any) => { ${guardCall} res.end(); });`,
  mention: post('register', 'note({ attemptsGuard }); res.end();'),
  branch: post('forgot-password', `if (req.query.slow) ${guardCall} res.end();`),
};
const limits = routeCases(
  [
    "import express from 'express';",
    "import { attemptsGuard } from './lib/middleware';",
    'const app = express();',
    'declare function note(value: unknown): void;',
    'const handler = (req: any, res: any) => res.end();',
  ],
  { ...limitedRoutes, ...unlimitedRoutes },
);

// A named Hono handler reads the request through a parameter only the rule's own model knows.
const page = [
  "import { Hono } from 'hono';",
  "import { escapeMarkup } from './lib';",
  'const app = new Hono();',
  "function mixed(c) { return c.html(`<p>${escapeMarkup(c.req.query('b'))}${c.req.query('a')}</p>`); }",
  "function escaped(c) { return c.html(`<p>${escapeMarkup(c.req.query('b'))}</p>`); }",
  "app.get('/mixed', mixed);",
  "app.get('/escaped', escaped);",
].join('\n');

const models = {
  sanitizers: [
    // Declared at the barrel that re-exports it.
    { module: './src/lib', export: 'toTenantPath', kinds: ['redirect'] },
    { module: './src/lib/urls', export: 'UrlPolicy', method: 'clean', kinds: ['redirect'] },
    { module: './src/lib/urls', export: 'escapeMarkup', kinds: ['html'] },
  ],
  validators: [
    { module: './src/lib/urls.ts', export: 'isTenantTarget', kinds: ['redirect'] },
    { module: './src/lib/urls', export: 'expectTenantTarget', kinds: ['redirect'], safeWhen: 'returns' },
    { module: '@team/security', export: 'matchesBlocklist', kinds: ['url'], safeWhen: false },
    { module: './src/lib/urls', export: 'isListedTarget', kinds: ['redirect'] },
    { module: './src/lib/urls', export: 'expectListedTarget', kinds: ['redirect'], safeWhen: 'returns' },
    { module: './src/lib/urls', export: 'isKnownTarget', kinds: ['redirect'] },
    { module: './src/lib/urls', export: 'isScopedTarget', kinds: ['redirect'], argument: 1 },
  ],
  rateLimiters: [{ module: './src/lib/middleware', export: 'attemptsGuard' }],
  csrfProtections: [{ module: './src/lib/middleware', export: 'originCheck' }],
  authChecks: [
    { module: './src/lib/middleware', export: 'loadViewer' },
    { module: './src/lib/middleware', export: 'checkViewer' },
  ],
};

function run(root: string, ...args: string[]) {
  return spawnSync(process.execPath, [bin, ...args], { cwd: root, encoding: 'utf8', windowsHide: true });
}

function modelledProject(context: TestContext, extraFiles: Record<string, string> = {}) {
  return optedInProject(context, {
    ...extraFiles,
    'src/lib/urls.ts': urls,
    'src/lib/middleware.ts': middleware,
    'src/lib/index.ts': "export * from './urls';\n",
    'src/routes.ts': routes,
    'src/admin-router.ts': adminRouter,
    'src/values.ts': values.source,
    'src/limits.ts': limits.source,
    'src/page.ts': page,
    ...Object.fromEntries(
      Object.entries({ ...checkedActions, ...uncheckedActions }).map(([name, body]) => [
        `app/routes/${name}.ts`,
        remixAction(...body),
      ]),
    ),
    'tsconfig.json': JSON.stringify({
      compilerOptions: { strict: true, types: [] },
      include: ['src/**/*.ts', 'app/**/*.ts'],
    }),
    // The opt-in shows the rules hidden by default, so only the models decide what is contextual.
    'models.json': JSON.stringify({ ...optIn, security: { models } }),
    'empty.json': JSON.stringify({ ...optIn, security: { models: { sanitizers: [], rateLimiters: [] } } }),
  });
}

function scan(root: string, engine: string, ...args: string[]) {
  const result = run(root, 'sec', '--json', '--engine', engine, ...args);
  assert.equal(result.status, 1, result.stderr);
  const findings: Finding[] = JSON.parse(result.stdout).findings;
  return { stdout: result.stdout, findings };
}

function reasonAt(findings: Finding[], file: string, line: number, ruleId: string) {
  const finding = findings.find(
    (candidate) => candidate.file === file && candidate.line === line && candidate.ruleId === ruleId,
  );
  assert.ok(finding, `${ruleId} is reported at ${file}:${line}`);
  return finding.contextualReason ?? '';
}

const declaredReason = /security\.models\./;

function checkDeclarations(context: TestContext, engine: string) {
  const root = modelledProject(context);
  const baseline = scan(root, engine, '--include-contextual');
  const configured = scan(root, engine, '--include-contextual', '--loadwise-config', 'models.json');
  const identity = ({ file, line, column, ruleId, message }: Finding) => ({ file, line, column, ruleId, message });

  // A declaration only gives an existing finding a reason: the same findings are reported either way.
  assert.deepEqual(configured.findings.map(identity), baseline.findings.map(identity));
  assert.ok(!baseline.findings.some(({ contextualReason }) => declaredReason.test(contextualReason ?? '')));

  const redirect = (line: number) => reasonAt(configured.findings, 'src/routes.ts', line, 'open-redirect');
  assert.match(
    redirect(10),
    /passes through \.\/src\/lib#toTenantPath at src\/routes\.ts:10.*sanitizers\[0\].*`redirect`/,
  );
  assert.match(redirect(11), /checked by \.\/src\/lib\/urls\.ts#isTenantTarget at src\/routes\.ts:11.*validators\[0\]/);
  assert.match(redirect(12), /checked by \.\/src\/lib\/urls#expectTenantTarget.*validators\[1\]/);
  assert.match(redirect(14), /passes through \.\/src\/lib\/urls#UrlPolicy\.clean.*sanitizers\[1\]/);
  // The sink is in `leave`; the reason points at the call site that sanitizes the value.
  assert.match(redirect(22), /passes through \.\/src\/lib#toTenantPath at src\/routes\.ts:23/);
  for (const uncovered of [13, 15, 17, 21]) assert.equal(redirect(uncovered), '', `line ${uncovered} stays visible`);

  const requestUrl = (line: number) => reasonAt(configured.findings, 'src/routes.ts', line, 'ssrf-request-url');
  assert.match(requestUrl(19), /checked by @team\/security#matchesBlocklist.*validators\[2\].*`url`/);
  assert.equal(requestUrl(18), '', 'a redirect sanitizer does not cover a request URL');
  assert.equal(requestUrl(20), '', 'the rejected branch is not covered');

  const limited = (file: string, line: number) =>
    reasonAt(configured.findings, file, line, 'auth-route-without-rate-limit');
  assert.match(
    limited('src/routes.ts', 24),
    /#attemptsGuard, which security\.models\.rateLimiters\[0\] declares as a rate limiter, is applied to this route at src\/routes\.ts:24/,
  );
  // Nothing mounts the limiter, so routes that do not name it keep the rule's own reason.
  assert.doesNotMatch(limited('src/routes.ts', 25), declaredReason);
  assert.doesNotMatch(limited('src/admin-router.ts', 4), declaredReason);

  const csrf = (line: number) =>
    reasonAt(configured.findings, 'src/routes.ts', line, 'express-cookie-auth-missing-csrf');
  assert.match(csrf(27), /#originCheck, which security\.models\.csrfProtections\[0\] declares as a CSRF protection/);
  assert.equal(csrf(28), '');

  const action = (name: string) =>
    reasonAt(configured.findings, `app/routes/${name}.ts`, 4, 'server-action-missing-auth');
  assert.match(
    action('notes'),
    /#loadViewer, which security\.models\.authChecks\[0\] declares as an authentication check, is applied to this route at app\/routes\/notes\.ts:5/,
  );
  for (const name of Object.keys(checkedActions)) assert.match(action(name), /authChecks\[0\]/, name);
  for (const name of Object.keys(uncheckedActions)) assert.equal(action(name), '', `${name} stays visible`);

  const value = (name: string) => reasonAt(configured.findings, 'src/values.ts', values.line(name), 'open-redirect');
  for (const name of Object.keys(intactValues)) assert.match(value(name), /sanitizers\[0\]/, name);
  for (const name of Object.keys(changedValues)) assert.equal(value(name), '', `${name} stays visible`);
  for (const name of Object.keys(awaitedChecks)) assert.match(value(name), /checked by .*validators\[[34]\]/, name);
  for (const name of Object.keys(pendingChecks)) assert.equal(value(name), '', `${name} stays visible`);
  for (const name of Object.keys(syncChecks)) assert.match(value(name), /checked by .*validators\[0\]/, name);
  for (const name of Object.keys(scopedChecks)) assert.match(value(name), /checked by .*validators\[6\]/, name);
  for (const name of Object.keys(misplacedChecks)) assert.equal(value(name), '', `${name} stays visible`);

  const route = (name: string) => limited('src/limits.ts', limits.line(name));
  for (const name of Object.keys(limitedRoutes))
    assert.match(route(name), /rateLimiters\[0\].*is applied to this route/, name);
  for (const name of Object.keys(unlimitedRoutes)) assert.doesNotMatch(route(name), declaredReason, name);

  const markup = (line: number) => reasonAt(configured.findings, 'src/page.ts', line, 'reflected-xss-response');
  assert.doesNotMatch(markup(4), declaredReason, 'a part beside the escaped one is still request data');
  assert.match(markup(5), /passes through \.\/src\/lib\/urls#escapeMarkup.*sanitizers\[2\].*`html`/);

  // Covered findings leave the default output and stay available with --include-contextual.
  const visible = scan(root, engine, '--loadwise-config', 'models.json').findings;
  const visibleRedirects = visible
    .filter(({ file, ruleId }) => file === 'src/routes.ts' && ruleId === 'open-redirect')
    .map(({ line }) => line);
  assert.deepEqual(
    visibleRedirects.sort((first, second) => Number(first) - Number(second)),
    [13, 15, 17, 21],
  );

  // No declarations, no difference: the report is the same text as without the section.
  assert.equal(scan(root, engine, '--include-contextual', '--loadwise-config', 'empty.json').stdout, baseline.stdout);
}

for (const engine of ['js', 'native']) {
  test(`declared project models move covered findings to the contextual list (${engine})`, (context) => {
    if (engine === 'native') {
      try {
        executable();
      } catch {
        context.skip('Optional native compiler unavailable');
        return;
      }
    }
    checkDeclarations(context, engine);
  });
}

test('a declared limiter mounted in another file covers routes, through unified check', (context) => {
  const root = modelledProject(context, { 'src/admin-app.ts': adminApp('admin.use(guard, adminRouter);') });
  const result = run(root, 'check', '--only', 'sec', '--json', '--include-contextual', '--config', 'models.json');
  assert.notEqual(result.status, 2, result.stderr);
  const findings: Finding[] = JSON.parse(result.stdout).security.findings;
  assert.match(reasonAt(findings, 'src/routes.ts', 10, 'open-redirect'), /security\.models\.sanitizers\[0\]/);
  assert.match(
    reasonAt(findings, 'src/admin-router.ts', 4, 'auth-route-without-rate-limit'),
    /rateLimiters\[0\] declares as a rate limiter, is mounted at src\/admin-app\.ts:5; confirm that it runs before this route/,
  );
});

test('a declared limiter mounted on one path covers no route', (context) => {
  const root = modelledProject(context, { 'src/admin-app.ts': adminApp("admin.use('/admin', guard, adminRouter);") });
  const result = run(root, 'sec', '--json', '--include-contextual', '--loadwise-config', 'models.json');
  const findings: Finding[] = JSON.parse(result.stdout).findings;
  assert.doesNotMatch(reasonAt(findings, 'src/admin-router.ts', 4, 'auth-route-without-rate-limit'), declaredReason);
});

for (const [name, mount] of Object.entries({
  'a computed path': 'declare function adminPrefix(): string;\nadmin.use(adminPrefix(), guard, adminRouter);',
  'a prefix held in an options variable':
    "const options = { prefix: '/admin' };\n(admin as any).register(guard, options);",
})) {
  test(`a declared limiter mounted on ${name} covers no route`, (context) => {
    const root = modelledProject(context, { 'src/admin-app.ts': adminApp(mount) });
    const result = run(root, 'sec', '--json', '--include-contextual', '--loadwise-config', 'models.json');
    const findings: Finding[] = JSON.parse(result.stdout).findings;
    assert.doesNotMatch(reasonAt(findings, 'src/admin-router.ts', 4, 'auth-route-without-rate-limit'), declaredReason);
  });
}

test('a declared limiter mounted after a route in the same file does not cover it', (context) => {
  // Express runs middleware in the order it is registered.
  const lateMount = [
    "import express from 'express';",
    "import { attemptsGuard } from './lib/middleware';",
    'const app = express();',
    "app.post('/login', (req: any, res: any) => res.end());",
    'app.use(attemptsGuard);',
    "app.post('/signin', (req: any, res: any) => res.end());",
  ].join('\n');
  const root = modelledProject(context, { 'src/late.ts': lateMount });
  const result = run(root, 'sec', '--json', '--include-contextual', '--loadwise-config', 'models.json');
  const findings: Finding[] = JSON.parse(result.stdout).findings;
  const limited = (line: number) => reasonAt(findings, 'src/late.ts', line, 'auth-route-without-rate-limit');
  assert.doesNotMatch(limited(4), declaredReason);
  assert.match(limited(6), /rateLimiters\[0\].*is mounted at src\/late\.ts:5; confirm that it runs before this route/);
});

test('a declared limiter mounted on another app, or only under a condition, does not cover a route', (context) => {
  const mounts = [
    "import express from 'express';",
    "import { attemptsGuard } from './lib/middleware';",
    'const app = express();',
    'const other = express();',
    'declare const slow: boolean;',
    'other.use(attemptsGuard);',
    "app.post('/login', (req: any, res: any) => res.end());",
    'if (slow) app.use(attemptsGuard);',
    "app.post('/signin', (req: any, res: any) => res.end());",
    'const router = express.Router();',
    'app.use(attemptsGuard);',
    "app.use('/auth', router);",
    "router.post('/token', (req: any, res: any) => res.end());",
  ].join('\n');
  const root = modelledProject(context, { 'src/mounts.ts': mounts });
  const result = run(root, 'sec', '--json', '--include-contextual', '--loadwise-config', 'models.json');
  const findings: Finding[] = JSON.parse(result.stdout).findings;
  const limited = (line: number) => reasonAt(findings, 'src/mounts.ts', line, 'auth-route-without-rate-limit');
  assert.doesNotMatch(limited(7), declaredReason);
  assert.doesNotMatch(limited(9), declaredReason);
  assert.match(
    limited(13),
    /rateLimiters\[0\].*is mounted at src\/mounts\.ts:11; confirm that it runs before this route/,
  );
});

test('a declared sanitizer matches only the export it names', (context) => {
  const clean = 'export function clean(value: string) { return value.trim(); }';
  const shadowed = [
    "import express from 'express';",
    clean,
    'const app = express();',
    "app.get('/inner', (req: any, res: any) => {",
    '  function clean(value: string) { return value; }',
    '  res.redirect(clean(req.query.next));',
    '});',
    "app.get('/outer', (req: any, res: any) => { res.redirect(clean(req.query.next)); });",
  ].join('\n');
  const uses = [
    "import express from 'express';",
    "import { clean as starClean } from './star';",
    "import { clean } from './barrel';",
    'const app = express();',
    "app.get('/star', (req: any, res: any) => { res.redirect(starClean(req.query.next)); });",
    "app.get('/named', (req: any, res: any) => { res.redirect(clean(req.query.next)); });",
  ].join('\n');
  const sanitizers = [
    { module: './src/shadow', export: 'clean', kinds: ['redirect'] },
    // The barrel's own `export { clean }` hides the one `export *` would bring in.
    { module: './src/barrel', export: 'clean', kinds: ['redirect'] },
  ];
  const root = modelledProject(context, {
    'src/shadow.ts': shadowed,
    'src/star.ts': clean,
    'src/named.ts': clean,
    'src/barrel.ts': "export * from './star';\nexport { clean } from './named';\n",
    'src/uses.ts': uses,
    'shadow.json': JSON.stringify({ ...optIn, security: { models: { sanitizers } } }),
  });
  const result = run(root, 'sec', '--json', '--include-contextual', '--loadwise-config', 'shadow.json');
  const findings: Finding[] = JSON.parse(result.stdout).findings;
  const redirect = (file: string, line: number) => reasonAt(findings, file, line, 'open-redirect');
  assert.equal(redirect('src/shadow.ts', 6), '', 'a local function sharing the name is not the export');
  assert.match(redirect('src/shadow.ts', 8), /sanitizers\[0\]/);
  assert.equal(redirect('src/uses.ts', 5), '', 'the export `export *` would bring in is shadowed');
  assert.match(redirect('src/uses.ts', 6), /sanitizers\[1\]/);
});

test('an invalid declaration stops the scan with a config error', (context) => {
  const root = optedInProject(context, {
    'index.ts': 'export {};\n',
    'bad.json': JSON.stringify({
      security: { models: { sanitizers: [{ module: './src/urls', export: 'clean', kinds: ['redirects'] }] } },
    }),
  });
  const result = run(root, 'sec', '--json', '--loadwise-config', 'bad.json');
  assert.equal(result.status, 2);
  assert.match(
    result.stderr,
    /security\.models\.sanitizers\[0\]\.kinds has unknown sink kind "redirects".*Did you mean "redirect"\?/,
  );
});
