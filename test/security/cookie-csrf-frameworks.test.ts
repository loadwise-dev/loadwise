import { test } from 'node:test';
import assert from 'node:assert/strict';
import { withProgram } from '../performance/helpers.js';
import { createAnalyzer } from '../../lib/security/analyze.js';
import * as phase5Rules from '../../lib/security/phase5-rules.js';
import type { SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';

const collectPhase5SecurityFindings = createAnalyzer([phase5Rules]);

const ruleId = 'express-cookie-auth-missing-csrf';

function reportedLines(source: string, extraFiles: Record<string, string> = {}) {
  return withProgram(source, extraFiles, (program: ProgramAdapter, sourceFile: SourceFile) =>
    collectPhase5SecurityFindings(program, sourceFile)
      .filter((finding) => finding.ruleId === ruleId)
      .map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
  );
}

const koaApp = [
  "import Koa from 'koa'; import session from 'koa-session'; import Router from '@koa/router';",
  'const app = new Koa(); app.use(session(app));',
  'const router = new Router();',
];

test('Koa: a state-changing route reading the koa-session identity or a credential cookie is reported', () => {
  const source = [
    ...koaApp,
    "router.post('/transfer', async (ctx) => { await transfer(ctx.session.userId, ctx.request.body); });",
    "router.delete('/token', (ctx) => revoke(ctx.cookies.get('refresh_token')));",
    "router.get('/me', (ctx) => { ctx.body = ctx.session.userId; });",
    "router.post('/login', (ctx) => { ctx.session.userId = login(ctx.request.body); });",
    "router.post('/theme', (ctx) => save(ctx.cookies.get('theme')));",
    "router.post('/hook', (ctx) => record(ctx.request.body));",
  ].join('\n');
  assert.deepEqual(reportedLines(source), [
    [4, false],
    [5, false],
  ]);
});

test('Koa: only a defence mounted on this app covers its session route', () => {
  const route = "router.post('/transfer', async (ctx) => { await transfer(ctx.session.userId); });";
  assert.deepEqual(reportedLines([...koaApp, route].join('\n'), { 'csrf.ts': "import CSRF from 'koa-csrf';" }), [
    [4, false],
  ]);
  assert.deepEqual(
    reportedLines([...koaApp, route].join('\n'), { 'config.ts': "export const config = { sameSite: 'strict' };" }),
    [[4, false]],
  );
  const protectedRoute = [
    ...koaApp,
    "import CSRF from 'koa-csrf';",
    'app.use(new CSRF());',
    route,
    'app.use(router.routes());',
  ];
  assert.deepEqual(reportedLines(protectedRoute.join('\n')), []);
  const strict = [...koaApp, route, 'app.use(router.routes());']
    .join('\n')
    .replace('session(app)', "session({ sameSite: 'strict' }, app)");
  assert.deepEqual(reportedLines(strict), []);
  assert.deepEqual(reportedLines(strict.replace('ctx.session.userId', "ctx.cookies.get('refresh_token')")), [
    [4, false],
  ]);
  const notKoa = [
    "import session from 'koa-session'; import Router from './router'; const router = new Router();",
    "router.post('/transfer', async (ctx) => { await transfer(ctx.session.userId); });",
  ].join('\n');
  assert.deepEqual(reportedLines(notKoa), []);
  // Without koa-session in the project, ctx.session may be set by a bearer-token middleware.
  const noSession = ["import Router from '@koa/router'; const router = new Router();", route].join('\n');
  assert.deepEqual(reportedLines(noSession), []);
});

test('comments and unrelated CSRF identifiers do not silence a route', () => {
  const route = "router.post('/transfer', async (ctx) => { await transfer(ctx.session.userId); });";
  assert.deepEqual(reportedLines([...koaApp, '// TODO: add csrf protection', route].join('\n')), [[5, false]]);
  assert.deepEqual(
    reportedLines([...koaApp, route].join('\n'), { 'guard.ts': 'export function verifyCsrfToken() {}' }),
    [[4, false]],
  );
});

const honoApp = [
  "import { Hono } from 'hono'; import { getCookie, getSignedCookie } from 'hono/cookie';",
  'const app = new Hono();',
];

test('Hono: a state-changing route reading a credential cookie with getCookie is reported', () => {
  const source = [
    ...honoApp,
    "app.post('/transfer', async (c) => { const sid = getCookie(c, 'session'); return c.json(await transfer(sid)); });",
    "app.put('/profile', async (c) => c.json(await save(await getSignedCookie(c, secret, 'token'))));",
    "app.get('/me', (c) => c.json(getCookie(c, 'session')));",
    "app.post('/theme', (c) => c.json(save(getCookie(c, 'theme'))));",
    "app.post('/all', (c) => c.json(getCookie(c)));",
  ].join('\n');
  assert.deepEqual(reportedLines(source), [
    [3, false],
    [4, false],
  ]);
});

test('Hono: the csrf() middleware or a getCookie of another module keeps routes quiet', () => {
  const route = "app.post('/transfer', (c) => c.json(transfer(getCookie(c, 'session'))));";
  const withCsrf = [...honoApp, "import { csrf } from 'hono/csrf';", 'app.use(csrf());', route].join('\n');
  assert.deepEqual(reportedLines(withCsrf), []);
  assert.deepEqual(reportedLines(withCsrf.replace('app.use(csrf())', 'const other = new Hono(); other.use(csrf())')), [
    [5, false],
  ]);
  assert.deepEqual(reportedLines(withCsrf.replace('app.use(csrf())', "app.use('/other', csrf())")), [[5, false]]);
  const otherCookie = [
    "import { Hono } from 'hono'; import { getCookie } from './cookies';",
    'const app = new Hono();',
    route,
  ].join('\n');
  assert.deepEqual(reportedLines(otherCookie), []);
});

const nestController = [
  "import { Controller, Post, Get, Delete, Req, Session, Body } from '@nestjs/common';",
  "@Controller('account')",
  'export class AccountController {',
];
const nestMain = { 'bootstrap.ts': "import cookieParser from 'cookie-parser';\nexport const parser = cookieParser;" };

test('NestJS: a state-changing route reading the session identity or a credential cookie is reported', () => {
  const source = [
    ...nestController,
    '  @Post() create(@Session() session: any, @Body() dto: any) { return this.save(session.userId, dto); }',
    "  @Delete() remove(@Req() req: any) { return this.revoke(req.cookies['refresh_token']); }",
    '  @Post() update(@Req() req: any) { return this.save(req.session.userId); }',
    '  @Get() find(@Session() session: any) { return this.load(session.userId); }',
    '  @Post() login(@Session() session: any, @Body() dto: any) { session.userId = this.login(dto); }',
    '  @Post() theme(@Req() req: any) { return this.save(req.cookies.theme); }',
    '  save(...args: unknown[]) { return args; }',
    '}',
  ].join('\n');
  assert.deepEqual(reportedLines(source, nestMain), [
    [4, false],
    [5, false],
    [6, false],
  ]);
});

test('NestJS: a route guard covers the method, an unrelated middleware import does not', () => {
  const source = [...nestController, '  @Post() create(@Session() session: any) { return session.userId; }', '}'].join(
    '\n',
  );
  assert.deepEqual(reportedLines(source), []);
  assert.deepEqual(reportedLines(source, { ...nestMain, 'csrf.ts': "import csurf from 'csurf';" }), [[4, false]]);
  const guarded = source
    .replace('Controller, Post', 'Controller, UseGuards, Post')
    .replace('@Post()', '@Post() @UseGuards(CsrfGuard)');
  assert.deepEqual(reportedLines(guarded, nestMain), [[4, false]]);
  assert.deepEqual(reportedLines(guarded + '\nclass CsrfGuard { canActivate() { return true; } }', nestMain), [
    [4, false],
  ]);
  const imported = guarded + "\nimport { Protection as CsrfGuard } from './guard';";
  const guard = [
    "import { doubleCsrf } from 'csrf-csrf';",
    'const { validateRequest: verify } = doubleCsrf(options);',
    'export class Protection { canActivate(ctx) { return verify(ctx.switchToHttp().getRequest()); } }',
  ].join('\n');
  const withGuard = (definition: string) => reportedLines(imported, { ...nestMain, 'guard.ts': definition });
  assert.deepEqual(withGuard(guard), []);
  assert.deepEqual(withGuard('export class Protection { canActivate() { return true; } }'), [[4, false]]);
  assert.deepEqual(withGuard(guard.replace('csrf-csrf', './mock')), [[4, false]]);
  assert.deepEqual(withGuard(guard.replace('canActivate', 'static canActivate')), [[4, false]]);
  assert.deepEqual(withGuard(guard.replace('return verify', 'return true || verify')), [[4, false]]);
  assert.deepEqual(withGuard(guard.replace('ctx.switchToHttp().getRequest()', 'other')), [[4, false]]);
});

test('Koa del() and a Hono basePath() app are recognized; an uncalled nested helper is not a read', () => {
  const koa = [
    ...koaApp,
    "router.del('/orders/:id', async (ctx) => { await cancel(ctx.session.userId); });",
    "router.post('/later', async (ctx) => { const audit = () => ctx.session.userId; await queue(ctx.request.body); });",
  ].join('\n');
  assert.deepEqual(reportedLines(koa), [[4, false]]);
  const hono = [
    "import { Hono } from 'hono'; import { getCookie } from 'hono/cookie';",
    "const api = new Hono().basePath('/api');",
    "api.post('/transfer', (c) => c.json(transfer(getCookie(c, 'session'))));",
  ].join('\n');
  assert.deepEqual(reportedLines(hono), [[3, false]]);
});

test('NestJS: writing or deleting a request cookie is not a credential read', () => {
  const source = [
    ...nestController,
    "  @Post() clear(@Req() req: any) { delete req.cookies.refresh_token; req.cookies['session'] = ''; return 'ok'; }",
    '}',
  ].join('\n');
  assert.deepEqual(reportedLines(source, nestMain), []);
});

test('Koa: session aliases, destructured identity reads, constant cookie names and register() are recognized', () => {
  const source = [
    ...koaApp,
    "const SESSION_COOKIE = '__Host-session';",
    "router.post('/a', async (ctx) => { const session = ctx.session; await transfer(session.userId); });",
    "router.post('/b', async (ctx) => { const { session } = ctx; await transfer(session.userId); });",
    "router.post('/c', async (ctx) => { const { userId } = ctx.session; await transfer(userId); });",
    "router.post('/d', (ctx) => revoke(ctx.cookies.get(SESSION_COOKIE)));",
    "router.register('/e', ['POST'], async (ctx) => { await transfer(ctx.session.userId); });",
    "router.register('/f', ['GET'], async (ctx) => { ctx.body = ctx.session.userId; });",
    "router.post('/g', async (ctx) => { const { theme } = ctx.session; const prefs = ctx.session; await save(theme, prefs.theme); });",
    "router.register('/h', ['PUT'], [audit, async (ctx) => { await transfer(ctx.session.userId); }]);",
    "const methods = ['GET', 'PATCH'] as const;",
    "router.register('/i', methods, (ctx) => ctx.session.userId);",
  ].join('\n');
  assert.deepEqual(reportedLines(source), [
    [5, false],
    [6, false],
    [7, false],
    [8, false],
    [9, false],
    [12, false],
    [14, false],
  ]);
});

test('Hono: on() with a state-changing method, a namespace hono/cookie import and constant cookie names', () => {
  const source = [
    "import { Hono } from 'hono'; import * as cookies from 'hono/cookie';",
    "const app = new Hono(); const SESSION = 'session';",
    "app.on('POST', '/a', (c) => c.json(transfer(cookies.getCookie(c, SESSION))));",
    "app.on(['GET', 'DELETE'], '/b', (c) => c.json(transfer(cookies.getCookie(c, '__Secure-token'))));",
    "app.on('GET', '/c', (c) => c.json(cookies.getCookie(c, 'session')));",
    "app.post('/d', (c) => c.json(save(cookies.getCookie(c, 'theme'))));",
    "const methods = ['GET', 'PUT'];",
    "app.on(methods, '/e', (c) => c.text(cookies.getCookie(c, SESSION)));",
  ].join('\n');
  assert.deepEqual(reportedLines(source), [
    [3, false],
    [4, false],
    [8, false],
  ]);
});

test('NestJS: request aliases, destructured session reads and constant cookie names are recognized', () => {
  const source = [
    ...nestController,
    '  @Post() a(@Req() req: any) { const { session } = req; return this.save(session.userId); }',
    '  @Post() b(@Session() session: any) { const { userId } = session; return this.save(userId); }',
    '  @Post() c(@Req() req: any) { const jar = req.cookies; return this.save(jar[REFRESH]); }',
    '  @Post() d(@Req() req: any) { const jar = req.cookies; return this.save(jar.theme); }',
    '  save(...args: unknown[]) { return args; }',
    '}',
    "const REFRESH = 'refresh_token';",
  ].join('\n');
  assert.deepEqual(reportedLines(source, nestMain), [
    [4, false],
    [5, false],
    [6, false],
  ]);
});

test('a comment can identify the session module but cannot establish a sameSite defence', () => {
  const route = "router.post('/transfer', async (ctx) => { await transfer(ctx.session.userId); });";
  const commentedSession = [
    "// The application bootstrap configures 'koa-session'.",
    "import Router from '@koa/router'; const router = new Router();",
    route,
  ].join('\n');
  assert.deepEqual(reportedLines(commentedSession), [[3, false]]);
  assert.deepEqual(
    reportedLines([...koaApp, route].join('\n'), { 'notes.ts': "// TODO: sameSite: 'strict'\nexport const x = 1;" }),
    [[4, false]],
  );
  assert.deepEqual(
    reportedLines([...koaApp, route].join('\n'), { 'config.ts': "export const cookie = { ['sameSite']: 'strict' };" }),
    [[4, false]],
  );
  const required = [
    "const session = require('koa-session'); import Router from '@koa/router'; const router = new Router();",
    route,
  ].join('\n');
  assert.deepEqual(reportedLines(required), [[2, false]]);
  const decorated = [
    ...nestController,
    '  @Post() create(@Session() session: any) { return session.userId; }',
    '}',
  ].join('\n');
  assert.deepEqual(
    reportedLines(decorated, { 'notes.ts': "// The application bootstrap configures 'cookie-parser'." }),
    [[4, false]],
  );
});
