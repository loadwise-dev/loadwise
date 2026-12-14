import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf, defaultFindingsOf } from './exposure-helpers.js';
import { sourceFileNamed, stubs } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import { analyzeFile } from '../../lib/security/analyze.js';

const ruleId = 'password-hash-in-response';

const passwordLines = (fileName: string, source: string, files: Record<string, string> = {}) =>
  withProgram('', { [fileName]: source, ...files }, (program) =>
    analyzeFile(program, sourceFileNamed(program, fileName)),
  )
    .filter((finding) => finding.ruleId === ruleId)
    .map((finding) => finding.line);

const prismaClient = [
  'type User = { id: string; email: string; passwordHash: string };',
  'type Args = { where?: object; select?: object; omit?: object };',
  'declare const prisma: { user: { findUnique(args: Args): Promise<User | null>; findMany(args?: Args): Promise<User[]>;',
  '  create(args: Args & { data: object }): Promise<User> } };',
  'declare function toPublicUser(user: User): object;',
].join('\n');
const expressRoute = (body: string) =>
  `import express from 'express';\n${prismaClient}\nconst app = express();\napp.get('/me', async (req, res) => { ${body} });`;

const typeormStub = {
  'node_modules/typeorm/index.d.ts': [
    'export declare function Column(options?: object): PropertyDecorator;',
    'export declare class Repository<T> { findOneBy(where: object): Promise<T | null>;',
    '  findOne(options: object): Promise<T | null>; save(entity: T): Promise<T> }',
  ].join('\n'),
};
const classTransformerStub = {
  'node_modules/class-transformer/index.d.ts': 'export declare function Exclude(): PropertyDecorator;',
};
const nestController = (passwordDecorator: string, body: string) =>
  [
    "import { Controller, Get, Param } from '@nestjs/common';",
    "import { Column, Repository } from 'typeorm';",
    "import { Exclude } from 'class-transformer';",
    `class User { @Column() id: string; @Column() email: string; ${passwordDecorator} password: string }`,
    '@Controller() class UsersController {',
    '  constructor(private readonly users: Repository<User>) {}',
    `  @Get(':id') async find(@Param('id') id: string) { ${body} }`,
    '}',
  ].join('\n');
const nestFiles = { ...stubs.nest, ...typeormStub, ...classTransformerStub };

test('a Prisma record with its password hash sent from an Express handler is reported', () => {
  const bodies = [
    'const user = await prisma.user.findUnique({ where: { id: req.params.id } }); res.json(user);',
    'res.json(await prisma.user.findMany());',
    'const user = await prisma.user.findUnique({ where: {} }); res.status(200).json({ user });',
    'const user = await prisma.user.findUnique({ where: {} }); res.send({ ...user, ok: true });',
    'const user = await prisma.user.create({ data: req.body }); const payload = { user }; return res.json(payload);',
  ];
  for (const body of bodies) {
    const findings = defaultFindingsOf(ruleId, expressRoute(body), stubs.express);
    assert.equal(findings.length, 1, body);
    assert.match(findings[0].message, /`passwordHash`/);
  }
});

test('selected fields, sanitizers, deletes and destructuring are clean', () => {
  const bodies = [
    'const user = await prisma.user.findUnique({ where: {}, select: { id: true, email: true } }); res.json(user);',
    'const user = await prisma.user.findUnique({ where: {}, omit: { passwordHash: true } }); res.json(user);',
    'const user = await prisma.user.findUnique({ where: {} }); res.json(toPublicUser(user!));',
    'const user = await prisma.user.findUnique({ where: {} }); delete (user as any).passwordHash; res.json(user);',
    'const user = await prisma.user.findUnique({ where: {} }); const { passwordHash, ...rest } = user!; res.json(rest);',
    'const user = await prisma.user.findUnique({ where: {} }); res.json({ id: user!.id, email: user!.email });',
    'const user = await prisma.user.findUnique({ where: {} }); res.json({ ...user, passwordHash: undefined });',
    'const users = await prisma.user.findMany(); res.json(users.map((user) => ({ id: user.id })));',
    'const user = await prisma.user.findUnique({ where: {} }); res.json({ found: Boolean(user) });',
  ];
  for (const body of bodies) assert.equal(findingsOf(ruleId, expressRoute(body), stubs.express).length, 0, body);
});

test('a project helper that returns the record whole is followed; one that strips the hash is not', () => {
  const helpers = [
    'function envelope(user: User | null) { return { data: user }; }',
    'function strip(user: User) { const { passwordHash, ...rest } = user; return rest; }',
  ].join('\n');
  const route = (body: string) =>
    expressRoute(body).replace('const app = express();', `${helpers}\nconst app = express();`);
  const wrapped = 'const user = await prisma.user.findUnique({ where: {} }); res.json(envelope(user));';
  assert.equal(defaultFindingsOf(ruleId, route(wrapped), stubs.express).length, 1);
  const stripped = 'const user = await prisma.user.findUnique({ where: {} }); if (user) res.json(strip(user));';
  assert.deepEqual(findingsOf(ruleId, route(stripped), stubs.express), []);
});

test('a read outside a request handler is clean', () => {
  const source = `${prismaClient}\nexport async function loadUser() { return prisma.user.findUnique({ where: {} }); }`;
  assert.equal(findingsOf(ruleId, source).length, 0);
});

test('a TypeORM entity returned from a Nest controller is reported unless the column is hidden', () => {
  const reported = nestController('@Column()', 'return this.users.findOneBy({ id });');
  assert.equal(defaultFindingsOf(ruleId, reported, nestFiles).length, 1);
  const hiddenCases = [
    nestController('@Column({ select: false })', 'return this.users.findOneBy({ id });'),
    nestController('@Exclude() @Column()', 'return this.users.findOneBy({ id });'),
    nestController('@Column()', 'return this.users.findOne({ where: { id }, select: { id: true } });'),
  ];
  for (const source of hiddenCases) assert.equal(findingsOf(ruleId, source, nestFiles).length, 0, source);
});

test('a Next route handler returning the record through NextResponse.json is reported', () => {
  const source = [
    prismaClient,
    'declare const NextResponse: { json(body: unknown): Response };',
    'export async function GET(request: Request) {',
    '  const user = await prisma.user.findUnique({ where: {} });',
    '  return NextResponse.json(user);',
    '}',
  ].join('\n');
  assert.equal(defaultFindingsOf(ruleId, source).length, 1);
});

test('an unrelated serializer or model cannot hide the field of the returned record', () => {
  const source = expressRoute('res.json(await prisma.user.findUnique({ where: {} }));');
  for (const unrelated of [
    "schema.set('toJSON', { transform() {} });",
    "const config = { defaultScope: { attributes: { exclude: ['passwordHash'] } } };",
    'const schema = { passwordHash: { select: false } };',
  ])
    assert.equal(defaultFindingsOf(ruleId, source, { ...stubs.express, 'unrelated.ts': unrelated }).length, 1);
});

test('a Mongoose read is clean when the projection or schema hides the password', () => {
  const mongooseStub = {
    'node_modules/mongoose/index.d.ts': [
      'export interface Query<T> extends Promise<T> { select(fields: string): Query<T>; lean(): Query<T> }',
      'export interface Model<T> { findById(id: string, projection?: string): Query<T | null> }',
      'export class Schema { constructor(fields: object) }',
      'export function model<T>(name: string, schema: Schema): Model<T>;',
    ].join('\n'),
  };
  const route = (schema: string, read: string) =>
    [
      "import express from 'express';",
      "import { Model } from 'mongoose';",
      'interface UserDocument { email: string; password: string }',
      'declare const User: Model<UserDocument>;',
      schema,
      'const app = express();',
      `app.get('/me', async (req, res) => { const user = await ${read}; res.json(user); });`,
    ].join('\n');
  const files = { ...stubs.express, ...mongooseStub };
  assert.equal(defaultFindingsOf(ruleId, route('', 'User.findById(req.params.id).lean()'), files).length, 1);
  const cleanCases = [
    route('', "User.findById(req.params.id).select('-password')"),
    route('', "User.findById(req.params.id, '-password')"),
    route('', 'User.findById(req.params.id).lean()').replace(
      'declare const User: Model<UserDocument>;',
      "import { Schema, model } from 'mongoose'; const schema = new Schema({ password: { type: String, select: false } }); const User = model<UserDocument>('User', schema);",
    ),
  ];
  for (const source of cleanCases) assert.equal(findingsOf(ruleId, source, files).length, 0, source);
});

const nestServiceController = (serviceBody: string) =>
  [
    "import { Controller, Get, Param } from '@nestjs/common';",
    prismaClient,
    'class UsersService {',
    `  async findOne(id: string) { ${serviceBody} }`,
    '}',
    '@Controller() class UsersController {',
    '  constructor(private readonly users: UsersService) {}',
    "  @Get(':id') find(@Param('id') id: string) { return this.users.findOne(id); }",
    '}',
  ].join('\n');

test('a record returned whole by an injected service method is traced into the Nest controller response', () => {
  const bodies = [
    'return prisma.user.findUnique({ where: { id } });',
    'const user = await prisma.user.findUnique({ where: { id } }); return user;',
  ];
  for (const body of bodies) {
    const findings = defaultFindingsOf(ruleId, nestServiceController(body), stubs.nest);
    assert.equal(findings.length, 1, body);
    assert.match(findings[0].message, /`passwordHash`/);
  }
});

test('an injected service method that selects, omits or strips the password is clean', () => {
  const bodies = [
    'return prisma.user.findUnique({ where: { id }, select: { id: true, email: true } });',
    'return prisma.user.findUnique({ where: { id }, omit: { passwordHash: true } });',
    'const user = await prisma.user.findUnique({ where: { id } }); const { passwordHash, ...rest } = user!; return rest;',
    'const user = await prisma.user.findUnique({ where: { id } }); return { id: user!.id };',
  ];
  for (const body of bodies) assert.deepEqual(findingsOf(ruleId, nestServiceController(body), stubs.nest), [], body);
});

test('a service that is not constructor-injected is not followed', () => {
  const source = nestServiceController('return prisma.user.findUnique({ where: { id } });').replace(
    'constructor(private readonly users: UsersService) {}',
    'users = new UsersService();',
  );
  assert.deepEqual(findingsOf(ruleId, source, stubs.nest), []);
});

test('a whole ORM row reaches a Koa body or a returned framework response wrapper', () => {
  const cases = [
    {
      fileName: 'src/router.ts',
      expectedLine: 3,
      body: [
        "import Router from '@koa/router';",
        'const router = new Router();',
        "router.get('/sample', async (ctx) => { ctx.response.body = await prisma.user.findMany(); });",
        "router.get('/discard', async (ctx) => { ctx.status = 200; return prisma.user.findMany(); });",
        "router.get('/selected', async (ctx) => { ctx.body = await prisma.user.findMany({ select: { id: true } }); });",
      ],
    },
    {
      fileName: 'src/routes/sample/+server.ts',
      expectedLine: 2,
      body: [
        "import * as kit from '@sveltejs/kit';",
        'export async function GET() { return kit.json(await prisma.user.findMany()); }',
        'export async function POST() { kit.json(await prisma.user.findMany()); return new Response(); }',
        'export async function PATCH(kit: any) { return kit.json(await prisma.user.findMany()); }',
        'export async function PUT() { return kit.json(await prisma.user.findMany({ select: { id: true } })); }',
      ],
    },
    {
      fileName: 'app/routes/remix-sample.ts',
      expectedLine: 2,
      body: [
        "import { json as response } from '@remix-run/node';",
        'export async function loader() { return response(await prisma.user.findMany()); }',
      ],
    },
    {
      fileName: 'app/routes/sample.ts',
      expectedLine: 2,
      body: [
        "import { data as payload } from 'react-router';",
        'export async function loader() { return payload(await prisma.user.findMany()); }',
        'export async function action() { payload(await prisma.user.findMany()); return new Response(); }',
      ],
    },
    {
      fileName: 'app/routes/namespace-response.ts',
      expectedLine: 2,
      body: [
        "import * as response from '@remix-run/node';",
        'export async function loader() { return response.json(await prisma.user.findMany()); }',
        'export async function action() { response.json(await prisma.user.findMany()); return { ok: true }; }',
      ],
    },
    {
      fileName: 'src/koa-uncalled-closure.ts',
      expectedLine: 3,
      body: [
        "import Router from '@koa/router';",
        'const router = new Router();',
        "router.get('/direct', async (ctx) => { const rows = await prisma.user.findMany(); ctx.body = rows; });",
        "router.get('/unused', async (ctx) => { const rows = await prisma.user.findMany(); const unused = () => { ctx.body = rows; }; ctx.body = { ok: true }; });",
      ],
    },
  ];
  for (const { fileName, body, expectedLine } of cases) {
    const findings = withProgram('', { [fileName]: [prismaClient, ...body].join('\n') }, (program) =>
      analyzeFile(program, sourceFileNamed(program, fileName)),
    );
    const lines = findings.filter((finding) => finding.ruleId === ruleId).map((finding) => finding.line);
    assert.deepEqual(lines, [prismaClient.split('\n').length + expectedLine], fileName);
  }
});

test('an h3 send sink and the Adonis response senders carry the whole record', () => {
  const h3Files = {
    'node_modules/h3/index.d.ts':
      'export declare function defineEventHandler(handler: unknown): unknown;\nexport declare function send(event: unknown, data: unknown): unknown;',
  };
  const h3 = [
    prismaClient,
    "import { defineEventHandler, send } from 'h3';",
    'export default defineEventHandler(async (event: any) => {',
    '  const user = await prisma.user.findUnique({ where: {} });',
    '  return send(event, user);',
    '});',
  ].join('\n');
  assert.deepEqual(passwordLines('src/h3-send.ts', h3, h3Files), [8]);

  // A `send` from another module is not h3's response sink.
  const unrelatedSend = [
    prismaClient,
    "import { defineEventHandler } from 'h3';",
    'declare const send: (channel: string, payload: unknown) => void;',
    'export default defineEventHandler(async () => {',
    '  const user = await prisma.user.findUnique({ where: {} });',
    "  send('users', user);",
    '  return new Response();',
    '});',
  ].join('\n');
  assert.deepEqual(passwordLines('src/h3-other-send.ts', unrelatedSend, h3Files), []);

  const adonisFiles = {
    'node_modules/@adonisjs/core/http.d.ts':
      'export interface HttpContext { response: any; request: any; params: any }',
  };
  const adonis = (parameter: string, body: string) =>
    [
      prismaClient,
      "import type { HttpContext } from '@adonisjs/core/http';",
      'export default class UsersController {',
      `  async show(${parameter}) { ${body} }`,
      '}',
    ].join('\n');
  const read = 'const user = await prisma.user.findUnique({ where: {} });';
  for (const sender of ['ok', 'created', 'accepted'])
    assert.deepEqual(
      passwordLines(
        'app/controllers/users_controller.ts',
        adonis('{ response }: HttpContext', `${read} return response.${sender}(user);`),
        adonisFiles,
      ),
      [8],
      sender,
    );
  assert.deepEqual(
    passwordLines(
      'app/controllers/items_controller.ts',
      adonis('ctx: HttpContext', `${read} return ctx.response.ok(user);`),
      adonisFiles,
    ),
    [8],
  );

  // Selected fields stay clean through the same senders.
  const selected = adonis(
    '{ response }: HttpContext',
    'const user = await prisma.user.findUnique({ where: {}, select: { id: true } }); return response.ok(user);',
  );
  assert.deepEqual(passwordLines('app/controllers/selected_controller.ts', selected, adonisFiles), []);
});

test('a sender inside a closure the handler never calls does not send the record', () => {
  const h3Files = {
    'node_modules/h3/index.d.ts':
      'export declare function defineEventHandler(handler: unknown): unknown;\nexport declare function send(event: unknown, data: unknown): unknown;',
  };
  const h3Closure = [
    prismaClient,
    "import { defineEventHandler, send } from 'h3';",
    'export default defineEventHandler(async (event: any) => {',
    '  const user = await prisma.user.findUnique({ where: {} });',
    '  const unused = () => send(event, user);',
    '  return { ok: true };',
    '});',
  ].join('\n');
  assert.deepEqual(passwordLines('src/h3-closure.ts', h3Closure, h3Files), []);

  const adonisFiles = {
    'node_modules/@adonisjs/core/http.d.ts':
      'export interface HttpContext { response: any; request: any; params: any }',
  };
  const adonisClosure = [
    prismaClient,
    "import type { HttpContext } from '@adonisjs/core/http';",
    'export default class UsersController {',
    '  async show({ response }: HttpContext) {',
    '    const user = await prisma.user.findUnique({ where: {} });',
    '    const unused = () => response.ok(user);',
    '    return { ok: true };',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(passwordLines('app/controllers/users_controller.ts', adonisClosure, adonisFiles), []);
});

test('an Adonis sender on an unrelated local does not carry the record to the response', () => {
  const adonisFiles = {
    'node_modules/@adonisjs/core/http.d.ts':
      'export interface HttpContext { response: any; request: any; params: any }',
  };
  const localVar = [
    prismaClient,
    "import type { HttpContext } from '@adonisjs/core/http';",
    'export default class UsersController {',
    '  async show({ request }: HttpContext) {',
    '    const user = await prisma.user.findUnique({ where: {} });',
    '    var response = { ok: (value: unknown) => value };',
    '    return response.ok(user);',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(passwordLines('app/controllers/items_controller.ts', localVar, adonisFiles), []);
});
