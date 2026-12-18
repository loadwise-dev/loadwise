import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf, defaultFindingsOf } from './exposure-helpers.js';
import { lintWithoutTypes, sourceFileNamed } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import { analyzeFile } from '../../lib/security/analyze.js';

const ruleId = 'secret-in-url-query';
const header = [
  "import express from 'express';",
  'const app = express();',
  'declare const apiKey: string;',
  'declare const base: string;',
  'declare const axios: any;',
].join('\n');

test('credentials read from the query string in handlers are reported', () => {
  const source = [
    header,
    "app.get('/a', (req, res) => { res.send(req.query.password); });",
    "app.get('/b', (req, res) => { res.send(req.query.api_key); });",
    "app.get('/c', (req, res) => { res.send(req.query.token); });",
    "app.get('/d', (req, res) => { res.send(new URL(req.url).searchParams.get('access_token')); });",
  ].join('\n');
  assert.equal(defaultFindingsOf(ruleId, source).length, 4);
});

test('only the request query supplies credentials in an Express handler', () => {
  const source = [
    header,
    "app.get('/items', (req, res) => {",
    "  const preferences = { query: { token: 'placeholder', expires: 1 } };",
    '  const configuredToken = preferences.query.token;',
    '  const expiration = preferences.query.expires;',
    '  const token = req.query.token;',
    '  const request = req;',
    '  const apiKey = request.query.apiKey;',
    '  { const req = preferences; res.send(req.query.token); }',
    '  return res.send({ configuredToken, expiration, token, apiKey });',
    '});',
  ].join('\n');
  const findings = findingsOf(ruleId, source);
  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, contextualReason ?? null]),
    [
      [10, null],
      [12, null],
    ],
  );
});

test('recognizes an imported NextApiRequest on an injected helper parameter without dependencies', () => {
  const source = [
    "import type { NextApiRequest } from 'next';",
    "import type { NextApiRequest as Settings } from './settings.js';",
    'export function getKey(req: NextApiRequest, scopes: string[] = []) {',
    '  return [req.query.apiKey, scopes];',
    '}',
    'export function inspect(req: Settings, scopes: string[] = []) {',
    '  return [req.query.apiKey, scopes];',
    '}',
  ].join('\n');
  const findings = lintWithoutTypes(source, {
    'settings.ts': 'export interface NextApiRequest { query: { apiKey: string } }',
  }).filter((finding) => finding.ruleId === ruleId);
  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, contextualReason ?? null]),
    [[4, null]],
  );
});

test('recognizes the first parameter of an imported Express RequestHandler without dependencies', () => {
  const source = [
    "import type { RequestHandler } from 'express';",
    "import type { RequestHandler as Inspect } from './settings.js';",
    'export const readToken: RequestHandler = (req, _res, next) => {',
    "  if (req.query['access_token']) {",
    "    const value = req.query['access_token'];",
    '    return next();',
    '  }',
    '  return next();',
    '};',
    'export const readKey: RequestHandler = (incoming, outgoing, next) => incoming.query.apiKey;',
    'export const inspect: Inspect = (settings) => settings.query.access_token;',
  ].join('\n');
  const findings = lintWithoutTypes(source, {
    'settings.ts': 'export type RequestHandler = (settings: { query: { access_token: string } }) => string;',
  }).filter((finding) => finding.ruleId === ruleId);
  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, contextualReason ?? null]),
    [
      [4, null],
      [5, null],
      [10, null],
    ],
  );
});

test('Koa query fields stay attributable to the context and request', () => {
  const source = [
    "import Koa from 'koa';",
    'const app = new Koa();',
    'app.use(async (ctx) => {',
    "  const settings = { query: { token: 'placeholder' } };",
    '  ctx.body = [ctx.query.apiKey, ctx.request.query.password, settings.query.token];',
    '});',
  ].join('\n');
  const findings = lintWithoutTypes(source).filter((finding) => finding.ruleId === ruleId);
  assert.equal(findings.length, 2);
  assert.ok(findings.every(({ line, contextualReason }) => line === 5 && !contextualReason));
});

test('Nest @Query credential parameters are reported', () => {
  const source = [
    "import { Controller, Get, Query } from '@nestjs/common';",
    '@Controller()',
    'class Accounts {',
    "  @Get('login') login(@Query('password') password: string, @Query('page') page: string) { return password; }",
    '}',
  ].join('\n');
  assert.equal(defaultFindingsOf(ruleId, source).length, 1);
});

test('link tokens are contextual, other query reads are quiet', () => {
  const source = [
    header,
    "app.get('/verify-email', (req, res) => { res.send(req.query.token); });",
    "app.get('/e', (req, res) => { res.send(req.query.page); res.send(req.query.key); });",
    'const outside = (request: any) => request.query.password;',
  ].join('\n');
  const findings = findingsOf(ruleId, source);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].contextualReason);
});

test('a token read beside an expiry query is a signed link, everything else still reports in full', () => {
  const nest = (route: string, params: string, body = 'return 1;', classDecorators = '') =>
    [
      "import { Controller, Get, Query, Req, UseGuards } from '@nestjs/common';",
      classDecorators,
      `@Controller('${route}')`,
      'class C {',
      `  @Get(':id') deliver(${params}) { ${body} }`,
      '}',
    ].join('\n');
  // The single finding sits on the handler line, 5 once the decorator slot is counted.
  const reasonOf = (source: string) => {
    const findings = findingsOf(ruleId, source);
    assert.equal(findings.length, 1);
    assert.equal(findings[0].line, 5);
    return findings[0].contextualReason;
  };
  const tokenOnly = "@Query('token') token: string";
  assert.ok(reasonOf(nest('dev/local-download', "@Query('expires') expires: string, " + tokenOnly)));
  assert.ok(
    reasonOf(nest('accounts', tokenOnly + ', @Req() req: { query: { exp?: string } }', 'return req.query.exp;')),
  );
  assert.ok(reasonOf(nest('accounts', tokenOnly, "return new URL(u).searchParams.get('expiry');")));
  // A download route alone says nothing about the token's lifetime.
  assert.equal(reasonOf(nest('files/download', tokenOnly)), undefined);
  assert.equal(reasonOf(nest('accounts', tokenOnly, "logger.info('expires');")), undefined);
  const nestedExpiryRead = 'const helper = (other: any) => other.query.exp; return token;';
  assert.equal(reasonOf(nest('accounts', tokenOnly, nestedExpiryRead)), undefined);
  assert.equal(reasonOf(nest('accounts', tokenOnly, 'return 1;', '@UseGuards(VerifyJwtGuard)')), undefined);
  assert.equal(
    reasonOf(nest('files/download', "@Query('expires') e: string, @Query('apiKey') key: string")),
    undefined,
  );
});

test('download and authorization responses inform advice without proving token lifetime or scope', () => {
  const source = [
    "import { Controller, Get, Post, Query } from '@nestjs/common';",
    "import type { Request, Response } from 'express';",
    '@Controller() class Links {',
    "  @Get() download(@Query('token') token: string, res: Response) { res.attachment('items.csv'); }",
    "  @Get('/authorize') login(req: Request, res: Response) { consume(req.query.token); res.redirect(target); }",
    '  @Get() ordinary(req: Request, res: Response) { consume(req.query.token); res.redirect(target); }',
    '  @Post() upload(req: Request, res: Response) { consume(req.query.token); res.attachment(); }',
    '  @Get() nested(req: Request, res: Response) { consume(req.query.token); return () => res.attachment(); }',
    '  @Get() other(req: Request, result: any) { consume(req.query.token); result.attachment(); }',
    '  @Get() exportData(req: Request, res: Response) { consume(req.query.apiKey); res.attachment(); }',
    '  @Get() local(req: Request) { consume(req.query.token); const other: Response = mock(); other.download(path); }',
    '}',
  ].join('\n');
  const findings = findingsOf(ruleId, source);
  assert.deepEqual(
    findings.map((finding) => finding.line),
    [4, 5, 6, 7, 8, 9, 10, 11],
  );
  assert.deepEqual(
    findings.filter((finding) => finding.message.includes('short-lived token')).map((finding) => finding.line),
    [4, 5],
  );
  assert.ok(findings.every((finding) => !finding.contextualReason));
});

test('a download must reject a wrong purpose on the verified query token', () => {
  const source = [
    "import * as jwt from 'jsonwebtoken';",
    "import { Controller, Query, Get } from '@nestjs/common';",
    "import type { Response } from 'express';",
    '@Controller() class Files {',
    "  @Get() async fetchFile(@Query('token') key: string, response: Response) {",
    "    await this.open({key}); response.attachment('a.csv');",
    '  }',
    '  async open({key}: {key:string}) {return await this.read(fileId,key);}',
    '  async read(id:string,proof:string) {',
    '    const claims = await this.verify(proof);',
    "    if (claims.purpose !== 'download' || claims.fileId !== id) throw Error();",
    '    return claims;',
    '  }',
    '  verify(token:string) {const verified = jwt.verify(token, signingKey); return verified;}',
    '}',
  ].join('\n');
  assert.ok(findingsOf(ruleId, source)[0].contextualReason);
  assert.ok(
    findingsOf(ruleId, source.replace('this.verify(proof)', 'jwt.verify(proof, signingKey)'))[0].contextualReason,
  );
  for (const control of [
    source.replace('jwt.verify(token, signingKey)', 'jwt.decode(token)'),
    source.replace('jwt.verify(token, signingKey)', 'jwt.verify(other, signingKey)'),
    source.replace('return verified;', 'if (fallback) return jwt.decode(token); return verified;'),
    source.replace('return verified;', 'verified.purpose = "download"; return verified;'),
    source.replace('const verified =', 'const jwt = localDecoder; const verified ='),
    source.replace('this.verify(proof)', 'this.unknown.verify(proof)'),
    source.replace("'download'", "'session'"),
    source.replace('verify(proof)', 'verify(other)'),
    source.replace('claims.purpose', 'other.purpose'),
    source.replace(' || claims.fileId !== id', ''),
    source.replace('throw Error()', 'return'),
    source.replace('throw Error()', 'warn()'),
    source.replace('await this.open', 'authenticate(key); await this.open'),
  ])
    assert.equal(findingsOf(ruleId, control)[0].contextualReason, undefined);
});

test('an authorization redirect needs a resource check and an expiring lookup on the same key', () => {
  const source = [
    "import { Controller, Get } from '@nestjs/common';",
    "import type { Request, Response } from 'express';",
    '@Controller() class Links {',
    "  @Get('/:id/authorize') async open(req:Request, res:Response) {",
    "    const key = typeof req.query.token === 'string' ? req.query.token : undefined;",
    '    if (!key) return;',
    '    const intent = await this.lookup(key);',
    '    if (!intent || intent.subjectId !== req.params.id) return;',
    '    res.redirect(intent.uri);',
    '  }',
    '  lookup(input:string) { return this.store.get(this.index(input)); }',
    '  save(token:string) { this.store.set(this.index(token), intent, LINK_TTL); }',
    "  index(key:string) { return 'link-' + key; }",
    '  store: { get(key:string):unknown; set(key:string, record:unknown, ttl:number):void };',
    '}',
  ].join('\n');
  const reasons = (text: string, lifetime = '300') =>
    findingsOf(ruleId, 'const LINK_TTL = ' + lifetime + ';\n' + text).map((finding) => finding.contextualReason);
  assert.ok(reasons(source)[0]);
  assert.ok(reasons(source.replace('LINK_TTL', '300'))[0]);
  assert.ok(reasons(source.replace('LINK_TTL', 'LINK_TTL * 1000'))[0]);
  for (const lifetime of ['0', 'Infinity', 'NaN', '-1', '1e400']) {
    const findings = reasons(source, lifetime);
    assert.ok(findings.length > 0);
    assert.ok(findings.every((reason) => !reason));
  }
  for (const control of [
    source.replace('LINK_TTL', '0'),
    source.replace('LINK_TTL', 'undefined'),
    source.replace(', LINK_TTL', ''),
    source.replace('ttl:number', 'flags:number'),
    source.replace(
      'save(token:string)',
      'alternate(key:string) { this.store.set(this.index(key), intent); } save(token:string)',
    ),
    source.replace('this.store.set', 'this.other.set'),
    source.replace('intent.subjectId', 'other.subjectId'),
    source.replace('this.index(input)', 'this.index(other)'),
    source.replace('this.lookup(key)', 'this.lookup(other)'),
  ]) {
    const findings = reasons(control);
    assert.ok(findings.length > 0);
    assert.ok(findings.every((reason) => !reason));
  }
});

test('outgoing URLs and axios params with credentials are reported', () => {
  const source = [
    header,
    'fetch(`${base}/items?api_key=${apiKey}`);',
    "axios.get(base + '?x=1&token=' + apiKey);",
    'axios.get(base, { params: { api_key: apiKey, page: 1 } });',
  ].join('\n');
  assert.equal(defaultFindingsOf(ruleId, source).length, 3);
});

test('Axios body methods take query settings from the third argument only', () => {
  const source = [
    header,
    'const config = { params: { api_key: apiKey } };',
    ...['post', 'put', 'patch', 'postForm', 'putForm', 'patchForm'].map(
      (method) => `axios.${method}(base, {}, config);`,
    ),
    'axios.post(base, config);',
  ].join('\n');
  assert.equal(defaultFindingsOf(ruleId, source).length, 6);
});

test('Got and Ky use searchParams in the second argument even for body methods', () => {
  const source = [
    header,
    "import got from 'got';",
    "import client from 'ky';",
    'declare const api_key: string;',
    'const options = { searchParams: { api_key } };',
    'got.post(base, { searchParams: { api_key } });',
    'got.put(base, options);',
    'client.patch(base, options);',
    'got.get(base, options);',
    'got.post(base, { json: { api_key } });',
    'axios.post(base, options);',
    'got.post(base, { params: { api_key } });',
  ].join('\n');
  assert.deepEqual(
    defaultFindingsOf(ruleId, source).map((finding) => finding.line),
    [10, 11, 12, 13],
  );
});

test('shorthand axios params named as credentials are reported', () => {
  const source = [
    header,
    'declare const token: string;',
    'axios.get(base, { params: { token } });',
    'axios.get(base, { params: { apiKey } });',
    'axios.get(base, { params: { token: token } });',
    'axios.get(base, { params: { base } });',
    "axios.get(base, { params: { token, ...{ token: 'public' } } });",
  ].join('\n');
  assert.equal(defaultFindingsOf(ruleId, source).length, 3);
});

test('literal values, other parameters and third-party key APIs are handled', () => {
  const source = [
    header,
    'fetch(`${base}?token=abc`);',
    'fetch(`${base}?page=${apiKey}`);',
    'fetch(`https://maps.googleapis.com/maps/api/geocode/json?api_key=${apiKey}`);',
  ].join('\n');
  const findings = findingsOf(ruleId, source);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].contextualReason);
});

function flagsInFile(fileName: string, lines: string[]) {
  return withProgram('', { [fileName]: lines.join('\n') }, (program) =>
    analyzeFile(program, sourceFileNamed(program, fileName))
      .filter((finding) => finding.ruleId === ruleId)
      .map((finding) => [finding.line, !!finding.contextualReason]),
  );
}

test('reads h3 query-wrapper fields and ignores body readers or a different event', () => {
  const lines = [
    "import { defineEventHandler, getQuery as query, readBody } from 'h3';",
    "import * as h3 from 'h3';",
    "import { getQuery } from './unrelated';",
    'declare const otherEvent: unknown;',
    'declare const dynamic: string;',
    'export default defineEventHandler(async (event) => {',
    '  const first = query(event).access_token;',
    "  const second = h3.getQuery(event)['api_key'];",
    '  const unrelated = getQuery(event).token;',
    '  const foreignEvent = query(otherEvent).token;',
    '  const body = (await readBody(event)).password;',
    '  const bodyQuery = (await readBody(event)).query.password;',
    "  const preferences = { query: { token: 'placeholder' } };",
    '  const unrelatedQuery = preferences.query.token;',

    '  const unknownField = query(event)[dynamic];',
    '  const page = query(event).page;',
    '  const shadowed = (event: unknown) => query(event).token;',
    '  return null;',
    '});',
    'function outside(event: unknown) { return query(event).token; }',
  ];
  assert.deepEqual(flagsInFile('server/api/items.get.ts', lines), [
    [7, false],
    [8, false],
  ]);
});

test('treats h3 expiry fields as contextual only when they come from the same request query', () => {
  const lines = [
    "import { defineEventHandler, getQuery, readBody } from 'h3';",
    'declare const other: unknown;',
    'export const timed = defineEventHandler((event) => {',
    "  const expiration = getQuery(event)['expiry'];",
    '  const token = getQuery(event).token;',
    '  return null;',
    '});',
    'export const plain = defineEventHandler(async (event) => {',
    '  const foreignExpiry = getQuery(other).expires;',
    '  const bodyExpiry = (await readBody(event)).expires;',
    '  const token = getQuery(event).token;',
    '  return null;',
    '});',
  ];
  assert.deepEqual(flagsInFile('server/api/items.get.ts', lines), [
    [5, true],
    [11, false],
  ]);
});

test('reads Adonis query fields from the handler context and preserves signed-link handling', () => {
  const lines = [
    "import type { HttpContext } from '@adonisjs/core/http';",
    'declare const other: HttpContext;',
    'export default class ItemsController {',
    '  async list(ctx: HttpContext) {',
    '    const key = ctx.request.qs().apiKey;',
    '    const body = ctx.request.body().password;',
    "    const mixed = ctx.request.input('password');",
    '    const foreign = other.request.qs().token;',
    '    return null;',
    '  }',
    '  async download({ request: req }: HttpContext) {',
    '    const expires = req.qs().expires;',
    "    const token = req.qs()['token'];",
    '    return null;',
    '  }',
    '  async reset({ request }: HttpContext) { return request.qs().token; }',
    '}',
  ];
  assert.deepEqual(flagsInFile('app/controllers/items_controller.ts', lines), [
    [5, false],
    [13, true],
    [16, true],
  ]);
  assert.deepEqual(flagsInFile('app/services/items.ts', lines), []);
});

test('resolves simple Adonis request aliases and ignores unrelated query-shaped properties', () => {
  const lines = [
    "import type { HttpContext } from '@adonisjs/core/http';",
    'declare const other: HttpContext;',
    'export default class ItemsController {',
    '  async browse(ctx: HttpContext) {',
    '    const { request } = ctx;',
    '    const copy = ctx.request;',
    '    const context = ctx;',
    '    const { request: alias } = context;',
    '    const requestKey = request.qs().apiKey;',
    "    const copiedToken = copy.qs()['access_token'];",
    '    const renamedSecret = alias.qs().clientSecret;',
    '    const foreign = other.request;',
    '    const foreignToken = foreign.qs().token;',
    '    const bodyToken = request.body().query.token;',
    "    const local = { query: { password: 'placeholder' } };",
    '    const localPassword = local.query.password;',
    '    return null;',
    '  }',
    '}',
  ];
  assert.deepEqual(flagsInFile('app/controllers/items_controller.ts', lines), [
    [9, false],
    [10, false],
    [11, false],
  ]);
});

test('follows Adonis request alias chains past five hops and ignores cycles', () => {
  const lines = [
    "import type { HttpContext } from '@adonisjs/core/http';",
    'export default class ItemsController {',
    '  async deep(ctx: HttpContext) {',
    '    const c1 = ctx;',
    '    const c2 = c1;',
    '    const c3 = c2;',
    '    const c4 = c3;',
    '    const c5 = c4;',
    '    const c6 = c5;',
    '    const { request: r1 } = c6;',
    '    const r2 = r1;',
    '    const deepKey = r2.qs().apiKey;',
    '    const a: any = b;',
    '    const b: any = a;',
    '    const cycleToken = b.qs().token;',
    '    return null;',
    '  }',
    '}',
  ];
  assert.deepEqual(flagsInFile('app/controllers/items_controller.ts', lines), [[12, false]]);
});

test('reads Adonis query fields in inline route callbacks and ignores non-Adonis routers', () => {
  const adonisRoutes = [
    "import router from '@adonisjs/core/services/router';",
    "router.get('/items', async ({ request }) => request.qs().apiKey);",
    "router.post('/session', async (ctx) => ctx.request.qs().access_token);",
    "router.get('/reset', async ({ request }) => {",
    '  const expires = request.qs().expires;',
    '  return request.qs().token;',
    '});',
  ];
  assert.deepEqual(flagsInFile('start/routes.ts', adonisRoutes), [
    [2, false],
    [3, false],
    [6, true],
  ]);
  const plainRoutes = [
    'declare const router: { get(path: string, handler: (ctx: any) => unknown): void };',
    "router.get('/items', async ({ request }) => request.qs().apiKey);",
  ];
  assert.deepEqual(flagsInFile('start/routes.ts', plainRoutes), []);
});
test('query-field writes stay quiet while actual query reads keep their severity', () => {
  const lines = [
    "import express from 'express';",
    'const app = express();',
    "app.get('/items', (req, res) => {",
    '  const query = req.query;',
    '  query.token = placeholder;',
    "  (query['access_token']) = placeholder;",
    '  delete query.password;',
    '  query.apiKey ??= placeholder;',
    '  query.expires = placeholder;',
    '  const expiry = query.expiry;',
    '  const token = query.authToken;',
    '  return res.send({ expiry, token });',
    '});',
    "app.get('/plain', (req, res) => {",
    '  const query = req.query;',
    '  const expiry = query.expires;',
    '  return res.send(req.query.token);',
    '});',
  ];
  assert.deepEqual(flagsInFile('express-query-writes.ts', lines), [
    [8, false],
    [11, false],
    [17, false],
  ]);
});

test('finds query credentials through proven handlers and stable request aliases', () => {
  const lines = [
    "import express from 'express';",
    "import type * as Express from 'express';",
    "import type * as Next from 'next';",
    "import * as Hapi from '@hapi/hapi';",
    "import Koa from 'koa';",
    'const app = express();',
    'app.use((req, _res, next) => {',
    '  let request = req;',
    '  record(request.query.token);',
    '  const inner: Express.RequestHandler = (incoming, outgoing, next) => {',
    '    record(incoming.query.apiKey);',
    '    next();',
    '  };',
    '  return inner(req, _res, next);',
    '});',
    'export function helper(input: Next.NextApiRequest) {',
    '  return input.query.password;',
    '}',
    'app.use((req, res, next) => {',
    '  let request = req;',
    '  request = { query: { token: placeholder } };',
    '  record(request.query.token);',
    '  next();',
    '});',
    'function report(req: ReportOptions, res: ReportResult) {',
    '  const query = req.query;',
    '  res.value = query.token;',
    '}',
    'const server = Hapi.server();',
    "server.route({ method: 'GET', path: '/items', handler: (request, h) => h.response(request.query.password) });",
    'const koa = new Koa();',
    'const guard = async (ctx, next) => {',
    '  record(ctx.query.token);',
    '  await next();',
    '};',
    'koa.use(guard);',
  ];
  assert.deepEqual(flagsInFile('request-query-sources.ts', lines), [
    [9, false],
    [11, false],
    [17, false],
    [30, false],
    [33, false],
  ]);
});

test('a Meta Graph API call with the documented access_token query is contextual, other hosts are not', () => {
  const graph = findingsOf(
    ruleId,
    [header, 'fetch(`https://graph.threads.net/v1.0/me?access_token=${accessToken}`);'].join('\n'),
  );
  assert.equal(graph.length, 1);
  assert.ok(graph[0].contextualReason);
  const other = findingsOf(
    ruleId,
    [header, 'fetch(`https://api.example.com/me?access_token=${accessToken}`);'].join('\n'),
  );
  assert.equal(other.length, 1);
  assert.equal(other[0].contextualReason, undefined);
});

test('a token read in a file-route export named for an invite or confirmation is a link token', () => {
  const lines = [
    header,
    "export async function GET(req: Request) { return new URL(req.url).searchParams.get('token'); }",
  ];
  assert.deepEqual(flagsInFile('routes/invite-accept.ts', lines), [[6, true]]);
  assert.deepEqual(flagsInFile('routes/download.ts', lines), [[6, false]]);
});

test('the file name does not describe a handler with its own route in a controller file', () => {
  const lines = [header, "app.get('/x', (req, res) => { res.send(new URL(req.url).searchParams.get('token')); });"];
  assert.deepEqual(flagsInFile('verification.controller.ts', lines), [[6, false]]);
});
