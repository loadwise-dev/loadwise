import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf, defaultFindingsOf } from './exposure-helpers.js';

const ruleId = 'cookie-missing-security-flags';
const handler = (body: string) =>
  `declare const token: string; declare const isProduction: boolean; declare const cookies: any; declare const CSRF_COOKIE: string;\nexport function login(req: any, res: any, reply: any, ctx: any) { ${body} }`;

test('a session or token cookie without httpOnly, or with a false literal, is reported by default', () => {
  const bodies = [
    "res.cookie('session', token);",
    "res.cookie('sid', token, { maxAge: 1000 });",
    "res.cookie('auth', token, { httpOnly: false });",
    "res.cookie('refreshToken', token, { httpOnly: true, secure: false });",
    "res.status(200).cookie('jwt', token, { secure: true });",
    "reply.setCookie('access_token', token, { path: '/' });",
    "ctx.cookies.set('session', token, { httpOnly: false });",
    "res.cookie('theme', token, { secure: true });",
  ];
  for (const body of bodies) assert.equal(defaultFindingsOf(ruleId, handler(body)).length, 1, body);
});

test('a credential word inside an ordinary word does not make a cookie a session cookie', () => {
  const source = (body: string) => `declare const residence: string;\n${handler(body)}`;
  const clean = [
    "res.cookie('residence', req.body.city, { secure: true, sameSite: 'lax' });",
    "res.cookie('accessibility_mode', 'high-contrast', { secure: true, sameSite: 'lax' });",
    "res.cookie('author', 'ada', { secure: true, sameSite: 'lax' });",
    "res.cookie('city', residence, { secure: true, sameSite: 'lax' });",
  ];
  for (const body of clean) assert.equal(findingsOf(ruleId, source(body)).length, 0, body);
  const sensitive = [
    'sid',
    'session_id',
    'accessToken',
    'refresh-token',
    'PHPSESSID',
    'sessionid',
    'connect.sid',
    'jwttoken',
    'authentication',
    'JWTSecret',
    'sessiontoken',
    'usertoken',
    'apitoken',
    'JWTToken',
  ];
  for (const name of sensitive) {
    const body = `res.cookie('${name}', 'value', { secure: true, sameSite: 'lax' });`;
    assert.equal(defaultFindingsOf(ruleId, source(body)).length, 1, name);
  }
});

test('the message names what is missing', () => {
  const [finding] = findingsOf(ruleId, handler("res.cookie('session', token, { sameSite: 'lax' });"));
  assert.match(finding.message, /without httpOnly, secure\./);
  assert.match(finding.message, /`httpOnly: true`/);
  assert.doesNotMatch(finding.message, /`sameSite: 'lax'`/);

  const [xsrf] = findingsOf(ruleId, handler("res.cookie('XSRF-TOKEN', token, { secure: false, sameSite: 'strict' });"));
  assert.match(xsrf.message, /without secure\./);
  assert.match(xsrf.message, /`secure: true`/);
  assert.doesNotMatch(xsrf.message, /`httpOnly: true`/);
});

test('only a missing secure or sameSite is contextual', () => {
  const contextual = [
    "res.cookie('session', token, { httpOnly: true });",
    "res.cookie('session', token, { httpOnly: true, secure: isProduction });",
    "ctx.cookies.set('session', token, { secure: true });",
  ];
  for (const body of contextual) {
    const findings = findingsOf(ruleId, handler(body));
    assert.equal(findings.length, 1, body);
    assert.ok(findings[0].contextualReason, body);
  }
});

test('session middleware options are checked', () => {
  const sessionImport = "import session from 'express-session';\ndeclare const app: any;\n";
  const secure = `${sessionImport}app.use(session({ cookie: { secure: false, sameSite: 'lax' } }));`;
  assert.equal(defaultFindingsOf(ruleId, secure).length, 1);
  const httpOnly = `${sessionImport}app.use(session({ cookie: { httpOnly: false, secure: true, sameSite: 'lax' } }));`;
  assert.equal(defaultFindingsOf(ruleId, httpOnly).length, 1);
  const cookieSession =
    "import cookieSession from 'cookie-session';\ndeclare const app: any;\napp.use(cookieSession({ name: 'session', secure: false }));";
  assert.equal(defaultFindingsOf(ruleId, cookieSession).length, 1);

  const sameSiteOmitted = `${sessionImport}app.use(session({ cookie: { httpOnly: true, secure: true } }));`;
  const sameSiteFalse = `${sessionImport}app.use(session({ cookie: { httpOnly: true, secure: true, sameSite: false } }));`;
  const sameSiteLax = `${sessionImport}app.use(session({ cookie: { httpOnly: true, secure: true, sameSite: 'lax' } }));`;
  const sameSiteNone = `${sessionImport}app.use(session({ cookie: { httpOnly: true, secure: true, sameSite: 'none' } }));`;
  for (const code of [sameSiteOmitted, sameSiteFalse]) {
    const [finding] = findingsOf(ruleId, code);
    assert.ok(finding?.contextualReason, code);
    assert.match(finding.message, /without sameSite\./);
    assert.deepEqual([finding.ruleId, finding.line, finding.column], [ruleId, 3, 19], code);
  }
  assert.equal(findingsOf(ruleId, sameSiteLax).length, 0);
  assert.equal(findingsOf(ruleId, sameSiteNone).length, 0);
});

test('cookie.serialize is checked', () => {
  const source =
    "import { serialize } from 'cookie';\ndeclare const token: string;\nserialize('session', token, { path: '/' });";
  assert.equal(defaultFindingsOf(ruleId, source).length, 1);
});

test('complete flags, other cookie names, non-literal options and script-readable cookies are clean', () => {
  const clean = [
    "res.cookie('session', token, { httpOnly: true, secure: true, sameSite: 'lax' });",
    "res.cookie('session', token, { httpOnly: true, secure: isProduction, sameSite: 'strict' });",
    "res.cookie('theme', 'dark');",
    "res.cookie('locale', 'en', { httpOnly: false });",
    "res.cookie('session', token, options);",
    "res.cookie('session', token, { ...base });",
    "res.cookie('XSRF-TOKEN', token, { secure: true, sameSite: 'lax' });",
    "res.cookie(CSRF_COOKIE, token, { httpOnly: false, secure: true, sameSite: 'lax' });",
    "res.clearCookie('session');",
    "ctx.cookies.set('session', token, { secure: true, sameSite: 'lax' });",
    "cookies.set('session', token);",
  ];
  for (const body of clean) {
    const source = `${handler(body)}\ndeclare const options: object; declare const base: object;`;
    assert.equal(defaultFindingsOf(ruleId, source).length, 0, body);
  }
  const session =
    "import session from 'express-session';\ndeclare const app: any;\napp.use(session({ secret: 'x', cookie: { httpOnly: true, secure: true, sameSite: 'lax' } }));";
  assert.equal(findingsOf(ruleId, session).length, 0);
  const emptyRegister = 'declare const app: any;\napp.register(); app.use(); app.get();';
  assert.equal(findingsOf(ruleId, emptyRegister).length, 0);
  const noCookieOptions =
    "import session from 'express-session';\ndeclare const app: any;\napp.use(session({ secret: 'x' }));";
  assert.equal(findingsOf(ruleId, noCookieOptions).length, 0);
});

test('intentionally script-readable noncredential metadata cookies omit httpOnly while keeping secure and sameSite independent', () => {
  const metadataCookie = `
    declare const ctx: any;
    declare const remembered: Record<string, { name: string; url: string }>;
    declare const expires: Date | undefined;
    const value = expires ? encodeURIComponent(JSON.stringify(remembered)) : undefined;
    ctx.cookies.set('sessions', value, { path: '/', httpOnly: false, expires });
  `;
  assert.equal(defaultFindingsOf(ruleId, metadataCookie).length, 0);
  const contextual = findingsOf(ruleId, metadataCookie);
  assert.equal(contextual.length, 1);
  assert.ok(contextual[0].contextualReason);
  assert.match(contextual[0].message, /without secure, sameSite\./);
  assert.deepEqual([contextual[0].ruleId, contextual[0].line, contextual[0].column], [ruleId, 6, 17]);

  const missingSecure = `
    declare const ctx: any;
    declare const remembered: Record<string, { name: string }>;
    ctx.cookies.set('sessions', encodeURIComponent(JSON.stringify(remembered)), { httpOnly: false, secure: false, sameSite: 'lax' });
  `;
  const [secureFinding] = defaultFindingsOf(ruleId, missingSecure);
  assert.ok(secureFinding);
  assert.match(secureFinding.message, /without secure\./);
  assert.deepEqual([secureFinding.ruleId, secureFinding.line, secureFinding.column], [ruleId, 4, 17]);

  const realSessionCookie = `
    declare const ctx: any;
    declare const token: string;
    ctx.cookies.set('session', token, { path: '/', httpOnly: false });
  `;
  const realFindings = defaultFindingsOf(ruleId, realSessionCookie);
  assert.equal(realFindings.length, 1);
  assert.deepEqual([realFindings[0].ruleId, realFindings[0].line, realFindings[0].column], [ruleId, 4, 17]);

  const credentialJsonCookie = `
    declare const ctx: any;
    declare const token: string;
    ctx.cookies.set('sessions', JSON.stringify({ token }), { path: '/', httpOnly: false });
  `;
  const jsonFindings = defaultFindingsOf(ruleId, credentialJsonCookie);
  assert.equal(jsonFindings.length, 1);
  assert.deepEqual([jsonFindings[0].ruleId, jsonFindings[0].line, jsonFindings[0].column], [ruleId, 4, 17]);

  const credentialSpreadCookie = `
    declare const ctx: any;
    declare const token: string;
    ctx.cookies.set('sessions', JSON.stringify({ ...{ token } }), { httpOnly: false, secure: true, sameSite: 'lax' });
  `;
  const spreadFindings = defaultFindingsOf(ruleId, credentialSpreadCookie);
  assert.equal(spreadFindings.length, 1);
  assert.deepEqual([spreadFindings[0].ruleId, spreadFindings[0].line, spreadFindings[0].column], [ruleId, 4, 17]);

  const safeSpreadCookie = `
    declare const ctx: any;
    ctx.cookies.set('sessions', JSON.stringify({ ...{ theme: 'dark' } }), { httpOnly: false, secure: true, sameSite: 'lax' });
  `;
  assert.equal(defaultFindingsOf(ruleId, safeSpreadCookie).length, 0);
});

test('a hand-built Set-Cookie header is assessed like res.cookie', () => {
  const definite = [
    "res.setHeader('Set-Cookie', 'session=' + token + '; Path=/; Secure; SameSite=Lax');",
    "res.setHeader('Set-Cookie', `sid=${token}; Path=/`);",
    "res.append('set-cookie', 'access_token=' + token);",
    "ctx.set('Set-Cookie', ['theme=dark', 'session=' + token + '; Secure']);",
    "res.writeHead(200, { 'Set-Cookie': 'session=' + token + '; Secure; SameSite=Strict' });",
  ];
  for (const body of definite) assert.equal(defaultFindingsOf(ruleId, handler(body)).length, 1, body);

  const [contextual] = findingsOf(
    ruleId,
    handler(
      "res.setHeader('Set-Cookie', 'session=' + encodeURIComponent(token) + '; Path=/; HttpOnly; SameSite=Strict');",
    ),
  );
  assert.ok(contextual?.contextualReason);
  assert.match(contextual.message, /without secure\./);
});

test('complete, cleared, non-session and partly dynamic Set-Cookie headers are clean', () => {
  const clean = [
    "res.setHeader('Set-Cookie', 'session=' + token + '; Path=/; HttpOnly; Secure; SameSite=Lax');",
    "res.setHeader('Set-Cookie', `sid=${token}; HttpOnly; Secure; SameSite=Strict`);",
    "res.setHeader('Set-Cookie', 'session=; Path=/; Max-Age=0');",
    "res.setHeader('Set-Cookie', 'session=deleted; Expires=Thu, 01 Jan 1970 00:00:00 GMT');",
    "res.setHeader('Set-Cookie', 'theme=dark; Path=/');",
    "res.setHeader('Set-Cookie', 'session=' + token + '; Path=/' + flags);",
    "res.setHeader('Set-Cookie', 'session=' + token + flags);",
    "res.setHeader('Set-Cookie', `sid=${token}${flags}`);",
    "res.setHeader('Set-Cookie', 'session=' + token + '-' + flags);",
    "res.setHeader('Set-Cookie', `sid=${token}.${flags}`);",
    "res.writeHead(200, { 'Set-Cookie': 'session=' + token, ...{ 'Set-Cookie': 'session=' + token + '; HttpOnly; Secure; SameSite=Lax' } });",
    "res.writeHead(200, { 'Set-Cookie': 'session=' + token, ['Set-' + 'Cookie']: header });",
    "res.setHeader('Set-Cookie', header);",
    "res.setHeader('Set-Cookie', 'XSRF-TOKEN=' + token + '; Secure; SameSite=Lax');",
    "res.setHeader('Content-Type', 'session=text/plain');",
    "headers.set('Set-Cookie', 'session=' + token);",
  ];
  for (const body of clean) {
    const source = `${handler(body)}\ndeclare const flags: string; declare const header: string; declare const headers: any;`;
    assert.equal(findingsOf(ruleId, source).length, 0, body);
  }
});

test('cookie.stringifySetCookie is checked', () => {
  const source = (flags: string) =>
    `import { stringifySetCookie } from 'cookie';\ndeclare const token: string;\nstringifySetCookie({ name: 'session', value: token, path: '/'${flags} });`;
  assert.equal(defaultFindingsOf(ruleId, source('')).length, 1);
  const [contextual] = findingsOf(ruleId, source(", httpOnly: true, sameSite: 'strict'"));
  assert.ok(contextual?.contextualReason);
  assert.equal(findingsOf(ruleId, source(", httpOnly: true, secure: true, sameSite: 'strict'")).length, 0);
});

test('cookie.stringifySetCookie keeps the script-readable metadata exclusion', () => {
  const source = (name: string, value: string) =>
    `import { stringifySetCookie } from 'cookie';\ndeclare const token: string;\nstringifySetCookie({ name: '${name}', value: ${value}, httpOnly: false, secure: true, sameSite: 'strict' });`;
  assert.equal(findingsOf(ruleId, source('session-info', "JSON.stringify({ role: 'user' })")).length, 0);
  assert.equal(findingsOf(ruleId, source('session', 'token')).length, 1);
});
