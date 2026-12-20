import { test } from 'node:test';
import assert from 'node:assert/strict';
import { withProgram } from '../performance/helpers.js';
import { createAnalyzer } from '../../lib/security/analyze.js';
import * as phase5Rules from '../../lib/security/phase5-rules.js';
import { ts } from '../../lib/shared/analysis/compiler.js';
import { walkNodes } from '../../lib/reliability/walk.js';
import { isAllowedOriginPrefix } from '../../lib/security/request-forgery/shared.js';
import { lint } from './helpers.js';
import type { SourceFile } from 'typescript';
import type { ProgramAdapter } from '../../lib/shared/types.js';

const collectPhase5SecurityFindings = createAnalyzer([phase5Rules]);

function scan(source: string, ruleId?: string) {
  return withProgram(source, {}, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const found = collectPhase5SecurityFindings(program, sourceFile);
    return ruleId ? found.filter((f) => f.ruleId === ruleId) : found;
  });
}

test('server-action-missing-auth: reports exported or inline Server Actions without auth', () => {
  const fileAction = [
    "'use server';",
    'export async function deleteAccount(userId: string) {',
    '  await db.user.delete({ where: { id: userId } });',
    '}',
  ].join('\n');
  assert.equal(scan(fileAction, 'server-action-missing-auth').length, 1);

  const arrowAction = [
    "'use server';",
    'export const updateRole = async (id: string, role: string) => {',
    '  await db.user.update({ where: { id }, data: { role } });',
    '};',
  ].join('\n');
  assert.equal(scan(arrowAction, 'server-action-missing-auth').length, 1);

  const inlineAction = [
    'export function Page() {',
    '  async function submitForm(data: FormData) {',
    "    'use server';",
    '    await saveItem(data);',
    '  }',
    '  return submitForm;',
    '}',
  ].join('\n');
  assert.equal(scan(inlineAction, 'server-action-missing-auth').length, 1);
});

test('server-action-missing-auth: allows Server Actions with auth checks, HOCs, or non-actions', () => {
  const withAuthCall = [
    "'use server';",
    'export async function deleteAccount(userId: string) {',
    '  const session = await getServerSession();',
    '  if (!session) throw new Error("Unauthorized");',
    '  await db.user.delete({ where: { id: userId } });',
    '}',
  ].join('\n');
  assert.deepEqual(scan(withAuthCall, 'server-action-missing-auth'), []);

  const withHoc = [
    "'use server';",
    'export const updateProfile = withAuth(async (data: unknown) => {',
    '  await saveProfile(data);',
    '});',
  ].join('\n');
  assert.deepEqual(scan(withHoc, 'server-action-missing-auth'), []);

  const nonExportedHelper = ["'use server';", 'async function helper(id: string) {', '  return id;', '}'].join('\n');
  assert.deepEqual(scan(nonExportedHelper, 'server-action-missing-auth'), []);
});

test('server-action-missing-auth: reports unauthenticated cache invalidation', () => {
  const cacheRevalidationOnly = [
    "'use server';",
    'import { revalidatePath } from "next/cache";',
    'export async function revalidateAvailabilityList() {',
    '  revalidatePath("/availability");',
    '}',
  ].join('\n');
  assert.equal(scan(cacheRevalidationOnly, 'server-action-missing-auth').length, 1);
});

test('redirect checks use each bound HTTP client’s option slot and redirect policy', () => {
  const source = [
    "import axios from 'axios'; import got from 'got'; import http from 'node:http';",
    "app.get('/p', (req,res) => {",
    '  const url = req.query.url; const maxRedirects = 0;',
    '  fetch(url); // allowlist for the initial host',
    '  axios.post(url, {}, {maxRedirects});',
    '  axios.post(url, {maxRedirects});',
    "  fetch(url, {redirect:'manual'});",
    '  fetch(url, {maxRedirects:0});',
    '  got(url, {followRedirect:false});',
    '  http.get(url);',
    '  got(url);',
    '  axios.get(url, {...{maxRedirects:0}, maxRedirects:3});',
    "  fetch('https://example.com');",
    '  if (isAllowedUrl(url)) fetch(url);',
    '  got({url, followRedirect:false});',
    '  got({url});',
    '  got(url, {maxRedirects:0});',
    '  got(url, {maxRedirects:1});',
    '  got({url}, {followRedirect:false});',
    '  got({url}, {followRedirect:true});',
    '  got({url, followRedirect:false}, {followRedirect:true});',
    '  got({url, followRedirect:false}, {followRedirect:void 0});',
    '  got({url, followRedirect:false}, {followRedirect:undefined});',
    '});',
  ].join('\n');
  assert.deepEqual(
    scan(source, 'ssrf-redirect-bypass').map(({ line }) => line),
    [4, 6, 8, 11, 12, 14, 16, 18, 20, 21],
  );
  assert.deepEqual(
    scan(
      "function fetch(url: string){ return url }; app.get('/p',(req,res)=>fetch(req.query.url));",
      'ssrf-redirect-bypass',
    ),
    [],
  );
});

test('redirect checks read the redirect policy from a named const options object', () => {
  const source = [
    "import axios from 'axios';",
    "app.get('/p', async (req,res) => {",
    '  const url = req.query.url;',
    "  const request = { method: 'get', url: String(url), maxRedirects: 0 };",
    '  await axios.request(request);',
    '  const options = { maxRedirects: 0 };',
    '  await axios.get(url, options);',
    '  const following = { url, maxRedirects: 5 };',
    '  await axios(following);',
    '  const changed = { url, maxRedirects: 0 };',
    '  changed.maxRedirects = 5;',
    '  await axios.request(changed);',
    '  const shared = { maxRedirects: 0 };',
    '  configure(shared);',
    '  await axios.get(url, shared);',
    '});',
  ].join('\n');
  assert.deepEqual(
    scan(source, 'ssrf-redirect-bypass').map(({ line }) => line),
    [9, 12, 15],
  );
});

test('vm-sandbox-escape: reports vm dynamic execution, untrusted context, and vm2', () => {
  assert.equal(
    scan('import vm from "node:vm";\nvm.runInNewContext(userCode, sandbox);', 'vm-sandbox-escape').length,
    1,
  );
  assert.equal(scan('import vm from "node:vm";\nvm.runInThisContext(code);', 'vm-sandbox-escape').length, 1);
  assert.equal(scan('import vm from "node:vm";\nnew vm.Script(userCode);', 'vm-sandbox-escape').length, 1);
  assert.equal(scan('import vm from "node:vm";\nvm.compileFunction(userCode);', 'vm-sandbox-escape').length, 1);
  assert.equal(scan('import vm from "node:vm";\nnew vm.SourceTextModule(userCode);', 'vm-sandbox-escape').length, 1);
  assert.equal(scan('import { NodeVM } from "vm2";\nnew NodeVM({ sandbox: {} });', 'vm-sandbox-escape').length, 1);
});

test('vm-sandbox-escape: distinguish a static parser call from execution of context data', () => {
  const source = [
    "import vm from 'node:vm';",
    "import express from 'express'; const app = express();",
    "app.post('/', (req, res) => {",
    '  const data = req.body.text;',
    '  const sandbox = { parser, data, options };',
    '  vm.createContext(sandbox);',
    '  vm.runInContext("parser.Document.fromString(data, { options })", sandbox);',
    '  vm.runInNewContext("parser.parse(data)", req.body);',
    '  vm.runInContext("evaluate(data)", sandbox);',
    '  vm.runInContext("JSON.stringify(yaml.load(data))", sandbox);',
    '  vm.runInContext(req.body.program, sandbox);',
    '});',
  ].join('\n');
  const findings = scan(source, 'vm-sandbox-escape');
  assert.match(findings[0].message, /parser/);
  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, !!contextualReason]),
    [
      [7, false],
      [8, false],
      [9, false],
      [10, false],
      [11, false],
    ],
  );
});

test('vm-sandbox-escape: contextualize fixed XML parsing only for a verified module and unchanged sandbox', () => {
  const source = [
    "import vm from 'node:vm';",
    "import express from 'express'; const app = express();",
    "const load = new Function('name', 'return import(name)');",
    'let cached;',
    'async function parser() {',
    "  if (cached == null) cached = (async () => { const library = await load('libxml2-wasm'); return library; })();",
    '  return await cached;',
    '}',
    "app.post('/', async (req, res) => {",
    '  const xml = await parser();',
    '  const data = req.body.text;',
    '  const option = xml.ParseOption.XML_PARSE_NOBLANKS;',
    '  const sandbox = { xml, data, option };',
    '  vm.createContext(sandbox);',
    '  vm.runInContext("xml.XmlDocument.fromString(data, { option })", sandbox, { timeout: 1000 });',
    '});',
  ].join('\n');
  const classifications = (sample: string) =>
    scan(sample, 'vm-sandbox-escape').map((finding) => !!finding.contextualReason);
  assert.deepEqual(classifications(source), [true]);
  const arrowLoader = source.replace('async function parser()', 'const parser = async () =>');
  assert.deepEqual(classifications(arrowLoader), [true]);
  assert.deepEqual(classifications(arrowLoader.replace('const parser', 'let parser')), [false]);
  assert.deepEqual(classifications(arrowLoader.replace('libxml2-wasm', 'unknown-parser')), [false]);
  assert.deepEqual(classifications(source.replace('await parser()', "await import('libxml2-wasm')")), [true]);
  const imported = "import * as xml from 'libxml2-wasm';\n" + source.replace('const xml = await parser();', '');
  assert.deepEqual(classifications(imported), [true]);
  for (const [original, replacement] of [
    ['libxml2-wasm', 'unknown-parser'],
    ['return import(name)', 'return custom(name)'],
    ['return await cached', 'cached = other; return await cached'],
    ['vm.createContext(sandbox);', 'sandbox.xml = custom;'],
    ['vm.createContext(sandbox);', 'xml.XmlDocument.fromString = custom;'],
    ['{ xml, data, option }', '{ xml, data, option, extra: req.body }'],
    ['xml.ParseOption.XML_PARSE_NOBLANKS', 'req.body.options'],
    ['fromString(data, { option })', 'fromString(evaluate(data))'],
  ]) {
    assert.deepEqual(classifications(source.replace(original, replacement)), [false], replacement);
  }
});

test('vm-sandbox-escape: allows static vm literals without context and isolated-vm', () => {
  assert.deepEqual(scan('import vm from "node:vm";\nvm.runInNewContext("1 + 1");', 'vm-sandbox-escape'), []);
  assert.deepEqual(scan('import vm from "node:vm";\nnew vm.Script("return 42;");', 'vm-sandbox-escape'), []);
  assert.deepEqual(scan('import vm from "node:vm";\nvm.compileFunction("return 42;");', 'vm-sandbox-escape'), []);
  assert.deepEqual(scan('import vm from "node:vm";\nnew vm.SourceTextModule("export {};");', 'vm-sandbox-escape'), []);
  assert.deepEqual(scan('import ivm from "isolated-vm";\nconst isolate = new ivm.Isolate();', 'vm-sandbox-escape'), []);
});

test('jwt-weak-secret-literal: reports short or weak literal secrets in jwt calls', () => {
  assert.equal(
    scan('import jwt from "jsonwebtoken";\njwt.sign({ sub: 1 }, "short-secret");', 'jwt-weak-secret-literal').length,
    1,
  );
  assert.equal(
    scan('import jwt from "jsonwebtoken";\nconst KEY = "my-secret";\njwt.verify(tok, KEY);', 'jwt-weak-secret-literal')
      .length,
    1,
  );
  assert.equal(
    scan(
      'import { jwtVerify } from "jose";\njwtVerify(tok, new TextEncoder().encode("weak"));',
      'jwt-weak-secret-literal',
    ).length,
    1,
  );
  assert.equal(
    scan(
      'import { JwtModule } from "@nestjs/jwt";\nJwtModule.register({ secret: "changeme-super-secret-value-123456" });',
      'jwt-weak-secret-literal',
    ).length,
    1,
  );
  assert.deepEqual(
    scan(
      'function verify(a: string, b: string) { return a + b; }\nverify("tok", "short");\nconst helper = { verify: (a: string, b: string) => a + b };\nhelper.verify("tok", "short");',
      'jwt-weak-secret-literal',
    ),
    [],
  );
});

test('jwt-weak-secret-literal: treats NestJS JwtService string payloads as payload, not secret', () => {
  assert.deepEqual(
    scan(
      'import { JwtService } from "@nestjs/jwt";\nfunction issue(jwt: JwtService) { return jwt.sign("user-id"); }',
      'jwt-weak-secret-literal',
    ),
    [],
  );
  const optionsSecret = scan(
    'import { JwtService } from "@nestjs/jwt";\nfunction issue(jwt: JwtService) { return jwt.sign({ sub: 1 }, { secret: "short" }); }',
    'jwt-weak-secret-literal',
  );
  assert.equal(optionsSecret.length, 1);
  assert.equal(optionsSecret[0].line, 2);
  assert.equal(optionsSecret[0].column, 73);
  assert.deepEqual(
    scan(
      'import { JwtService } from "@nestjs/jwt";\nfunction issue(jwt: JwtService, extra: object) { return jwt.sign({}, { secret: "short", ...extra }); }',
      'jwt-weak-secret-literal',
    ),
    [],
  );
  assert.deepEqual(
    scan(
      'import { JwtService } from "@nestjs/jwt";\nfunction issue(jwt: JwtService) { return jwt.sign({}, { secret: "short", ["sec" + "ret"]: "A9vK2mQ7xR4pL8nT6zW3cH5jB0dF1sYg" }); }',
      'jwt-weak-secret-literal',
    ),
    [],
  );
});

test('jwt-weak-secret-literal: allows env vars, PEM keys, and strong 32+ char secrets', () => {
  assert.deepEqual(
    scan('import jwt from "jsonwebtoken";\njwt.sign({ sub: 1 }, process.env.JWT_SECRET);', 'jwt-weak-secret-literal'),
    [],
  );
  assert.deepEqual(
    scan(
      'import jwt from "jsonwebtoken";\njwt.sign({ sub: 1 }, "K9#mP2$vL8@xQ5!wR7&zN4*jT6^cB3%yH");',
      'jwt-weak-secret-literal',
    ),
    [],
  );
  assert.deepEqual(
    scan(
      'import jwt from "jsonwebtoken";\njwt.sign({ sub: 1 }, "-----BEGIN PRIVATE KEY-----\\nMIIEvQ\\n-----END PRIVATE KEY-----");',
      'jwt-weak-secret-literal',
    ),
    [],
  );
  assert.deepEqual(
    scan(
      'import jwt from "jsonwebtoken";\nfunction testHelper() { const KEY = "short"; return KEY; }\nexport function verifyToken(tok: string, KEY: string) { return jwt.verify(tok, KEY); }',
      'jwt-weak-secret-literal',
    ),
    [],
  );
  assert.deepEqual(
    scan(
      'import jwt from "jsonwebtoken";\nconst KEY = "short";\nexport function verifyToken(tok: string, getKey: () => string) { let KEY = getKey(); return jwt.verify(tok, KEY); }',
      'jwt-weak-secret-literal',
    ),
    [],
  );
  assert.deepEqual(
    scan(
      'import jwt from "jsonwebtoken";\nconst KEY = "short";\nexport function verifyToken(tok: string, { KEY }: { KEY: string }) { return jwt.verify(tok, KEY); }',
      'jwt-weak-secret-literal',
    ),
    [],
  );
  assert.deepEqual(
    scan(
      'import jwt from "jsonwebtoken";\nconst KEY = "short";\nexport function verifyToken(tok: string, getKey: () => string) { try { run(); } catch ({ KEY }) { return jwt.verify(tok, KEY); } }',
      'jwt-weak-secret-literal',
    ),
    [],
  );
  assert.deepEqual(
    scan(
      'import jwt from "jsonwebtoken";\nconst KEY = "short";\nexport function verifyToken(tok: string, done: () => void) { function KEY() { return "k"; } return jwt.verify(tok, KEY, done); }',
      'jwt-weak-secret-literal',
    ),
    [],
  );
  assert.deepEqual(
    scan(
      'import jwt from "jsonwebtoken";\nconst KEY = "short";\nexport function verifyToken(tok: string, getKey: () => string) { if (tok) { var KEY = getKey(); } return jwt.verify(tok, KEY); }',
      'jwt-weak-secret-literal',
    ),
    [],
  );
  assert.deepEqual(
    scan(
      'import jwt from "jsonwebtoken";\nnamespace Auth {\n  const KEY = "K9#mP2$vL8@xQ5!wR7&zN4*jT6^cB3%yH";\n  export function verifyToken(tok: string) { return jwt.verify(tok, KEY); }\n}\nconst KEY = "short";',
      'jwt-weak-secret-literal',
    ),
    [],
  );
  assert.deepEqual(
    scan(
      'import jwt from "jsonwebtoken";\nnamespace Keys {\n  export const KEY = "K9#mP2$vL8@xQ5!wR7&zN4*jT6^cB3%yH";\n}\nconst KEY = "short";\nnamespace Auth {\n  import KEY = Keys.KEY;\n  export function verifyToken(tok: string) { return jwt.verify(tok, KEY); }\n}',
      'jwt-weak-secret-literal',
    ),
    [],
  );
  assert.equal(
    scan(
      'import jwt from "jsonwebtoken";\nnamespace Auth {\n  const KEY = "short";\n  export function verifyToken(tok: string) { return jwt.verify(tok, KEY); }\n}',
      'jwt-weak-secret-literal',
    ).length,
    1,
  );
});

test('graphql-batching-unbounded: reports GraphQL batching enabled without limits', () => {
  assert.equal(
    scan('new ApolloServer({ typeDefs, resolvers, allowBatchedHttpRequests: true });', 'graphql-batching-unbounded')
      .length,
    1,
  );
  assert.equal(scan('createYoga({ schema, batching: true });', 'graphql-batching-unbounded').length, 1);
  assert.equal(
    scan('GraphQLModule.forRoot({ allowBatchedHttpRequests: true });', 'graphql-batching-unbounded').length,
    1,
  );
});

test('graphql-batching-unbounded: allows disabled batching or batching with limits', () => {
  assert.deepEqual(
    scan('new ApolloServer({ typeDefs, resolvers, allowBatchedHttpRequests: false });', 'graphql-batching-unbounded'),
    [],
  );
  assert.deepEqual(scan('createYoga({ schema, batching: { limit: 5 } });', 'graphql-batching-unbounded'), []);
  assert.deepEqual(
    scan(
      'new ApolloServer({ typeDefs, resolvers, allowBatchedHttpRequests: true, validationRules: [depthLimit(5)] });',
      'graphql-batching-unbounded',
    ),
    [],
  );
});

test('express-cookie-auth-missing-csrf: reports cookie auth with state-changing routes and no CSRF', () => {
  const expressApp = [
    "import express from 'express';",
    "import cookieParser from 'cookie-parser';",
    'const app = express();',
    'app.use(cookieParser());',
    "app.post('/transfer', (req, res) => res.send('ok'));",
  ].join('\n');
  assert.equal(scan(expressApp, 'express-cookie-auth-missing-csrf').length, 1);

  const sessionApp = [
    "import express from 'express'; const app = express();",
    "import session from 'express-session';",
    "app.use(session({ secret: process.env.SESSION_SECRET, cookie: { sameSite: 'lax' } }));",
    "app.delete('/account', handler);",
  ].join('\n');
  assert.equal(scan(sessionApp, 'express-cookie-auth-missing-csrf').length, 1);
});

test('express-cookie-auth-missing-csrf: allows CSRF middleware, sameSite strict, or read-only routes', () => {
  const withCsrf = [
    "import express from 'express';",
    "import cookieParser from 'cookie-parser';",
    "import csurf from 'csurf';",
    'const app = express();',
    'app.use(cookieParser());',
    'app.use(csurf({ cookie: true }));',
    "app.post('/transfer', (req, res) => res.send('ok'));",
  ].join('\n');
  assert.deepEqual(scan(withCsrf, 'express-cookie-auth-missing-csrf'), []);

  const withStrict = [
    "import express from 'express'; const app = express();",
    "import session from 'express-session';",
    "app.use(session({ secret: process.env.SESSION_SECRET, cookie: { sameSite: 'strict' } }));",
    "app.post('/login', handler);",
  ].join('\n');
  assert.deepEqual(scan(withStrict, 'express-cookie-auth-missing-csrf'), []);

  const readOnly = [
    "import cookieParser from 'cookie-parser';",
    'app.use(cookieParser());',
    "app.get('/health', (req, res) => res.send('ok'));",
  ].join('\n');
  assert.deepEqual(scan(readOnly, 'express-cookie-auth-missing-csrf'), []);
});

test('CSRF coverage follows the mounted middleware and actual router, ignoring comments and unrelated receivers', () => {
  const setup = [
    "import express from 'express'; import cookies from 'cookie-parser'; import protection from 'csurf';",
    'const app = express(); const other = express();',
    'app.use(cookies()); // verifyCsrf is planned',
    "new Set().delete('not a route');",
    'other.use(protection());',
  ];
  const scanRoutes = (...lines: string[]) => scan([...setup, ...lines].join('\n'), 'express-cookie-auth-missing-csrf');
  assert.deepEqual(scanRoutes(), []);
  assert.equal(scanRoutes("app.post('/x', handler);")[0]?.line, 6);
  assert.deepEqual(scanRoutes("app.post('/x', protection(), handler);"), []);
  assert.equal(scanRoutes("app.post('/x', handler);", 'app.use(protection());').length, 1);
});

test('cookie and CSRF mounts respect literal path scope and Fastify hook registration', () => {
  const express = [
    "import express from 'express'; import cookies from 'cookie-parser'; import csrf from 'csurf';",
    'const router = express.Router();',
    "router.use('/api', cookies()); router.use('/api/secure', csrf());",
    "router.post('/api/write', handler);",
    "router.post('/api/secure/write', handler);",
    "router.post('/outside', handler);",
  ].join('\n');
  assert.deepEqual(
    scan(express, 'express-cookie-auth-missing-csrf').map(({ line }) => line),
    [4],
  );
  const fastify = [
    "import fastify from 'fastify'; import cookie from '@fastify/cookie'; import protection from '@fastify/csrf-protection';",
    'const app = fastify();',
    'app.register(cookie); app.register(protection);',
    "app.post('/a', handler);",
    "app.post('/b', {onRequest: app.csrfProtection}, handler);",
  ].join('\n');
  assert.deepEqual(
    scan(fastify, 'express-cookie-auth-missing-csrf').map(({ line }) => line),
    [4],
  );
});

test('CSRF findings distinguish incoming credential gates from response cookies and UI preferences', () => {
  const source = [
    "import express from 'express'; import cookies from 'cookie-parser';",
    'const app = express(); app.use(cookies());',
    "app.post('/refresh', (req, res) => { if (!req.cookies.refresh_token) return res.sendStatus(401); rotate(req.cookies.refresh_token); });",
    "app.post('/login', (req, res) => { res.cookie('session', login(req.body)); });",
    "app.post('/profile', (req, res) => { if (!req.cookies.theme) return; save(req.body); });",
    "app.patch('/settings', (req, res) => { if (!req.session.userId) throw new Error(); save(req.body); });",
  ].join('\n');
  const findings = scan(source, 'express-cookie-auth-missing-csrf');
  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [3, false],
      [4, true],
      [5, true],
      [6, false],
    ],
  );
});

test('CSRF credential gates recognise __Host-/__Secure- prefixed and constant-named cookies', () => {
  const source = [
    "import express from 'express'; import cookies from 'cookie-parser';",
    "const app = express(); app.use(cookies()); const SESSION_COOKIE = '__Host-session'; let theme = 'session';",
    "app.post('/a', (req, res) => { if (!req.cookies['__Secure-refresh_token']) return res.sendStatus(401); save(req.body); });",
    "app.post('/b', (req, res) => { if (!req.cookies[SESSION_COOKIE]) return res.sendStatus(401); save(req.body); });",
    "app.post('/c', (req, res) => { if (!req.cookies[theme]) return res.sendStatus(401); save(req.body); });",
    "app.post('/d', (req, res) => { if (!req.cookies['__Host-theme']) return res.sendStatus(401); save(req.body); });",
  ].join('\n');
  assert.deepEqual(
    scan(source, 'express-cookie-auth-missing-csrf').map(({ line, contextualReason }) => [
      line,
      Boolean(contextualReason),
    ]),
    [
      [3, false],
      [4, false],
      [5, true],
      [6, true],
    ],
  );
});

test('credential-consuming handlers follow transparent wrappers and direct cookie returns', () => {
  const source = [
    "import { Router } from 'express'; const app = Router();",
    'const wrap = (fn: any) => (req: any, res: any, next: any) => Promise.resolve(fn(req, res, next)).catch(next);',
    'const drop = (fn: any) => (req: any, res: any) => res.end();',
    'function current(req: any, mode: boolean) { if (mode) return req.body.token; return req.cookies[sessionKey]; }',
    'function bodyOnly(req: any) { record(req.cookies.session); return req.body.token; }',
    "app.post('/logout', wrap(async (req, res) => { const service = new AuthenticationService(); await service.logout(req.cookies[key]); }), respond);",
    "app.post('/refresh', wrap(async (req, res) => { const service = new AuthenticationService(); const token = current(req, req.body.mode); await service.refresh(token); }));",
    "app.post('/login', wrap(async (req, res) => { const service = new AuthenticationService(); await service.authenticate(bodyOnly(req)); res.cookie('session', token); }));",
    "app.post('/no-op', drop(async (req, res) => { const service = new AuthenticationService(); await service.logout(req.cookies[key]); }));",
    'const ignores = () => (req, res) => unknownHandler(req, res);',
    "app.post('/ignored', ignores(async (req, res) => { const service = new AuthenticationService(); await service.logout(req.cookies[key]); }));",
  ].join('\n');
  const found = scan(source, 'express-cookie-auth-missing-csrf');
  assert.deepEqual(
    found.map(({ line, contextualReason }) => [line, contextualReason]),
    [
      [6, 'A parent app, gateway or custom middleware may verify requests before this route.'],
      [7, 'A parent app, gateway or custom middleware may verify requests before this route.'],
    ],
  );
});

test('transparent wrappers follow immutable named credential callbacks by binding', async () => {
  const source = [
    "import { Router } from 'express';",
    "import { callback as imported } from './handlers.js';",
    'const app = Router();',
    'const wrap = (handler) => (req, res, next) => Promise.resolve(handler(req, res, next)).catch(next);',
    'const replaceRequest = (handler) => (req, res, next) => Promise.resolve(handler({}, res, next)).catch(next);',
    'const local = async (req) => { const service = new AuthenticationService(); await service.logout(req.cookies.session); };',
    'let mutable = async (req) => { const service = new AuthenticationService(); await service.logout(req.cookies.session); };',
    'mutable = async (req) => { const service = new AuthenticationService(); await service.logout(req.body.session); };',
    "app.post('/local', wrap(local));",
    "app.post('/imported', wrap(imported));",
    "app.post('/mutable', wrap(mutable));",
    "app.post('/different-request', replaceRequest(local));",
    '{',
    '  const local = async (req) => { const service = new AuthenticationService(); await service.logout(req.body.session); };',
    "  app.post('/shadowed', wrap(local));",
    '}',
    'const typedWrapper: typeof wrap = (_handler) => (_req, _res, _next) => Promise.resolve();',
    'const errorWrapper = (handler) => (error, req, res, next) => Promise.resolve(handler(error, req, res)).catch(next);',
    'const generator = function* (req) { const service = new AuthenticationService(); yield service.logout(req.cookies.session); };',
    'const alias = local;',
    'const aliasFactory = wrap;',
    'const explicitThis = async function (this: void, req) { const service = new AuthenticationService(); await service.logout(req.cookies.session); };',
    "app.post('/typed-wrapper', typedWrapper(local));",
    "app.post('/generator', wrap(generator));",
    "app.post('/error-wrapper', errorWrapper(local));",
    "app.post('/alias', aliasFactory(alias));",
    "app.post('/explicit-this', wrap(explicitThis));",
    'const defaultArgWrapper = (handler) => (req, res, next, extra = undefined) => Promise.resolve(handler(req, res, next)).catch(next);',
    "app.post('/default-argument-wrapper', defaultArgWrapper(local));",
  ].join('\n');
  const handlers = [
    'export const callback = async (req) => {',
    '  const service = new AuthenticationService();',
    '  await service.logout(req.cookies.session);',
    '};',
  ].join('\n');
  const verify = (program: ProgramAdapter, file: SourceFile) => {
    const found = collectPhase5SecurityFindings(program, file).filter(
      ({ ruleId }) => ruleId === 'express-cookie-auth-missing-csrf',
    );
    assert.deepEqual(
      found.map(({ line }) => line),
      [9, 10, 26, 27, 29],
    );
    assert.ok(found.every(({ contextualReason }) => contextualReason));
  };
  if (process.env.PERF_CHECK_TEST_NATIVE === '1') {
    const { withNativeFixture } = await import('../performance/native-fixture.js');
    withNativeFixture('main.ts', { 'main.ts': source, 'handlers.ts': handlers }, verify);
    return;
  }
  withProgram(source, { 'handlers.ts': handlers }, verify);
});

test('CSRF guards follow an immutable wrapper exported directly through a namespace import', async () => {
  const source = [
    "import express from 'express';",
    "import cookies from 'cookie-parser';",
    "import * as wrappers from './wrappers.js';",
    "import * as bridge from './bridge.js';",
    "import type * as types from './wrappers.js';",
    "import * as typeBridge from './type-bridge.js';",
    'const app = express();',
    'app.use(cookies());',
    'function makeHandler() {',
    '  return (req, res, next) => {',
    '    const user = sessions.get(req.cookies.token);',
    '    if (!user) return next(new Error());',
    '    return res.sendStatus(204);',
    '  };',
    '}',
    "app.post('/namespace', wrappers.wrap(makeHandler()));",
    "app.post('/mutable', wrappers.mutable(makeHandler()));",
    'const lookalike = { wrap: wrappers.wrap };',
    'lookalike.wrap = (_handler) => (_req, res) => res.sendStatus(204);',
    "app.post('/lookalike', lookalike.wrap(makeHandler()));",
    "app.post('/other-request', wrappers.otherRequest(makeHandler()));",
    "app.post('/re-export', bridge.wrap(makeHandler()));",
    "app.post('/type-only', types.wrap(makeHandler()));",
    "app.post('/type-only-re-export', typeBridge.wrap(makeHandler()));",
  ].join('\n');
  const files = {
    'wrappers.ts': [
      'export const wrap = (handler) => (req, res, next) => {',
      '  void Promise.resolve(handler(req, res, next)).catch(next);',
      '};',
      'export let mutable = wrap;',
      'mutable = (_handler) => (_req, res) => res.sendStatus(204);',
      'export const otherRequest = (handler) => (req, res, next) => handler({}, res, next);',
    ].join('\n'),
    'bridge.ts': "export { wrap } from './wrappers.js';",
    'type-bridge.ts': "export type { wrap } from './wrappers.js';",
  };
  const verify = (program: ProgramAdapter, file: SourceFile) => {
    const found = collectPhase5SecurityFindings(program, file).filter(
      ({ ruleId }) => ruleId === 'express-cookie-auth-missing-csrf',
    );
    assert.deepEqual(
      found.filter(({ contextualReason }) => !contextualReason).map(({ line }) => line),
      [16],
    );
    assert.deepEqual(
      found.filter(({ contextualReason }) => contextualReason).map(({ line }) => line),
      [17, 20, 21, 22, 23, 24],
    );
  };
  if (process.env.PERF_CHECK_TEST_NATIVE === '1') {
    const { withNativeFixture } = await import('../performance/native-fixture.js');
    withNativeFixture('main.ts', { 'main.ts': source, ...files }, verify);
    return;
  }
  withProgram(source, files, verify);
});

test('CSRF credential consumers use only ordered middleware on the application mounting their imported router', () => {
  const source = [
    "import { Router } from 'express';",
    'const router = Router();',
    'export default router;',
    "router.post('/refresh', (req, res) => { const service = new AuthenticationService(); service.refresh(req.cookies.session); });",
    "router.post('/login', (req, res) => { res.cookie('session', req.body.token); });",
    "router.post('/protected/update', (req, res) => { const service = new AuthenticationService(); service.refresh(req.cookies.session); });",
    "router.post('/sign-in', (req, res) => { const service = new AuthenticationService(); const token = service.login(req.body); res.cookie('session', token); res.send(req.cookies.display); });",
  ].join('\n');
  const setup = [
    "import express from 'express'; import cookies from 'cookie-parser'; import csrf from 'csurf';",
    "import mounted from './main.js'; import other from './other.js';",
    'const app = express(); const anotherApp = express();',
  ];
  const check = (statements: string[], filename = 'app.ts') =>
    withProgram(source, { [filename]: [...setup, ...statements].join('\n'), 'other.ts': source }, (program, file) =>
      collectPhase5SecurityFindings(program, file)
        .filter((finding) => finding.ruleId === 'express-cookie-auth-missing-csrf' && !finding.contextualReason)
        .map((finding) => finding.line),
    );
  assert.deepEqual(
    check(["app.use('/api', cookies());", "app.use('/api/protected', csrf());", "app.use('/api', mounted);"]),
    [4],
  );
  const unfilteredLines = withProgram(
    source,
    { 'app.ts': [...setup, "app.use('/api', cookies());", "app.use('/api', mounted);"].join('\n'), 'other.ts': source },
    (program, file) =>
      collectPhase5SecurityFindings(program, file)
        .filter((finding) => finding.ruleId === 'express-cookie-auth-missing-csrf')
        .map((finding) => finding.line),
  );
  assert.ok(!unfilteredLines.includes(5) && !unfilteredLines.includes(7), 'cookie-only issuers produce no warning');
  assert.deepEqual(
    check(['app.use(cookies());', "app.post('/api/refresh', csrf({ cookie: true }));", "app.use('/api', mounted);"]),
    [],
  );
  assert.deepEqual(
    check(["app.use('/api', (_req, res) => res.sendStatus(410));", 'app.use(cookies());', "app.use('/api', mounted);"]),
    [],
  );
  const terminalRoute = "app.post('/api/refresh', (_req, res) => res.sendStatus(410));";
  assert.deepEqual(check(['app.use(cookies());', terminalRoute, "app.use('/api', mounted);"]), [6]);
  assert.deepEqual(check(['app.use(cookies());', "app.use('/api', mounted);", terminalRoute]), [4, 6]);
  assert.deepEqual(check(["app.use('/api', mounted);", 'app.use(cookies());']), []);
  assert.deepEqual(check(['anotherApp.use(cookies());', "app.use('/api', mounted);"]), []);
  assert.deepEqual(check(['app.use(cookies());', "app.use('/api', other);"]), []);
  assert.deepEqual(check(['app.use(cookies());', 'if (enabled) app.use(csrf());', "app.use('/api', mounted);"]), []);
  assert.deepEqual(check(["app.use('/other', cookies());", "app.use('/api', mounted);"]), []);
  assert.deepEqual(check(['app.use(cookies());', "app.use('/api', mounted);"], 'app.test.ts'), []);
});

test('project middleware between the cookie parser and a mounted router keeps CSRF findings contextual', () => {
  const route =
    "router.post('/transfer', (req, res) => { const service = new AuthenticationService(); service.refresh(req.cookies.session); });";
  const router = (middleware: string[] = []) =>
    [
      "import { Router } from 'express';",
      "import { requireSameOrigin, oauthScopeGuard } from './guards.js';",
      'const router = Router();',
      'export default router;',
      ...middleware,
      route,
    ].join('\n');
  const guards = [
    "import { pinoHttp } from 'pino-http';",
    'export function requireSameOrigin(req: any, res: any, next: any) { if (req.headers.origin !== process.env.APP_ORIGIN) return res.sendStatus(403); next(); }',
    'export const sameOrigin = () => requireSameOrigin;',
    "export const sameOriginFactory = () => (req: any, res: any, next: any) => (req.get('origin') === process.env.APP_ORIGIN ? next() : res.sendStatus(403));",
    "export function oauthScopeGuard(req: any, _res: any, next: any) { if (req.accountability?.oauth && req.method !== 'GET') return next(new Error('forbidden')); next(); }",
    "export const createLogger = () => { const options = { redact: ['req.headers.cookie'] }; return pinoHttp(options); };",
    'export function delegatingGuard(req: any, res: any, next: any) { return verifyRequest(req) ? next() : res.sendStatus(403); }',
    'export function destructuredGuard({ path }: any, _res: any, next: any) { next(); }',
    "export function responseRequestGuard(_req: any, response: any, next: any) { return verifyRequest(response['req']) ? next() : response.sendStatus(403); }",
    'export function destructuredOrigin(req: any, res: any, next: any) { const { origin: site } = req.headers; return site === APP_ORIGIN ? next() : res.sendStatus(403); }',
    "function assertOrigin(req: any) { if (req.get('origin') !== APP_ORIGIN) throw new Error('rejected'); }",
    "function readReferer(req: any) { return req.get('referer'); }",
    'export function delegatedOrigin(req: any, _res: any, next: any) { assertOrigin(req); next(); }',
    'export function caughtOrigin(req: any, _res: any, next: any) { try { assertOrigin(req); } catch (error) { log(error); } next(); }',
    'export function cacheLookup(req: any, _res: any, next: any) { readReferer(req); next(); }',
    'export const readCredentials = (req: any, _res: any, next: any) => { req.token = req.headers.authorization ?? req.cookies[sessionName]; next(); };',
    'const wrap = (handler: any) => (req: any, res: any, next: any) => Promise.resolve(handler(req, res, next)).catch(next);',
    'export const wrappedPath = wrap((req: any, _res: any, next: any) => { if (!ready) throw new Error(req.path); next(); });',
    'export const wrappedGuard = wrap((req: any, res: any, next: any) => req.body._csrf === req.cookies.csrf ? next() : res.sendStatus(403));',
    "export const optionalOrigin = (options: any) => (options.disabled ? (_req: any, _res: any, next: any) => next() : (req: any, res: any, next: any) => (req.get('origin') === process.env.APP_ORIGIN ? next() : res.sendStatus(403)));",
    'export const makeGuard = sameOrigin;',
    'function buildFactory(): any { return sameOrigin; }',
    'export const builtGuard = buildFactory();',
  ].join('\n');
  const check = (statements: string[], routerSource = router()) =>
    withProgram(
      routerSource,
      {
        'app.ts': [
          "import express from 'express'; import cookies from 'cookie-parser'; import rateLimit from 'express-rate-limit';",
          "import mounted from './main.js'; import { requireSameOrigin, sameOrigin, sameOriginFactory, oauthScopeGuard, createLogger, delegatingGuard, destructuredGuard, destructuredOrigin, delegatedOrigin, caughtOrigin, cacheLookup, responseRequestGuard, readCredentials, wrappedPath, wrappedGuard, optionalOrigin, makeGuard, builtGuard } from './guards.js';",
          'const app = express();',
          'const guard = sameOrigin();',
          'const limiter = rateLimit();',
          ...statements,
        ].join('\n'),
        'guards.ts': guards,
        'node_modules/express-rate-limit/index.d.ts':
          'export default function rateLimit(): (req: any, res: any, next: any) => void;',
        'node_modules/pino-http/index.d.ts':
          'export function pinoHttp(options: object): (req: any, res: any, next: any) => void;',
      },
      (program, file) =>
        collectPhase5SecurityFindings(program, file)
          .filter((finding) => finding.ruleId === 'express-cookie-auth-missing-csrf')
          .map((finding) => [finding.line, Boolean(finding.contextualReason)]),
    );
  const mount = "app.use('/api', mounted);";
  assert.deepEqual(check(['app.use(cookies());', mount]), [[5, false]]);
  for (const middleware of [
    'app.use(requireSameOrigin);',
    'app.use(sameOrigin());',
    'app.use(guard);',
    "app.use('/api', [requireSameOrigin]);",
    'app.use(sameOriginFactory());',
    // Middleware whose request handling cannot be read stays a possible check.
    'app.use(delegatingGuard);',
    'app.use(destructuredGuard);',
    'app.use(destructuredOrigin);',
    'app.use(delegatedOrigin);',
    'app.use(responseRequestGuard);',
    'app.use(wrappedGuard);',
    'app.use([cookies(), delegatingGuard]);',
    "app.use((req, res, next) => req.get('origin') === process.env.APP_ORIGIN ? next() : res.sendStatus(403));",
    // A returned conditional is not followed, so either branch may be the check.
    'app.use(optionalOrigin({ disabled: false }));',
    // A called alias resolves to the factory; a factory built at runtime cannot be read.
    'app.use(makeGuard());',
    'app.use(builtGuard());',
  ]) {
    assert.deepEqual(check(['app.use(cookies());', middleware, mount]), [[5, true]], middleware);
  }
  for (const middleware of [
    'app.use(express.json());',
    'app.use((req, res, next) => express.json({ verify: (parsed, _res, buffer) => { parsed.rawBody = buffer; } })(req, res, next));',
    'app.use(limiter);',
    "app.use('/other', requireSameOrigin);",
    'app.use(oauthScopeGuard);',
    'app.use(readCredentials);',
    'app.use(caughtOrigin);',
    'app.use(cacheLookup);',
    'app.use(wrappedPath);',
    'app.use(createLogger());',
    "if (process.env.SERVE_APP) { const sendHtml = (_req: any, res: any) => res.send('<html>'); app.use('/admin/*', sendHtml); }",
  ]) {
    assert.deepEqual(check(['app.use(cookies());', middleware, mount]), [[5, false]], middleware);
  }
  assert.deepEqual(check(['app.use(cookies());', mount], router(['router.use(requireSameOrigin);'])), [[6, true]]);
  assert.deepEqual(check(['app.use(cookies());', mount], router(['router.use(oauthScopeGuard);'])), [[6, false]]);
});

test('a project factory that returns CSRF middleware protects the routes mounted after it', () => {
  const check = (
    middleware: string[],
    factory = 'export function csrfProtection() { return csurf({ cookie: true }); }',
    method = 'post',
  ) =>
    withProgram(
      [
        "import express from 'express'; import cookies from 'cookie-parser'; import fallback, { csrfProtection } from './security.js';",
        'const app = express();',
        'app.use(cookies());',
        ...middleware,
        `app.${method}('/transfer', (req, res) => { const service = new AuthenticationService(); service.refresh(req.cookies.session); });`,
      ].join('\n'),
      {
        'security.ts': [
          "import csurf from 'csurf'; import { doubleCsrf } from 'csrf-csrf';",
          'const fallback = () => csurf({ cookie: true }); export default fallback;',
          factory,
        ].join('\n'),
      },
      (program, file) =>
        collectPhase5SecurityFindings(program, file)
          .filter((finding) => finding.ruleId === 'express-cookie-auth-missing-csrf')
          .map((finding) => [finding.line, Boolean(finding.contextualReason)]),
    );
  assert.deepEqual(check([]), [[4, false]]);
  assert.deepEqual(check(['app.use(csrfProtection());']), []);
  assert.deepEqual(check(["app.use('/transfer', [cookies(), csrfProtection()]);"]), []);
  assert.deepEqual(check(['app.use(/^scope/, csrfProtection());']), [[5, true]]);
  assert.deepEqual(check(['const scope = mountPath(); app.use(scope, csrfProtection());']), [[5, true]]);
  assert.deepEqual(check(['app.use(fallback());']), []);
  const returningLocal = 'export function csrfProtection() { const guard = csurf({ cookie: true }); return guard; }';
  assert.deepEqual(check(['app.use(csrfProtection());'], returningLocal), []);
  const returningChain = 'export function csrfProtection() { const chain = [csurf()]; return chain; }';
  assert.deepEqual(check(['app.use(csrfProtection());'], returningChain), []);
  const changedChain =
    'export function csrfProtection() { const chain = [csurf()]; reconfigure(chain); return chain; }';
  assert.deepEqual(check(['app.use(csrfProtection());'], changedChain), [[5, false]]);
  const aliasedChain =
    'export function csrfProtection() { const chain = [csurf()]; const alias = chain; reconfigure(alias); return alias; }';
  assert.deepEqual(check(['app.use(csrfProtection());'], aliasedChain), [[5, false]]);
  const mutable =
    'export function csrfProtection() { let guard = csurf({ cookie: true }); guard = replacement; return guard; }';
  assert.deepEqual(check(['app.use(csrfProtection());'], mutable), [[5, false]]);
  const tokenHelper =
    'export function csrfProtection() { const { generateToken: token } = doubleCsrf({}); return token; }';
  assert.deepEqual(check(['app.use(csrfProtection());'], tokenHelper), [[5, false]]);
  const renamedGuard =
    'export function csrfProtection() { const { doubleCsrfProtection: guard } = doubleCsrf({}); return guard; }';
  assert.deepEqual(check(['app.use(csrfProtection());'], renamedGuard), []);
  const restricted = 'export function csrfProtection() { return csurf({ ignoreMethods: ["POST"] }); }';
  assert.deepEqual(check(['app.use(csrfProtection());'], restricted), [[5, false]]);
  assert.deepEqual(check(['app.use(csrfProtection());'], restricted, 'put'), []);
  const configurable = 'export function csrfProtection() { return csurf({ ignoreMethods: defaultMethods() }); }';
  assert.deepEqual(check(['app.use(csrfProtection());'], configurable), [[5, false]]);
});

test('cookie credential consumers inherit an ordered parser through a mounted router factory', () => {
  const source = (inside = '', returned = 'router') =>
    [
      "import { Router } from 'express'; import csrf from 'csurf';",
      'export function make() {',
      '  const router = Router(); const other = Router();',
      inside,
      "  router.post('/refresh', (req, res) => { const service = new AuthenticationService(); service.refresh(req.cookies.session); });",
      "  router.post('/sign-in', (req, res) => { res.cookie('session', req.body.token); });",
      `  return ${returned}; }`,
    ].join('\n');
  const app = ['app.use(cookies());', "app.use('/api', parent);"];
  const direct = "parent.use('/provider', aliased());";
  const chosen = [
    'for (const provider of readConfig()) {',
    '  let selected;',
    "  switch (provider.kind) { case 'local': selected = aliased(); break; }",
    '  if (!selected) { continue; }',
    '  parent.use(`/provider/${provider.name}`, selected);',
    '}',
  ].join('\n');
  const check = (mount: string, steps = app, child = source()) =>
    withProgram(
      child,
      {
        'factory.ts': "export { make as build } from './main.js';",
        'parent.ts': [
          "import { Router } from 'express'; import csrf from 'csurf'; import { build as aliased } from './factory.js';",
          'const parent = Router(); export default parent;',
          mount,
        ].join('\n'),
        'app.ts': [
          "import express from 'express'; import cookies from 'cookie-parser'; import csrf from 'csurf'; import parent from './parent.js';",
          'const app = express();',
          ...steps,
        ].join('\n'),
      },
      (program, file) =>
        collectPhase5SecurityFindings(program, file)
          .filter((finding) => finding.ruleId === 'express-cookie-auth-missing-csrf' && !finding.contextualReason)
          .map(({ line }) => line),
    );
  assert.deepEqual(check(direct), [5]);
  assert.deepEqual(check("parent.use('/provider', (_req, res) => res.sendStatus(410));\n" + direct), []);
  assert.deepEqual(check(chosen), [5]);
  assert.deepEqual(check("parent.post('/provider/refresh', csrf({ cookie: true }));\n" + direct), []);
  const stopHelper = "function installStop() { parent.use('/provider', (_req, res) => res.sendStatus(410)); }";
  assert.deepEqual(check('installStop();\n' + direct + '\n' + stopHelper), []);
  assert.deepEqual(check(chosen, [...app].reverse()), []);
  assert.deepEqual(check(chosen, [app[0], "app.use('/api/private', csrf());", app[1]]), []);
  const scopeGuard =
    "function scopeGuard(req: any, _res: any, next: any) { if (req.accountability?.oauth && req.method !== 'GET') return next(new Error('forbidden')); next(); }";
  assert.deepEqual(check(chosen, [app[0], 'app.use(scopeGuard);', app[1], scopeGuard]), [5]);
  const originGuard =
    'function originGuard(req: any, res: any, next: any) { if (req.headers.origin !== process.env.APP_ORIGIN) return res.sendStatus(403); next(); }';
  assert.deepEqual(check(chosen, [app[0], 'app.use(originGuard);', app[1], originGuard]), []);
  assert.deepEqual(check('function protect() { parent.use(csrf()); } protect(); ' + chosen), []);
  assert.deepEqual(check(chosen, app, source('if (enabled) router.use(csrf());')), []);
  assert.deepEqual(check(chosen, app, source('', 'other')), []);
  assert.deepEqual(check(chosen.replace('provider.kind', "'different'")), []);
  assert.deepEqual(check(chosen.replace('readConfig()', '[]')), []);
  assert.deepEqual(check(chosen.replace('if (!selected)', 'selected = other(); if (!selected)')), []);
  assert.deepEqual(check(chosen.replace('aliased()', 'unrelated()')), []);
  assert.deepEqual(check(direct, app, source("router.post('/refresh', csrf({ cookie: true }));")), []);
  const injectedFactory = [
    "import { Router } from 'express'; import csrf from 'csurf';",
    'export function make(protection) {',
    '  const router = Router();',
    '  router.use(protection);',
    "  router.post('/refresh', (req, res) => { const service = new AuthenticationService(); service.refresh(req.cookies.session); });",
    '  return router; }',
  ].join('\n');
  assert.deepEqual(check("parent.use('/provider', aliased(csrf({ cookie: true })));", app, injectedFactory), []);
});

test('CSRF cookie middleware after a handler that cannot call next is ignored', () => {
  const source = [
    "import express from 'express'; import cookies from 'cookie-parser';",
    'const app = express();',
    "app.post('/x', (req, res) => res.sendStatus(200), [cookies()]);",
    "app.post('/y', [cookies()], (req, res) => res.sendStatus(200));",
  ].join('\n');
  assert.deepEqual(
    scan(source, 'express-cookie-auth-missing-csrf').map(({ line }) => line),
    [4],
  );
});

test('CSRF middleware after a rest-parameter handler that may forward next is still analyzed', () => {
  const source = [
    "import express from 'express'; import cookies from 'cookie-parser'; import csrf from 'csurf';",
    'const app = express(); app.use(cookies());',
    "app.post('/x', (...args) => args[2](), csrf(), (req, res) => res.sendStatus(200));",
  ].join('\n');
  assert.deepEqual(scan(source, 'express-cookie-auth-missing-csrf'), []);
});

test('CSRF protection is recognized in arrays, csrf-csrf, csrf-sync and Fastify addHook; unknown mount paths add no cookie scope', () => {
  const express = [
    "import express from 'express'; import cookies from 'cookie-parser'; import csrf from 'csurf';",
    "import { doubleCsrf } from 'csrf-csrf'; import { csrfSync } from 'csrf-sync';",
    'const { doubleCsrfProtection } = doubleCsrf({}); const { csrfSynchronisedProtection } = csrfSync({});',
    'const app = express(); const other = express(); const third = express(); const router = express.Router();',
    'app.use([cookies(), csrf()]);',
    "app.post('/a', handler);",
    "other.use(cookies()); other.post('/b', [doubleCsrfProtection], handler); other.post('/c', csrfSynchronisedProtection, handler);",
    "third.use(cookies(), doubleCsrfProtection); third.post('/d', handler);",
    "router.post('/logout', async (req) => { const service = new AuthenticationService(); await service.logout(req.cookies[key]); });",
    "const scoped = express(); scoped.use(['/public'], cookies()); scoped.use(/^\\/public/, cookies()); scoped.post('/x', handler);",
    "const wrapped = express(); wrapped.use(cookies()); wrapped.post('/w', [csrf()], handler); wrapped.post('/v', handler, [csrf()]);",
  ].join('\n');
  assert.deepEqual(
    scan(express, 'express-cookie-auth-missing-csrf').map(({ line, contextualReason }) => [
      line,
      Boolean(contextualReason),
    ]),
    [[9, true]],
  );
  const fastify = [
    "import fastify from 'fastify'; import cookie from '@fastify/cookie'; import protection from '@fastify/csrf-protection';",
    'const app = fastify(); const other = fastify();',
    "app.register(cookie); app.register(protection); app.addHook('onRequest', app.csrfProtection);",
    "app.post('/a', handler);",
    "other.register(cookie); other.register(protection); other.addHook('onSend', other.csrfProtection);",
    "other.post('/b', handler);",
    "other.post('/c', {preHandler: [other.csrfProtection]}, handler);",
  ].join('\n');
  assert.deepEqual(
    scan(fastify, 'express-cookie-auth-missing-csrf').map(({ line }) => line),
    [6],
  );
});

test('origin predicates must return the membership result directly', () => {
  const declarations = ['function', 'async function', 'function*', 'async function*'];
  const label = '`${origin}/status`';
  const source = declarations
    .map((declaration, index) =>
      [
        `${declaration} member${index}(value: string) { return ['https://ready.example'].includes(value); }`,
        `function label${index}(origin: string) { if (member${index}(origin)) return ${label}; }`,
      ].join('\n'),
    )
    .join('\n');
  const matches = withProgram(source, {}, (program, sourceFile) => {
    const results: boolean[] = [];
    walkNodes(sourceFile, (node) => {
      if (ts.isTemplateExpression(node)) results.push(isAllowedOriginPrefix(node, node, program.getTypeChecker()));
    });
    return results;
  });
  assert.deepEqual(matches, [true, false, false, false]);
});

test('origin prefix rejects origins reassigned in their declaring function', () => {
  const source = [
    'function prepare(origin: string) {',
    '  const target = `${origin}/status`;',
    "  origin = 'https://ready.example';",
    '  return () => {',
    "    if (['https://ready.example'].includes(origin)) {",
    '      return fetch(target);',
    '    }',
    '  };',
    '}',
  ].join('\n');
  const matched = withProgram(source, {}, (program, sourceFile) => {
    let result = false;
    walkNodes(sourceFile, (node) => {
      if (ts.isCallExpression(node) && ts.isIdentifier(node.expression) && node.expression.text === 'fetch') {
        result = isAllowedOriginPrefix(node, node.arguments[0], program.getTypeChecker());
      }
    });
    return result;
  });
  assert.equal(matched, false);
});

test('guarded host-only closure stays quiet when declaring scope reassigns parameter before guard', () => {
  const source = [
    "import http from 'node:http';",
    "import express from 'express';",
    'const app = express();',
    'function prepare(host: string) {',
    '  host = host.trim();',
    '  return () => {',
    "    if (host === 'ready.example') {",
    "      http.request({ hostname: host, path: '/status' });",
    '    }',
    '  };',
    '}',
    "app.get('/check', (req, res) => {",
    '  prepare(String(req.query.host))();',
    "  res.send('ok');",
    '});',
  ].join('\n');
  assert.deepEqual(
    lint(source).filter(({ ruleId }) => ruleId === 'ssrf-request-url'),
    [],
  );
});

test('fixed request destinations distinguish query data, first-hop authorization and redirect policy', () => {
  const source = [
    "function approved(origin: string) { const allowed = ['https://ready.example', 'https://backup.example']; return allowed.includes(origin); }",
    "app.get('/check', (req, res) => {",
    '  const code = req.query.code;',
    "  const query = new URLSearchParams({code, redirect_uri: 'https://app.example/finished'});",
    '  fetch(`https://ready.example/status?${query.toString()}`);',
    '  fetch(`https://ready.example/status?code=${encodeURIComponent(code)}`);',
    '  fetch(`https://ready.example/status?next=${encodeURIComponent(req.query.next)}`);',
    '  fetch(`https://ready.example/status?code=${code}`);',
    '  fetch(`https://ready.example/${req.query.path}`);',
    '  const { origin } = req.query;',
    '  if (!approved(origin)) return;',
    '  const approvedRequest = `${origin}/status`;',
    '  fetch(approvedRequest);',
    '});',
    "app.get('/different', (req, res) => {",
    '  const origin = String(req.query.origin);',
    '  if (approved(req.query.backup)) fetch(`${origin}/status`);',
    '});',
  ].join('\n');
  const findings = lint(source);
  assert.deepEqual(
    findings
      .filter(({ ruleId }) => ruleId === 'ssrf-request-url')
      .map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [[17, false]],
  );
  assert.deepEqual(
    findings
      .filter(({ ruleId }) => ruleId === 'ssrf-redirect-bypass')
      .map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [5, true],
      [6, true],
      [7, false],
      // Unencoded values after a fixed host can add path or query but cannot change the host.
      [8, true],
      [9, true],
      [13, false],
      [17, false],
    ],
  );
});

test('redirect candidates retain their default level for navigation keys and unknown request options', () => {
  const source = [
    "import express from 'express'; const app = express();",
    "app.get('/status', (req, res) => {",
    '  fetch(`https://ready.example/status?nextUrl=${encodeURIComponent(req.query.next)}`);',
    '  fetch(`https://ready.example/status?code=${encodeURIComponent(req.query.code)}`, req.options);',
    '  fetch(`https://ready.example/status?code=${encodeURIComponent(req.query.code)}`, { method: "POST" });',
    '  const fields = new URLSearchParams({ code: req.query.code, callback: configuredDestination() });',
    '  fetch(`https://ready.example/status?${fields.toString()}`);',
    '});',
  ].join('\n');
  const findings = lint(source);
  assert.deepEqual(
    findings.filter((finding) => finding.ruleId === 'ssrf-request-url'),
    [],
  );
  assert.deepEqual(
    findings
      .filter((finding) => finding.ruleId === 'ssrf-redirect-bypass')
      .map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [3, false],
      [4, false],
      [5, true],
      [7, false],
    ],
  );
});

test('fixed redirect values and destination-neutral fetch options keep query-only requests contextual', () => {
  const source = [
    "import express from 'express'; import { APP_ORIGIN } from './config'; const app = express();",
    "declare function configuredOrigin(): string; const CALLBACK = 'https://app.example/done';",
    "app.get('/status', (req, res) => {",
    '  const search = new URLSearchParams({ q: req.query.q, limit: "1" });',
    "  fetch(`https://ready.example/search?${search.toString()}`, { method: 'GET', headers: { Accept: 'json' } });",
    '  const token = new URLSearchParams({ code: req.query.code, redirect_uri: `${APP_ORIGIN}/done` });',
    "  fetch(`https://ready.example/token?${token.toString()}`, { method: 'POST' });",
    '  const constant = new URLSearchParams({ code: req.query.code, redirect_uri: CALLBACK });',
    "  fetch(`https://ready.example/token?${constant.toString()}`, { method: 'POST' });",
    '  const following = new URLSearchParams({ q: req.query.q });',
    "  fetch(`https://ready.example/search?${following.toString()}`, { method: 'GET', redirect: 'follow' });",
    '  const called = new URLSearchParams({ code: req.query.code, redirect_uri: `${configuredOrigin()}/done` });',
    "  fetch(`https://ready.example/token?${called.toString()}`, { method: 'POST' });",
    '});',
  ].join('\n');
  assert.deepEqual(
    lint(source, { 'config.ts': "export const APP_ORIGIN = 'https://app.example';" })
      .filter((finding) => finding.ruleId === 'ssrf-redirect-bypass')
      .map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [5, true],
      [7, true],
      [9, true],
      [11, false],
      [13, false],
    ],
  );
});

test('express-cookie-auth-missing-csrf: follows ReturnType<typeof express> app params and asyncHandler factory handlers', () => {
  const source = [
    "import express from 'express';",
    "import cookieParser from 'cookie-parser';",
    "import csurf from 'csurf';",
    'declare const authenticatedUsers: { get(token?: string): { data: { id: number } } | undefined };',
    'const asyncHandler = (fn: (req: any, res: any, next: any) => any) => (req: any, res: any, next: any) => {',
    '  void Promise.resolve(fn(req, res, next)).catch(next);',
    '};',
    'function updateUserProfile() {',
    '  return async (req: any, res: any, next: any) => {',
    '    const loggedInUser = authenticatedUsers.get(req.cookies.token);',
    '    if (!loggedInUser) {',
    "      next(new Error('Blocked'));",
    '      return;',
    '    }',
    "    res.send('ok');",
    '  };',
    '}',
    'function bearerOnly() {',
    '  return async (req: any, res: any) => {',
    '    const auth = req.headers.authorization;',
    '    if (!auth) return res.sendStatus(401);',
    "    res.send('ok');",
    '  };',
    '}',
    'function configureApp(app: ReturnType<typeof express>) {',
    "  app.use(cookieParser('secret'));",
    "  app.post('/profile', asyncHandler(updateUserProfile()));",
    "  app.post('/profile-csrf', csurf(), asyncHandler(updateUserProfile()));",
    "  app.post('/bearer', asyncHandler(bearerOnly()));",
    "  app.post('/persist', asyncHandler(persistOnly()));",
    '}',
    'declare const db: { insert(row: object): Promise<boolean> };',
    'function persistOnly() {',
    '  return async (req: any, res: any) => {',
    '    const saved = await db.insert({ token: req.cookies.token });',
    '    if (!saved) return res.sendStatus(500);',
    "    res.send('ok');",
    '  };',
    '}',
  ].join('\n');
  const csrfFindings = scan(source, 'express-cookie-auth-missing-csrf');
  const defaultLines = csrfFindings.filter((f) => !f.contextualReason).map((f) => f.line);
  assert.deepEqual(defaultLines, [27]);
});

test('server-action-missing-auth: credential checks are contextual, other unauthenticated writes are not', () => {
  const passwordGate = [
    "'use server';",
    'export async function verifyPassword(data: FormData) {',
    '  await db.link.findUnique({ where: { id: data.get("id") } });',
    '}',
  ].join('\n');
  const [gate] = scan(passwordGate, 'server-action-missing-auth');
  assert.ok(gate.contextualReason);
  const verifiesArgument = [
    "'use server';",
    'export async function loadPage(grant: string) {',
    '  const claims = verifyGrant(grant);',
    '  return claims ? render(claims) : null;',
    '}',
  ].join('\n');
  assert.ok(scan(verifiesArgument, 'server-action-missing-auth')[0].contextualReason);
  const unrelatedVerify = [
    "'use server';",
    'export async function saveItem(grant: string, id: string) {',
    '  verifyGrant(process.env.KEY);',
    '  await db.item.update({ where: { id }, data: { grant } });',
    '}',
  ].join('\n');
  assert.equal(scan(unrelatedVerify, 'server-action-missing-auth')[0].contextualReason, undefined);
  const generate = [
    "'use server';",
    'export async function generateFilters(prompt: string) {',
    '  return ai(prompt);',
    '}',
  ].join('\n');
  assert.equal(scan(generate, 'server-action-missing-auth')[0].contextualReason, undefined);
});
