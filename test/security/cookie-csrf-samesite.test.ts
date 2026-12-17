import { test } from 'node:test';
import assert from 'node:assert/strict';
import { withProgram } from '../performance/helpers.js';
import { createAnalyzer } from '../../lib/security/analyze.js';
import * as phase5Rules from '../../lib/security/phase5-rules.js';
import type { SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';

const collectFindings = createAnalyzer([phase5Rules]);
const ruleId = 'express-cookie-auth-missing-csrf';

function csrfFindings(cookieOptions: string, routeLine: string) {
  const source = [
    "import express from 'express'; const app = express();",
    "import session from 'express-session';",
    `app.use(session({ secret: 'x', cookie: ${cookieOptions} }));`,
    routeLine,
  ].join('\n');
  return withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) =>
    collectFindings(program, sourceFile).filter((finding) => finding.ruleId === ruleId),
  );
}

test('SameSite=Lax session cookie makes a POST, PUT, PATCH or DELETE finding contextual', () => {
  for (const method of ['post', 'put', 'patch', 'delete']) {
    const [finding, ...rest] = csrfFindings(
      "{ sameSite: 'lax' }",
      `app.${method}('/x', (req, res) => { if (!req.cookies.session) return res.sendStatus(401); save(req.body); });`,
    );
    assert.equal(rest.length, 0);
    assert.match(finding.contextualReason ?? '', /SameSite=Lax.*cross-site POST, PUT, PATCH and DELETE/);
  }
  assert.ok(
    csrfFindings(
      "{ sameSite: 'Lax' }",
      "app.post('/x', (req, res) => { if (!req.cookies.session) return res.sendStatus(401); save(req.body); });",
    )[0]?.contextualReason,
  );
});

test('GET and ALL routes are not covered by the Lax policy', () => {
  assert.deepEqual(
    csrfFindings(
      "{ sameSite: 'lax' }",
      "app.get('/x', (req, res) => { if (!req.cookies.session) return res.sendStatus(401); save(req.body); });",
    ),
    [],
  );
  assert.deepEqual(
    csrfFindings(
      "{ sameSite: 'lax' }",
      "app.all('/x', (req, res) => { if (!req.cookies.session) return res.sendStatus(401); save(req.body); });",
    ),
    [],
  );
});

test('SameSite=None and an unreadable SameSite value stay default findings', () => {
  for (const options of ["{ sameSite: 'none' }", '{ sameSite: mode }', '{}']) {
    const [finding] = csrfFindings(
      options,
      "app.post('/x', (req, res) => { if (!req.cookies.session) return res.sendStatus(401); save(req.body); });",
    );
    assert.ok(finding, options);
    assert.equal(finding.contextualReason, undefined, options);
  }
});

test('SameSite=Strict keeps suppressing the finding', () => {
  assert.deepEqual(
    csrfFindings(
      "{ sameSite: 'strict' }",
      "app.post('/x', (req, res) => { if (!req.cookies.session) return res.sendStatus(401); save(req.body); });",
    ),
    [],
  );
});

function routeLevelFindings(sameSite: string) {
  const source = [
    "import express from 'express'; const app = express();",
    "import session from 'express-session';",
    `app.post('/x', session({ secret: 'x', cookie: { sameSite: '${sameSite}' } }), (req, res) => { if (!req.cookies.session) return res.sendStatus(401); save(req.body); });`,
  ].join('\n');
  return withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) =>
    collectFindings(program, sourceFile).filter((finding) => finding.ruleId === ruleId),
  );
}

test('a route-level SameSite=Lax session middleware is contextual, and SameSite=None stays default', () => {
  const [lax, ...rest] = routeLevelFindings('lax');
  assert.equal(rest.length, 0);
  assert.match(lax.contextualReason ?? '', /SameSite=Lax/);
  const [none] = routeLevelFindings('none');
  assert.ok(none);
  assert.equal(none.contextualReason, undefined);
});

function koaFindings(sessionOptions: string | undefined, routeMethod: string) {
  const sessionLine =
    sessionOptions === undefined ? '' : `app.use(session(${sessionOptions}, app)); app.use(router.routes());`;
  const source = [
    "import Koa from 'koa'; import Router from '@koa/router'; import session from 'koa-session';",
    'const app = new Koa(); const router = new Router();',
    sessionLine,
    `router.${routeMethod}('/x', async (ctx) => { if (!ctx.session.userId) ctx.throw(401); save(ctx.request.body); });`,
  ].join('\n');
  return withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) =>
    collectFindings(program, sourceFile).filter((finding) => finding.ruleId === ruleId),
  );
}

test('Koa SameSite=Lax koa-session makes a state-changing route contextual', () => {
  for (const method of ['post', 'put', 'patch', 'delete', 'del']) {
    const [finding, ...rest] = koaFindings("{ sameSite: 'lax' }", method);
    assert.equal(rest.length, 0, method);
    assert.match(finding?.contextualReason ?? '', /SameSite=Lax.*cross-site POST, PUT, PATCH and DELETE/, method);
  }
});

test('Koa none, missing and unreadable SameSite stay default findings and strict stays suppressed', () => {
  for (const options of ["{ sameSite: 'none' }", '{}', undefined]) {
    const [finding] = koaFindings(options, 'post');
    assert.ok(finding, String(options));
    assert.equal(finding.contextualReason, undefined, String(options));
  }
  assert.deepEqual(koaFindings("{ sameSite: 'strict' }", 'post'), []);
});

test('a Koa GET route stays outside the Lax policy', () => {
  assert.deepEqual(koaFindings("{ sameSite: 'lax' }", 'get'), []);
});

test('a Lax session mount plus a cookie-parser cookie read stays a default finding', () => {
  const source = [
    "import express from 'express'; import cookieParser from 'cookie-parser'; const app = express();",
    "import session from 'express-session';",
    "app.use(cookieParser()); app.use(session({ secret: 'x', cookie: { sameSite: 'lax' } }));",
    "app.post('/x', (req, res) => { if (!req.cookies.session) return res.sendStatus(401); save(req.body); });",
  ].join('\n');
  const [finding] = withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) =>
    collectFindings(program, sourceFile).filter((candidate) => candidate.ruleId === ruleId),
  );
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
});

test('a Koa handler that also reads a credential cookie stays a default finding under a Lax session', () => {
  const source = [
    "import Koa from 'koa'; import Router from '@koa/router'; import session from 'koa-session';",
    'const app = new Koa(); const router = new Router();',
    "app.use(session({ sameSite: 'lax' }, app)); app.use(router.routes());",
    "router.post('/x', async (ctx) => { if (!ctx.cookies.get('session')) ctx.throw(401); save(ctx.request.body); });",
  ].join('\n');
  const [finding] = withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) =>
    collectFindings(program, sourceFile).filter((candidate) => candidate.ruleId === ruleId),
  );
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
});

function koaRouterFindings(setupLines: string[], routeLines: string[]) {
  const source = [
    "import Koa from 'koa'; import Router from '@koa/router'; import session from 'koa-session';",
    'const app = new Koa(); const router = new Router(); const other = new Router();',
    ...setupLines,
    ...routeLines,
  ].join('\n');
  return withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) =>
    collectFindings(program, sourceFile).filter((finding) => finding.ruleId === ruleId),
  );
}

const koaPostRoute = (routerName: string, path = '/x') =>
  `${routerName}.post('${path}', async (ctx) => { if (!ctx.session.userId) ctx.throw(401); save(ctx.request.body); });`;

test('a Koa router-level Lax session mount makes its own routes contextual, with or without a prefix', () => {
  const [bare] = koaRouterFindings(["router.use(session({ sameSite: 'lax' }, app));"], [koaPostRoute('router')]);
  assert.match(bare?.contextualReason ?? '', /SameSite=Lax/);
  const [prefixed] = koaRouterFindings(
    ["router.use('/x', session({ sameSite: 'lax' }, app));"],
    [koaPostRoute('router')],
  );
  assert.match(prefixed?.contextualReason ?? '', /SameSite=Lax/);
  const [otherPrefix] = koaRouterFindings(
    ["router.use('/admin', session({ sameSite: 'lax' }, app));"],
    [koaPostRoute('router')],
  );
  assert.equal(otherPrefix?.contextualReason, undefined);
});

test('a Koa router-level chain mount counts for the router it builds', () => {
  const source = [
    "import Router from '@koa/router'; import session from 'koa-session';",
    "const chained = new Router().use(session({ sameSite: 'lax' }, app));",
    koaPostRoute('chained'),
  ].join('\n');
  const [finding] = withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) =>
    collectFindings(program, sourceFile).filter((candidate) => candidate.ruleId === ruleId),
  );
  assert.match(finding?.contextualReason ?? '', /SameSite=Lax/);
});

test('a Koa router-level none keeps the default finding and strict suppresses it', () => {
  const [none] = koaRouterFindings(["router.use(session({ sameSite: 'none' }, app));"], [koaPostRoute('router')]);
  assert.ok(none);
  assert.equal(none.contextualReason, undefined);
  assert.deepEqual(
    koaRouterFindings(["router.use(session({ sameSite: 'strict' }, app));"], [koaPostRoute('router')]),
    [],
  );
});

test('a session mounted on Koa router A does not apply to routes on router B', () => {
  const [finding] = koaRouterFindings(["router.use(session({ sameSite: 'lax' }, app));"], [koaPostRoute('other')]);
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
});
