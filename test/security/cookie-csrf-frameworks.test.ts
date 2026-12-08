import { test } from 'node:test';
import assert from 'node:assert/strict';
import { withProgram } from '../performance/helpers.js';
import { collectPhase5SecurityFindings } from '../../lib/security/phase5-rules.js';
import type { SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';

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

test('Koa: koa-csrf, a strict session cookie or another receiver keeps routes quiet', () => {
  const route = "router.post('/transfer', async (ctx) => { await transfer(ctx.session.userId); });";
  assert.deepEqual(reportedLines([...koaApp, route].join('\n'), { 'csrf.ts': "import CSRF from 'koa-csrf';" }), []);
  assert.deepEqual(
    reportedLines([...koaApp, route].join('\n'), { 'config.ts': "export const config = { sameSite: 'strict' };" }),
    [],
  );
  const notKoa = [
    "import Router from './router'; const router = new Router();",
    "router.post('/transfer', async (ctx) => { await transfer(ctx.session.userId); });",
  ].join('\n');
  assert.deepEqual(reportedLines(notKoa), []);
  // Without koa-session in the project, ctx.session may be set by a bearer-token middleware.
  const noSession = ["import Router from '@koa/router'; const router = new Router();", route].join('\n');
  assert.deepEqual(reportedLines(noSession), []);
});

test('a comment that mentions CSRF does not silence the rule, but a CSRF identifier does', () => {
  const route = "router.post('/transfer', async (ctx) => { await transfer(ctx.session.userId); });";
  assert.deepEqual(reportedLines([...koaApp, '// TODO: add csrf protection', route].join('\n')), [[5, false]]);
  assert.deepEqual(
    reportedLines([...koaApp, route].join('\n'), { 'guard.ts': 'export function verifyCsrfToken() {}' }),
    [],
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

test('NestJS: no cookie middleware in the project, or csurf, keeps routes quiet', () => {
  const source = [...nestController, '  @Post() create(@Session() session: any) { return session.userId; }', '}'].join(
    '\n',
  );
  assert.deepEqual(reportedLines(source), []);
  assert.deepEqual(reportedLines(source, { ...nestMain, 'csrf.ts': "import csurf from 'csurf';" }), []);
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
