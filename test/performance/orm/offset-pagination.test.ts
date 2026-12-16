import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';

const RULE_ID = 'orm-deep-offset';
const files = {
  'node_modules/pg/index.d.ts': `export class Pool {
    query(text: string, values: unknown[]): Promise<unknown>;
    query(config: { text: string, values: unknown[] }): Promise<unknown>;
    query(config: { text: string, values: unknown[] }, callback: () => void): void;
    query(config: { text: string, values: unknown[] }, values: unknown[]): Promise<unknown>;
  }`,
  'node_modules/@nestjs/common/index.d.ts': `export declare function Controller(path?: string): ClassDecorator;
    export declare function Get(path?: string): MethodDecorator;
    export declare function Query(name?: string, ...pipes: unknown[]): ParameterDecorator;
    export declare function Injectable(): ClassDecorator;
    export declare function Module(options: object): ClassDecorator;
    export declare function UsePipes(...pipes: unknown[]): ClassDecorator & MethodDecorator;
    export declare function UseInterceptors(...interceptors: unknown[]): ClassDecorator & MethodDecorator;
    export declare class ParseIntPipe {}
    export declare class ValidationPipe { constructor(options?: object) }`,
  'node_modules/@nestjs/core/index.d.ts': 'export declare const APP_PIPE: string, APP_INTERCEPTOR: string;',
  'node_modules/@prisma/client/index.d.ts': "export * from '.prisma/client';",
  'node_modules/.prisma/client/index.d.ts': `export interface UserDelegate {
      findMany(args?: object): Promise<{ id: number }[]>;
    }
    export declare class PrismaClient { user: UserDelegate }`,
  'node_modules/mongoose/index.d.ts': `export declare class Query<T> { skip(count: number): this; limit(count: number): this; }
    export declare class Model<T> { find(filter?: object): Query<T[]>; }`,
};
const header = `import { Controller, Get, Query, Injectable } from '@nestjs/common';
import type { PrismaClient } from '@prisma/client';
import type { Model } from 'mongoose';
declare const prisma: PrismaClient, users: Model<{ id: number }>;
declare const response: { json(value: unknown): void };
`;

function findings(body: string) {
  return lint(header + body, files).filter((finding: Finding) => finding.ruleId === RULE_ID);
}

test('reports a Prisma skip computed from the query string in an Express handler', () => {
  const [finding] = findings(`export async function list(req: { query: { page?: string } }, res: typeof response) {
    const page = Number(req.query.page) || 1;
    res.json(await prisma.user.findMany({ skip: (page - 1) * 20, take: 20 }));
  }`);
  assert.ok(finding);
  assert.equal(finding.contextualReason, undefined);
  assert.match(finding.message, /cursor/);
});

test('reports a Nest query parameter feeding a Mongoose skip and a decorated object parameter', () => {
  const found = findings(`@Controller('users') export class UsersController {
    @Get() a(@Query('offset') offset: string) { return users.find().skip(Number(offset)).limit(20); }
    @Get('b') b(@Query() query: { page: number }) { return prisma.user.findMany({ skip: query.page * 20 }); }
  }`);
  assert.equal(found.length, 2);
});

test('reports a literal offset above the threshold anywhere', () => {
  assert.equal(findings('export const rows = () => prisma.user.findMany({ skip: 50000, take: 10 });').length, 1);
});

function testLiteralOffsets(title: string, source: string, expected: number[]): void {
  test(title, () => {
    const offsets = findings(source).map((finding) => Number(finding.message.match(/is (\d+)/)?.[1]));
    assert.deepEqual(offsets, expected);
  });
}

testLiteralOffsets(
  'uses the effective Prisma offset and follows only constant literal aliases',
  `declare const options: object, key: string;
    const deep = 50_000, alias = deep;
    let changed = 50_000;
    changed = 0;
    prisma.user.findMany({ skip: deep, ...{ skip: 0 } });
    prisma.user.findMany({ skip: 50_000, ...options });
    prisma.user.findMany({ skip: 50_000, [key]: 0 });
    prisma.user.findMany({ skip: changed });
    prisma.user.findMany({ ...options, skip: alias });
    prisma.user.findMany({ skip: 1, ...{ skip: 20_000 } });
    prisma.user.findMany({ ['skip']: 30_000 });
    const skip = 40_000;
    prisma.user.findMany({ skip });`,
  [50000, 20000, 30000, 40000],
);

testLiteralOffsets(
  'PostgreSQL offsets ignore quoted text and comments and require an unambiguous binding',
  `import type { Pool } from 'pg';
    declare const pool: Pool, bindings: number[];
    pool.query("SELECT 'offset $1' AS label, $1::integer", [11_000]);
    pool.query('SELECT $$offset $1$$, $1::integer', [12_000]);
    pool.query('SELECT $1::integer -- offset $1', [13_000]);
    pool.query('SELECT $1::integer OFFSET $2', [...bindings, 14_000, 0]);
    pool.query('SELECT $1::integer /* offset $1 */ OFFSET $2', [0, 15_000]);
    pool.query('SELECT 1 OFFSET /* page */ $1 LIMIT $2', [16_000, ...bindings]);`,
  [15000, 16000],
);

testLiteralOffsets(
  'PostgreSQL checks each offset binding and reports once per statement',
  `import type { Pool } from 'pg';
    declare const pool: Pool, options: object;
    pool.query('SELECT * FROM (SELECT 1 OFFSET $1) t OFFSET $2', [0, 17_000]);
    pool.query('SELECT * FROM (SELECT 1 OFFSET $1) t OFFSET $2', [18_000, 19_000]);
    pool.query('SELECT 1 OFFSET ( /* page */ $1 )', [20_000]);
    pool.query({ ...options, text: 'SELECT 1 OFFSET $1', values: [21_000] });
    pool.query({ text: 'SELECT 1 OFFSET $1', values: [22_000], ...options });
    pool.query({ text: 'SELECT 1 OFFSET $1', values: [23_000], ...{ values: [0] } });
    pool.query('SELECT 1 OFFSET ($1 % 10)', [24_000]);`,
  [17000, 18000, 20000, 21000],
);

testLiteralOffsets(
  'PostgreSQL only uses a placeholder when it is the complete offset expression',
  `import type { Pool } from 'pg';
    declare const pool: Pool;
    pool.query('SELECT 1 OFFSET ($1) % 10', [24_000]);
    pool.query('SELECT 1 OFFSET $1 /* bounded */ * 0', [25_000]);
    pool.query('SELECT 1 OFFSET ($1) ROWS FETCH NEXT 2 ROWS ONLY', [26_000]);
    pool.query('SELECT 1 OFFSET $1; -- end', [27_000]);
    pool.query('SELECT 1 OFFSET $1::bigint', [28_000]);
    pool.query('SELECT 1 OFFSET $1::integer % 10', [29_000]);
    pool.query('SELECT 1 OFFSET ($1::integer)', [30_000]);
    pool.query('SELECT 1 OFFSET ($1::integer % 10)', [31_000]);
    pool.query('SELECT 1 OFFSET ($1::integer) % 10', [32_000]);`,
  [26000, 27000, 28000, 30000],
);

test('PostgreSQL config callbacks use the configured bindings and positional arrays override them', () => {
  const found = findings(`import type { Pool } from 'pg';
    declare const pool: Pool, done: () => void, bindings: number[];
    export function list(req: { query: { page: string } }, res: typeof response) {
      const offset = Number(req.query.page);
      pool.query({ text: 'SELECT 1 OFFSET ($1::integer)', values: [offset] }, done);
      pool.query({ text: 'SELECT 1 OFFSET $1', values: [offset] }, () => res.json([]));
      pool.query({ text: 'SELECT 1 OFFSET $1', values: [offset] }, [0]);
      pool.query({ text: 'SELECT 1 OFFSET $1', values: [offset] }, bindings);
      pool.query({ text: 'SELECT 1 OFFSET $1', values: [0] }, [offset]);
    }`);
  assert.equal(found.length, 3);
  for (const finding of found) assert.match(finding.message, /comes from request input/);
});

test('PostgreSQL traces request offsets in query configs directly and through a service', () => {
  const found = findings(`import type { Pool } from 'pg';
    declare const pool: Pool;
    function page(offset: number) {
      return pool.query({ text: 'SELECT * FROM (SELECT 1 OFFSET $1) t OFFSET ($2)', values: [0, offset] });
    }
    export async function list(req: { query: { page: string } }, res: typeof response) {
      const offset = Number(req.query.page);
      await pool.query({ text: 'SELECT * FROM (SELECT 1 OFFSET $1) t OFFSET ($2)', values: [0, offset] });
      res.json(await page(offset));
    }`);
  assert.deepEqual(
    found.map((finding) => Boolean(finding.contextualReason)),
    [false, true],
  );
});

test('accepts Math.min, an upper-bound comparison, a small literal and non-request offsets', () => {
  assert.deepEqual(
    findings(`export async function a(req: { query: { page?: string } }, res: typeof response) {
      const page = Math.min(Number(req.query.page) || 1, 100);
      res.json(await prisma.user.findMany({ skip: (page - 1) * 20 }));
    }
    export async function b(req: { query: { page?: string } }, res: typeof response) {
      const page = Number(req.query.page) || 1;
      if (page > 500) throw new Error('page too deep');
      res.json(await prisma.user.findMany({ skip: page * 20 }));
    }
    export async function c(req: unknown, res: typeof response) {
      res.json(await prisma.user.findMany({ skip: 1, take: 20 }));
    }
    export async function d(req: unknown, res: typeof response, offset: number) {
      res.json(await prisma.user.findMany({ skip: offset }));
    }
    export async function e(req: { query: { page?: string } }, res: typeof response) {
      let page = Number(req.query.page) || 1;
      page = Math.min(page, 100);
      res.json(await prisma.user.findMany({ skip: page * 20 }));
    }`),
    [],
  );
});

test('accepts a field capped by a schema declared in the same file', () => {
  assert.deepEqual(
    findings(`declare const number: () => { max(limit: number): number };
    const schema = { page: number().max(100) };
    declare const validator: { parse(input: unknown): { page: number } };
    export async function list(req: { query: unknown }, res: typeof response) {
      const { page } = validator.parse(req.query);
      res.json(await prisma.user.findMany({ skip: page * 20 }));
    }`),
    [],
  );
});

test('one-hop Nest scalar offsets require direct forwarding and a known integer pipe', () => {
  const source = `import { ParseIntPipe, UsePipes, UseInterceptors } from '@nestjs/common';
    import * as nest from '@nestjs/common';
    const customPipe = { transform(value: number) { return Math.min(value, 250); } };
    class CapOffset {
      intercept(ctx: any, next: any) {
        const query = ctx.switchToHttp().getRequest().query;
        query.offset = Math.min(query.offset, 250);
        return next.handle();
      }
    }
    @Injectable() class Service {
      list(start: number) { return prisma.user.findMany({ skip: start }); }
    }
    declare const service: Service;
    @Controller('users') class ControllerClass {
      @Get() list(@Query('offset', ParseIntPipe) offset: number) { return service.list(offset); }
    }`;
  const contexts = (code: string) => findings(code).map((finding) => Boolean(finding.contextualReason));
  assert.deepEqual(contexts(source), [false]);
  assert.deepEqual(contexts(source.replace("offset', ParseIntPipe", "offset', new ParseIntPipe()")), [false]);
  assert.deepEqual(contexts(source.replace('@Get()', '@Get() @nest.UsePipes(customPipe)')), [true]);
  assert.deepEqual(contexts(source.replace('@Get()', '@Get() @UseInterceptors(CapOffset)')), [true]);
  assert.deepEqual(
    contexts(
      source
        .replace('@Get()', '@Get() @UseInterceptors(CapOffset)')
        .replace('query.offset = Math.min(query.offset, 250);', 'console.log(query.offset);'),
    ),
    [false],
  );
  assert.deepEqual(contexts(source.replace('@Controller', '@UseInterceptors(CapOffset) @Controller')), [true]);
  assert.deepEqual(
    contexts(
      source +
        `
    import { Module } from '@nestjs/common';
    import { APP_INTERCEPTOR } from '@nestjs/core';
    @Module({ providers: [{ provide: APP_INTERCEPTOR, useClass: CapOffset }] }) class AppModule {}
  `,
    ),
    [true],
  );
  assert.deepEqual(contexts(source + 'declare const app: any; app.useGlobalInterceptors(new CapOffset());'), [true]);
  assert.deepEqual(contexts(source.replace("offset', ParseIntPipe", "offset', customPipe")), [true]);
  assert.deepEqual(contexts(source.replace('return service', 'validate(offset); return service')), [true]);
  assert.deepEqual(contexts(source.replace('@Get()', '@Get() @UsePipes(customPipe)')), [true]);
  assert.deepEqual(contexts(source.replace('return prisma', 'validate(start); return prisma')), [true]);
  assert.deepEqual(contexts(source.replace('skip: start', 'skip: start * 2')), [true]);
});

test('one-hop Nest offsets retain a caveat for global interceptor writes but not reads', () => {
  function analyze(operation: string) {
    return findings(`import { ParseIntPipe } from '@nestjs/common';
      class Interceptor {
        intercept(context: any, next: any) {
          const request = context.switchToHttp().getRequest();
          const query = request.query;
          ${operation}
          return next.handle();
        }
      }
      declare const app: any;
      app.useGlobalInterceptors(new Interceptor());
      @Injectable() class Service {
        list(start: number) { return prisma.user.findMany({ skip: start }); }
      }
      declare const service: Service;
      @Controller('users') class ControllerClass {
        @Get() list(@Query('offset', ParseIntPipe) offset: number) { return service.list(offset); }
      }`);
  }
  for (const write of [
    'query.offset %= 250;',
    'request.query["offset"]++;',
    '--query.offset;',
    'Object.assign(query, { offset: 0 });',
    'Object.assign(request, { query: { offset: 0 } });',
  ]) {
    const [finding] = analyze(write);
    assert.ok(finding.contextualReason, write);
  }
  for (const read of [
    'const value = +query.offset;',
    'Object.assign({}, query);',
    'Object.assign({}, { query: request.query });',
    'const Object = { assign(...args: unknown[]) {} }; Object.assign(query, { offset: 0 });',
  ]) {
    const [finding] = analyze(read);
    assert.equal(Boolean(finding.contextualReason), false, read);
    assert.match(finding.message, /without a visible upper bound along this call path/);
    assert.match(finding.message, /middleware, guards or transforms/);
  }
});

test('one-hop Nest DTO offsets distinguish lower bounds, caps and unknown validators', () => {
  const source = `import { Min, Max, IsOptional, IsInt } from 'class-validator';
    import { Type } from 'class-transformer';
    import { ApiPropertyOptional } from '@nestjs/swagger';
    import { Field } from '@nestjs/graphql';
    class Pager {
      @Min(0) @IsInt() @Type(() => Number) @IsOptional() @ApiPropertyOptional() @Field({ defaultValue: 0 }) skip: number = 0;
      take: number = 20;
    }
    @Injectable() class Service {
      list(pager: Pager) { return prisma.user.findMany({ skip: pager.skip, take: pager.take }); }
    }
    declare const service: Service;
    @Controller('users') class ControllerClass {
      @Get() list(@Query() input: Pager) { return service.list(input); }
    }`;
  const contexts = (code: string, setup = 'app.useGlobalPipes(new ValidationPipe({ transform: true }));') =>
    lint(header + code, {
      ...files,
      'bootstrap.ts': `import { Module, ValidationPipe } from '@nestjs/common';
        import * as core from '@nestjs/core';
        import { APP_PIPE as globalPipe } from '@nestjs/core';
        class CapOffsetPipe { transform(input: any) { input.skip = Math.min(input.skip, 250); return input; } }
        declare const app: any;
        ${setup}`,
    })
      .filter((finding: Finding) => finding.ruleId === RULE_ID)
      .map((finding) => Boolean(finding.contextualReason));
  assert.deepEqual(contexts(source), [false]);
  assert.deepEqual(contexts(source, 'app.useGlobalPipes(new ValidationPipe(), new CapOffsetPipe());'), [true]);
  assert.deepEqual(contexts(source, ''), [false]);
  assert.deepEqual(contexts(source, 'const provider = { provide: globalPipe, useClass: CapOffsetPipe };'), [false]);
  const registration = (token: string, pipe: string) =>
    `@Module({ providers: [{ provide: ${token}, useClass: ${pipe} }] }) class AppModule {}`;
  assert.deepEqual(contexts(source, registration('globalPipe', 'CapOffsetPipe')), [true]);
  assert.deepEqual(contexts(source, registration('core.APP_PIPE', 'CapOffsetPipe')), [true]);
  assert.deepEqual(contexts(source, registration('globalPipe', 'ValidationPipe')), [false]);
  assert.deepEqual(contexts(source.replace('@Min(0)', '@Min(0) @Max(250)')), []);
  assert.deepEqual(contexts(source.replace('@Min(0)', '@Min(0) @ValidateRange()')), [true]);
  assert.deepEqual(contexts(source.replace('return prisma', 'normalize(pager); return prisma')), [true]);
  assert.deepEqual(contexts(source.replace('class Pager {', 'class Pager extends Base {')), [true]);
  assert.deepEqual(contexts(source.replace('class Pager {', 'const Number = customClamp; class Pager {')), [true]);
});

test('reports a service method one hop away as contextual', () => {
  const [finding] = findings(`@Injectable() class UsersService {
    list(page: number) { return prisma.user.findMany({ skip: page * 20, take: 20 }); }
  }
  declare const service: UsersService;
  @Controller('users') export class UsersController {
    @Get() list(@Query('page') page: string) { return service.list(Number(page)); }
  }`);
  assert.ok(finding);
  assert.ok(finding.contextualReason);
});

test('uses configured maxOffset from ruleOptions including boundary and per-file overrides', async () => {
  const { loadSettings } = await import('../../../lib/shared/config.js');
  const { withProgram } = await import('../helpers.js');
  const { analyzeFile } = await import('../../../lib/performance/analyze.js');
  const { findSourceFile } = await import('../../types/source-files.js');
  const fs = await import('node:fs');
  const os = await import('node:os');
  const path = await import('node:path');

  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-offset-'));
  try {
    fs.writeFileSync(
      path.join(dir, 'loadwise.config.json'),
      JSON.stringify({
        rules: { 'orm-deep-offset': { level: 'error', options: { maxOffset: 500 } } },
        overrides: [
          { files: ['src/admin.ts'], rules: { 'orm-deep-offset': { level: 'error', options: { maxOffset: 20000 } } } },
        ],
      }),
    );
    const settings = loadSettings({ directory: dir });
    const runWith = (fileName: string, offset: number) => {
      const code = `${header}export function load() { return prisma.user.findMany({ skip: ${offset} }); }`;
      return withProgram('export {};', { ...files, [fileName]: code }, (program) => {
        const sf = findSourceFile(program, (f) => f.fileName.endsWith(fileName));
        return analyzeFile(program, sf, {
          ruleOptions: settings.ruleOptions,
          projectDirectory: path.dirname(sf.fileName).replace(/[/\\]src$/, ''),
        }).filter((f) => f.ruleId === RULE_ID);
      });
    };
    assert.deepEqual(runWith('src/user.ts', 500), []);
    const hit = runWith('src/user.ts', 501);
    assert.equal(hit.length, 1);
    assert.match(hit[0].message, /above 500/);
    assert.deepEqual(runWith('src/admin.ts', 15000), []);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('per-file maxOffset override matches against the config folder when the config sits above the project', async () => {
  const { loadSettings } = await import('../../../lib/shared/config.js');
  const { withProgram } = await import('../helpers.js');
  const { analyzeFile } = await import('../../../lib/performance/analyze.js');
  const { findSourceFile } = await import('../../types/source-files.js');
  const fs = await import('node:fs');
  const os = await import('node:os');
  const path = await import('node:path');

  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-offset-'));
  try {
    const configPath = path.join(dir, 'loadwise.config.json');
    fs.writeFileSync(
      configPath,
      JSON.stringify({
        rules: { 'orm-deep-offset': { level: 'error', options: { maxOffset: 500 } } },
        overrides: [
          {
            files: ['packages/app/src/admin.ts'],
            rules: { 'orm-deep-offset': { level: 'error', options: { maxOffset: 20000 } } },
          },
        ],
      }),
    );
    const settings = loadSettings({ directory: path.join(dir, 'packages', 'app'), explicit: configPath });
    assert.equal(settings.directory, dir);
    const code = `${header}export function load() { return prisma.user.findMany({ skip: 15000 }); }`;
    const findings = withProgram('export {};', { ...files, 'packages/app/src/admin.ts': code }, (program) => {
      const sf = findSourceFile(program, (f) => f.fileName.endsWith('packages/app/src/admin.ts'));
      return analyzeFile(program, sf, {
        ruleOptions: settings.ruleOptions,
        projectDirectory: path.resolve(sf.fileName, '..', '..', '..', '..'),
      }).filter((f) => f.ruleId === RULE_ID);
    });
    assert.deepEqual(findings, []);
  } finally {
    fs.rmSync(dir, { recursive: true, force: true });
  }
});

test('orm-deep-offset recognises ternary cap under another alias name', () => {
  const code = `${header}
export function load(req: { query: { page: string } }) {
  const page = Number(req.query.page);
  const index = page > 50 ? 50 : page;
  return prisma.user.findMany({ skip: index * 20, take: 20 });
}`;
  const found = lint(code, files).filter((f: Finding) => f.ruleId === RULE_ID);
  assert.deepEqual(found, []);
});
