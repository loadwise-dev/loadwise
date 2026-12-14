import assert from 'node:assert/strict';
import test from 'node:test';
import { lint, withProgram } from '../helpers.js';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { typeorm, drizzle, sequelize } from '../fixtures/schema/orm-stubs.js';
import type { Finding } from '../../../lib/shared/types.js';
import { lineOf } from '../../types/finding-fix.js';
import { reasonOf } from '../../types/finding-reason.js';

const RULE_ID = 'unbounded-list-query';
const typeormTypes = `${typeorm['node_modules/typeorm/index.d.ts']}
export declare class SelectQueryBuilder<T> {
  where(condition: string, parameters?: object): this; andWhere(condition: string, parameters?: object): this;
  take(count: number): this; limit(count: number): this; orderBy(sort: string): this; getMany(): Promise<T[]>;
}
export interface Repository<T> { createQueryBuilder(alias?: string): SelectQueryBuilder<T> }`;
const files = {
  'node_modules/@nestjs/common/index.d.ts': `export declare function Controller(path?: string): ClassDecorator;
    export declare function Get(path?: string): MethodDecorator;
    export declare function Post(path?: string): MethodDecorator;
    export declare function Cron(expression: string): MethodDecorator;
    export declare function Injectable(): ClassDecorator;`,
  'node_modules/@prisma/client/index.d.ts': "export * from '.prisma/client';",
  'node_modules/.prisma/client/index.d.ts': `export interface UserDelegate {
      findMany(args?: object): Promise<{ id: number }[]>;
      count(args?: object): Promise<number>;
    }
    export declare class PrismaClient { user: UserDelegate }`,
  ...typeorm,
  'node_modules/typeorm/index.d.ts': typeormTypes,
  'node_modules/pg/index.d.ts':
    'export class Pool { query(text: string, values?: unknown[]): Promise<{ rows: object[] }>; }',
};
const header = `import { Controller, Get, Post, Cron, Injectable } from '@nestjs/common';
import type { PrismaClient } from '@prisma/client';
import { Repository, Entity, PrimaryGeneratedColumn, Column, In } from 'typeorm';
import { Pool } from 'pg';
declare const prisma: PrismaClient, pool: Pool, userId: number, ids: number[];
declare const response: { json(value: unknown): void; send(value: unknown): void };
@Entity() class Item { @PrimaryGeneratedColumn() id!: number; @Column() name!: string; }
declare const items: Repository<Item>;
`;

function findings(body: string) {
  return lint(header + body, files).filter((finding: Finding) => finding.ruleId === RULE_ID);
}

test('reports an unlimited Prisma findMany returned from a Nest route', () => {
  const [finding] = findings(`@Controller('users') export class UsersController {
    @Get() list() { return prisma.user.findMany({ where: { id: { gt: userId } } }); }
  }`);
  assert.ok(finding);
  assert.match(finding.message, /findMany\(\) has no row limit/);
});

test('reports returned MikroORM collection reads with the correct overload options', () => {
  const owned = {
    ...files,
    'node_modules/@mikro-orm/core/index.d.ts': `
      export class EntityManager {
        find<T>(entity: string, where: object, options?: object): Promise<T[]>;
        findAll<T>(entity: string, options?: object): Promise<T[]>;
      }
      export class EntityRepository<T> {
        find(where: object, options?: object): Promise<T[]>;
        findAll(options?: object): Promise<T[]>;
      }`,
  };
  const source =
    header +
    `import type { EntityManager, EntityRepository } from '@mikro-orm/core';
    declare const manager: EntityManager, repository: EntityRepository<Item>;
    declare const local: { findAll(): Item[] };
    export class Items {
      @Get('a') a() { return manager.find('Item', { name: 'x' }); }
      @Get('b') b() { return repository.findAll(); }
      @Get('c') c() { return manager.find('Item', { name: 'x' }, { limit: 20 }); }
      @Get('d') d() { return repository.find({ name: 'x' }, { limit: 20 }); }
      @Get('e') e() { return manager.find('Item', { id: userId }); }
      @Get('f') f() { return repository.findAll({ where: { id: userId } }); }
      @Get('g') g() { return local.findAll(); }
      background() { return repository.findAll(); }
      @Get('keys') keys() { return manager.find('Item', [1, -2, 'three']); }
      @Get('filters') filters() { return manager.find('Item', [{ name: 'x' }, { name: 'y' }]); }
      @Get('spread') spread() { return manager.find('Item', [...ids]); }
    }`;
  const found = lint(source, owned).filter(({ ruleId }) => ruleId === RULE_ID);
  assert.deepEqual(
    found.map(({ line, ruleId }) => [line, ruleId]),
    [
      [13, RULE_ID],
      [14, RULE_ID],
      [22, RULE_ID],
      [23, RULE_ID],
    ],
  );
  assert.match(found[0].message, /find\(\) has no row limit/);
  assert.match(found[1].message, /findAll\(\) has no row limit/);
});

test('follows the rows through a local into an Express-style response', () => {
  assert.equal(
    findings(`export async function list(req: unknown, res: typeof response) {
      const rows = await prisma.user.findMany();
      res.json({ data: rows });
    }`).length,
    1,
  );
});

test('reports TypeORM find, findBy and query-builder getMany and a pg SELECT in a handler', () => {
  const found = findings(`export class Items {
    @Get('a') a() { return items.find({ where: { name: 'x' } }); }
    @Get('b') b() { return items.findBy({ name: 'x' }); }
    @Get('c') c() { return items.createQueryBuilder('i').where('i.name = :n', { n: 'x' }).getMany(); }
    @Get('d') async d() { const result = await pool.query('select id from items where name = $1', ['x']); return result.rows; }
  }`);
  assert.equal(found.length, 4);
});

test('stays silent when the query has a limit', () => {
  assert.deepEqual(
    findings(`export class Items {
      @Get('a') a() { return prisma.user.findMany({ take: 50 }); }
      @Get('b') b() { return items.find({ take: 20 }); }
      @Get('c') c() { const qb = items.createQueryBuilder('i'); qb.limit(10); return qb.getMany(); }
      @Get('d') d() { return pool.query('select id from items limit 10'); }
    }`),
    [],
  );
});

test('TypeORM partial unique indexes do not bound a list outside their predicate', () => {
  const routes = `export class Items { @Get() list() { return items.findBy({ name: 'x' }); } }`;
  const indexed = (predicate: string) =>
    lint(
      header.replace(
        '@Entity()',
        `import { Index } from 'typeorm'; @Entity() @Index(['name'], { unique: true ${predicate} })`,
      ) + routes,
      files,
    ).filter((finding) => finding.ruleId === RULE_ID);
  assert.equal(indexed(", where: 'deleted_at IS NULL'").length, 1);
  assert.deepEqual(indexed(''), []);
});

test('stays silent when the filter pins a unique key or a literal list', () => {
  assert.deepEqual(
    findings(`export class Items {
      @Get('a') a() { return prisma.user.findMany({ where: { id: userId } }); }
      @Get('b') b() { return items.findBy({ id: In([1, 2, 3]) }); }
      @Get('c') c() { return prisma.user.findMany({ where: { id: { in: [1, 2] } } }); }
      @Get('d') d() { return items.createQueryBuilder('i').where('i.id = :id', { id: userId }).getMany(); }
    }`),
    [],
  );
});

test('an in-list over a variable that is not request input bounds the rows', () => {
  assert.equal(
    findings(`export class Items { @Get() a() { return prisma.user.findMany({ where: { id: { in: ids } } }); } }`)
      .length,
    0,
  );
});

test('stays silent outside request handlers and when the rows never reach the response', () => {
  assert.deepEqual(
    findings(`export class Jobs {
      @Cron('0 * * * *') async nightly() { return prisma.user.findMany(); }
      async helper() { return prisma.user.findMany(); }
    }
    export class Items {
      @Get('a') async a() { const rows = await prisma.user.findMany(); return rows.length; }
      @Get('b') async b() { const rows = await prisma.user.findMany(); return rows.slice(0, 10); }
      @Get('c') async c() { const rows = await prisma.user.findMany(); await this.audit(rows); return 'ok'; }
      @Get('d') async d() { return prisma.user.count(); }
      audit(rows: unknown) { return rows; }
    }`),
    [],
  );
});

test('stays silent when the options are not a literal', () => {
  assert.deepEqual(
    findings(`declare const options: object;
    export class Items { @Get() a() { return prisma.user.findMany(options); } @Post() b() { return prisma.user.findMany({ ...options }); } }`),
    [],
  );
});

test('Drizzle: reports select().from() without limit and stays silent with limit, count or a unique eq', () => {
  const source = `import { pgTable, uuid, text, type Database } from 'drizzle-orm/pg-core';
import { eq, count } from 'drizzle-orm';
import { Get } from '@nestjs/common';
const notes = pgTable('notes', { id: uuid().primaryKey(), title: text() });
declare const db: Database;
export class Notes {
  @Get('a') a() { return db.select().from(notes).where(eq(notes.title, 'x')); }
  @Get('b') b() { return db.select().from(notes).limit(10); }
  @Get('c') c() { return db.select({ total: count() }).from(notes); }
  @Get('d') d() { return db.select().from(notes).where(eq(notes.id, 'x')); }
}`;
  const found = lint(source, { ...files, ...drizzle }).filter((finding: Finding) => finding.ruleId === RULE_ID);
  assert.deepEqual(
    found.map((finding: Finding) => finding.line),
    [7],
  );
});

const hopHeader = `class Service {
  all() { return prisma.user.findMany(); }
  pagedBy(page: number) { return prisma.user.findMany({ where: { id: page } }); }
  limited(take?: number) { return prisma.user.findMany(); }
  fixed() { return prisma.user.findMany({ take: 10 }); }
  counted() { return prisma.user.findMany().then((rows) => rows.length); }
  inner() { return this.all(); }
}
declare const svc: Service;
`;

function hopFindings(body: string) {
  const lines = (header + hopHeader).split('\n').length - 1;
  return findings(hopHeader + body).map((finding: Finding) => ({ ...finding, line: lineOf(finding) - lines }));
}

test('follows one hop from a handler into the method whose result it returns', () => {
  const found = hopFindings(`export class Users {
  @Get('a') a() { return svc.all(); }
  @Get('b') async b() { return await svc.all(); }
  @Get('c') async c() { const rows = await svc.all(); response.json(rows); }
}`);
  assert.equal(found.length, 1);
  assert.equal(found[0].line, -7, 'the finding sits on the query inside the service');
  assert.match(found[0].message, /request handler a\(\)/);
  assert.match(reasonOf(found[0]), /service method a handler returns/);
});

test('one-hop findings stay quiet for paged methods, bounded queries and unreturned results', () => {
  assert.deepEqual(
    hopFindings(`export class Users {
  @Get('a') a() { return svc.pagedBy(1); }
  @Get('b') b() { return svc.limited(5); }
  @Get('c') c() { return svc.fixed(); }
  @Get('d') d() { return svc.counted(); }
  @Get('e') async e() { await svc.all(); return 'ok'; }
  @Get('f') f() { return svc.inner(); }
}`),
    [],
  );
});

test('follows Mongoose query modifiers like .session() before .limit() or .exec()', () => {
  const mongooseFiles = {
    ...files,
    'node_modules/mongoose/index.d.ts': `export declare class Query<T> {
      session(s: unknown): this;
      where(filter: string | object): this;
      equals(v: unknown): this;
      setOptions(options: object): this;
      collation(opts: object): this;
      limit(n: number): this;
      exec(): Promise<T>;
    }
    export declare class Model<T> { find(filter?: object): Query<T[]>; }`,
  };
  const mongooseHeader = `import { Controller, Get } from '@nestjs/common';
import type { Model } from 'mongoose';
declare const UserModel: Model<{ id: number }>;
`;
  const findingsOf = (chain: string) =>
    lint(
      `${mongooseHeader}@Controller() export class Users {
  @Get('all') all(tx: unknown) {
    return ${chain};
  }
}`,
      mongooseFiles,
    ).filter((finding: Finding) => finding.ruleId === RULE_ID);
  assert.deepEqual(findingsOf('UserModel.find().session(tx).collation({ locale: "en" }).limit(50).exec()'), []);
  assert.deepEqual(findingsOf("UserModel.find().where({ _id: '507f1f77bcf86cd799439011' }).exec()"), []);
  assert.deepEqual(findingsOf('UserModel.find().setOptions({ limit: 50 }).exec()'), []);
  assert.deepEqual(
    findingsOf(
      "UserModel.find().where({ _id: { $in: ['507f1f77bcf86cd799439011', '507f1f77bcf86cd799439012'] } }).exec()",
    ),
    [],
  );
  const uncappedList = lint(
    `${mongooseHeader}@Controller() export class Users {
  @Get('all') all(@Body() body: { ids: string[] }) {
    return UserModel.find().where({ _id: { $in: body.ids } }).exec();
  }
}`.replace('Controller, Get', 'Controller, Get, Body'),
    {
      ...mongooseFiles,
      'node_modules/@nestjs/common/index.d.ts': `${files['node_modules/@nestjs/common/index.d.ts']}
    export declare function Body(): ParameterDecorator;`,
    },
  ).filter((finding: Finding) => finding.ruleId === RULE_ID);
  assert.equal(uncappedList.length, 1);
  assert.equal(lineOf(uncappedList[0]), mongooseHeader.split('\n').length + 2, 'the finding sits on the find() call');
  assert.deepEqual(
    findingsOf(
      "UserModel.find().where({ _id: { $in: ids } }).where({ _id: { $in: ['507f1f77bcf86cd799439011'] } }).exec()",
    ),
    [],
  );
  assert.equal(findingsOf('UserModel.find().where({ active: true }).exec()').length, 1);
  assert.equal(findingsOf('UserModel.find().setOptions({ lean: true }).exec()').length, 1);

  const unbounded = findingsOf('UserModel.find().session(tx).exec()');
  assert.equal(unbounded.length, 1);
  assert.equal(lineOf(unbounded[0]), mongooseHeader.split('\n').length + 2, 'the finding sits on the find() call');
});

test('recognises alias-renamed ternary clamps, <= upper bounds, and numeric allowlists', () => {
  const source = `${header}
export class Capped {
  @Get('ternary') ternary(request: { query: { limit: string } }) {
    const limit = Number(request.query.limit);
    const take = limit > 100 ? 100 : limit;
    return prisma.user.findMany({ take });
  }
  @Get('range') range(request: { query: { limit: string } }) {
    const limit = Number(request.query.limit);
    if (!(limit >= 1 && limit <= 100)) return [];
    return prisma.user.findMany({ take: limit });
  }
  @Get('positive') positive(request: { query: { limit: string } }) {
    const limit = Number(request.query.limit);
    if (limit <= 100) return prisma.user.findMany({ take: limit });
    return [];
  }
  @Get('allowlist') allowlist(request: { query: { limit: string } }) {
    const limit = Number(request.query.limit);
    const take = [10, 25, 50].includes(limit) ? limit : 10;
    return prisma.user.findMany({ take });
  }
  @Get('uncapped') uncapped(request: { query: { limit: string } }) {
    const limit = Number(request.query.limit);
    return prisma.user.findMany({ take: limit });
  }
  @Get('minOnly') minOnly(request: { query: { limit: string } }) {
    const MIN_LIMIT = 10;
    const limit = Number(request.query.limit);
    if (limit < MIN_LIMIT) return [];
    return prisma.user.findMany({ take: limit });
  }
  @Get('unrelatedName') unrelatedName(request: { query: { limit: string } }, other: { limit: number }) {
    const limit = Number(request.query.limit);
    if (other.limit <= 100) return prisma.user.findMany({ take: limit });
    return [];
  }
  @Get('nonTerminatingAllowlist') nonTerminatingAllowlist(request: { query: { limit: string } }) {
    const limit = Number(request.query.limit);
    if ([10, 25, 50].includes(limit)) Math.abs(limit);
    return prisma.user.findMany({ take: limit });
  }
}`;
  const found = lint(source, files).filter((finding: Finding) => finding.ruleId === RULE_ID);
  assert.equal(found.length, 4);
});

const bodyFiles = {
  ...files,
  'node_modules/@nestjs/common/index.d.ts': `${files['node_modules/@nestjs/common/index.d.ts']}
    export declare function Body(): ParameterDecorator;`,
};

// The lines of `source` that hold each marker, in the order given.
function linesOf(source: string, markers: readonly string[]): number[] {
  const lines = source.split('\n');
  return markers.map((marker) => lines.findIndex((line) => line.includes(marker)) + 1);
}

function ruleFindings(source: string, fileMap: Readonly<Record<string, string>>) {
  return lint(source, fileMap).filter((finding: Finding) => finding.ruleId === RULE_ID);
}

test('analysing the same program twice reports the service query both times', () => {
  const source = `${header}${hopHeader}export class Users {
  @Get('a') a() { return svc.all(); }
  @Get('b') b() { return svc.all(); }
}`;
  withProgram(source, files, (program, sourceFile) => {
    const passes = [1, 2].map(() =>
      analyzeFile(program, sourceFile)
        .filter((finding: Finding) => finding.ruleId === RULE_ID)
        .map(({ file, line, message }) => ({ file, line, message })),
    );
    assert.equal(passes[0].length, 1, 'one finding for the query both handlers return');
    assert.deepEqual(passes[1], passes[0]);
  });
});

test('an emptiness check on the id list is not a size cap', () => {
  const source = `import { Body } from '@nestjs/common';
${header}const MAX_IDS = 100;
export class Users {
  @Post('a') a(@Body() body: { ids: number[] }) { if (body.ids.length < 1) return []; return prisma.user.findMany({ where: { id: { in: body.ids } } }); }
  @Post('b') b(@Body() body: { ids: number[] }) { if (body.ids.length > 0) return prisma.user.findMany({ where: { id: { in: body.ids } } }); return []; }
  @Post('c') c(@Body() body: { ids: number[] }) { if (body.ids.length > 100) throw new Error('too many'); return prisma.user.findMany({ where: { id: { in: body.ids } } }); }
  @Post('d') d(@Body() body: { ids: number[] }) { if (body.ids.length > MAX_IDS) throw new Error('too many'); return prisma.user.findMany({ where: { id: { in: body.ids } } }); }
  @Post('e') e(@Body() body: { ids: number[] }) { if (body.ids.length <= MAX_IDS) return prisma.user.findMany({ where: { id: { in: body.ids } } }); return []; }
  @Post('f') f(@Body() body: { ids: number[] }) { const query = prisma.user.findMany({ where: { id: { in: body.ids } } }); if (body.ids.length > 100) throw new Error('too many'); return query; }
}`;
  assert.deepEqual(
    ruleFindings(source, bodyFiles).map(lineOf),
    linesOf(source, ["@Post('a')", "@Post('b')", "@Post('f')"]),
  );
});

test('a one-id limit is a cap with the length on either side of the comparison', () => {
  const source = `import { Body } from '@nestjs/common';
import { SINGLE_ID } from './limits.js';
${header}export class Users {
  @Post('a') a(@Body() body: { ids: number[] }) { if (body.ids.length > 1) return []; return prisma.user.findMany({ where: { id: { in: body.ids } } }); }
  @Post('b') b(@Body() body: { ids: number[] }) { if (1 < body.ids.length) throw new Error(); return prisma.user.findMany({ where: { id: { in: body.ids } } }); }
  @Post('c') c(@Body() body: { ids: number[] }) { if (body.ids.length <= SINGLE_ID) return prisma.user.findMany({ where: { id: { in: body.ids } } }); return []; }
  @Post('d') d(@Body() body: { ids: number[] }) { if (1 >= body.ids.length) return prisma.user.findMany({ where: { id: { in: body.ids } } }); return []; }
  @Post('e') e(@Body() body: { ids: number[] }) { if (body.ids.length >= SINGLE_ID) return prisma.user.findMany({ where: { id: { in: body.ids } } }); return []; }
}`;
  const limits = { 'limits.ts': 'export const SINGLE_ID = 1;' };
  assert.deepEqual(ruleFindings(source, { ...bodyFiles, ...limits }).map(lineOf), linesOf(source, ["@Post('e')"]));
});

test('a compound guard must cap the id list on every path to the query', () => {
  const source = `import { Body } from '@nestjs/common';
${header}declare const strict: boolean;
export class Users {
  @Post('a') a(@Body() body: { ids: number[] }) { if (100 < body.ids.length && strict) return []; return prisma.user.findMany({ where: { id: { in: body.ids } } }); }
  @Post('b') b(@Body() body: { ids: number[] }) { if (100 < body.ids.length || strict) return []; return prisma.user.findMany({ where: { id: { in: body.ids } } }); }
  @Post('c') c(@Body() body: { ids: number[] }) { if (body.ids.length <= 100 || strict) return prisma.user.findMany({ where: { id: { in: body.ids } } }); return []; }
  @Post('d') d(@Body() body: { ids: number[] }) { if (body.ids.length <= 100 && strict) return prisma.user.findMany({ where: { id: { in: body.ids } } }); return []; }
  @Post('e') e(@Body() body: { ids: number[] }) { if ((body.ids.length <= 100 && strict) || body.ids.length <= 10) return prisma.user.findMany({ where: { id: { in: body.ids } } }); return []; }
}`;
  assert.deepEqual(ruleFindings(source, bodyFiles).map(lineOf), linesOf(source, ["@Post('a')", "@Post('c')"]));
});

test('an imported or configured cap on the id list is a size cap, an imported emptiness check is not', () => {
  const source = `import { Body } from '@nestjs/common';
import { MAX_IDS, MIN_IDS } from './limits.js';
${header}declare const config: { maxIds: number };
export class Users {
  @Post('a') a(@Body() body: { ids: number[] }) { if (body.ids.length > MAX_IDS) throw new Error('too many'); return prisma.user.findMany({ where: { id: { in: body.ids } } }); }
  @Post('b') b(@Body() body: { ids: number[] }) { if (body.ids.length > config.maxIds) throw new Error('too many'); return prisma.user.findMany({ where: { id: { in: body.ids } } }); }
  @Post('c') c(@Body() body: { ids: number[] }) { if (body.ids.length < MIN_IDS) return []; return prisma.user.findMany({ where: { id: { in: body.ids } } }); }
}`;
  const limits = { 'limits.ts': 'export const MAX_IDS = 100;\nexport const MIN_IDS = 1;' };
  assert.deepEqual(ruleFindings(source, { ...bodyFiles, ...limits }).map(lineOf), linesOf(source, ["@Post('c')"]));
});

test('only the parameter name, word by word, marks a service method as paged', () => {
  const source = `${header}class Lookup {
  byName(firstName: string) { return prisma.user.findMany({ where: { name: firstName } }); }
  byHome(homepage: string) { return prisma.user.findMany({ where: { url: homepage } }); }
  paged(page: number) { return prisma.user.findMany({ where: { rank: page } }); }
  limited(pageSize: number) { return prisma.user.findMany({ where: { rank: pageSize } }); }
  cursored({ cursor }: { cursor?: string }) { return prisma.user.findMany({ where: { after: cursor } }); }
}
declare const lookup: Lookup;
export class Users {
  @Get('a') a() { return lookup.byName('x'); }
  @Get('b') b() { return lookup.byHome('x'); }
  @Get('c') c() { return lookup.paged(1); }
  @Get('d') d() { return lookup.limited(20); }
  @Get('e') e() { return lookup.cursored({}); }
}`;
  assert.deepEqual(ruleFindings(source, files).map(lineOf), linesOf(source, ['byName(firstName', 'byHome(homepage']));
});

test('Drizzle: a primary key inside and() pins the row, inside or() it does not', () => {
  const source = `import { pgTable, uuid, text, type Database } from 'drizzle-orm/pg-core';
import { eq, and, or } from 'drizzle-orm';
import { Get } from '@nestjs/common';
const notes = pgTable('notes', { id: uuid().primaryKey(), orgId: uuid(), title: text() });
declare const db: Database;
export class Notes {
  @Get('a') a() { return db.select().from(notes).where(and(eq(notes.id, 'x'), eq(notes.orgId, 'o'))); }
  @Get('b') b() { return db.select().from(notes).where(or(eq(notes.id, 'x'), eq(notes.orgId, 'o'))); }
}`;
  assert.deepEqual(ruleFindings(source, { ...files, ...drizzle }).map(lineOf), linesOf(source, ["@Get('b')"]));
});

const operatorTypes = `${typeormTypes}
export declare function Equal<T>(value: T): FindOperator<T>;
export interface Repository<T> { findAndCountBy(where: object): Promise<[T[], number]> }`;

test('TypeORM: range and negation operators on the key do not pin a row, Equal does', () => {
  const source = `${header}import { MoreThan, Not, Equal } from 'typeorm';
export class Items {
  @Get('a') a() { return items.find({ where: { id: MoreThan(userId) } }); }
  @Get('b') b() { return items.findBy({ id: Not(userId) }); }
  @Get('c') c() { return items.findBy({ id: Equal(userId) }); }
  @Get('d') d() { return items.find({ where: { id: Number(userId) } }); }
}`;
  const typed = { ...files, 'node_modules/typeorm/index.d.ts': operatorTypes };
  assert.deepEqual(ruleFindings(source, typed).map(lineOf), linesOf(source, ["@Get('a')", "@Get('b')"]));
});

test('TypeORM: EntityManager reads take the entity first, and findAndCount forms are lists', () => {
  const source = `${header}import { EntityManager } from 'typeorm';
declare const manager: EntityManager;
export class Items {
  @Get('a') a() { return manager.find(Item, { where: { name: 'x' } }); }
  @Get('b') b() { return manager.find(Item, { where: { id: userId } }); }
  @Get('c') c() { return manager.find(Item, { where: { name: 'x' }, take: 20 }); }
  @Get('e') e() { return items.findAndCount({ where: { name: 'x' } }); }
  @Get('f') f() { return items.findAndCountBy({ name: 'x' }); }
  @Get('g') g() { return items.findAndCount({ where: { name: 'x' }, take: 20 }); }
}`;
  const typed = { ...files, 'node_modules/typeorm/index.d.ts': operatorTypes };
  assert.deepEqual(ruleFindings(source, typed).map(lineOf), linesOf(source, ["@Get('a')", "@Get('e')", "@Get('f')"]));
});

test('TypeORM pagination rules inspect the second argument on EntityManager reads', () => {
  const source = `${header}import { EntityManager } from 'typeorm';
import { Query } from '@nestjs/common';
declare const manager: EntityManager;
export class Items {
  @Get('a') a(@Query('size') size: number) { return manager.find(Item, { take: size, skip: 50000 }); }
  @Get('b') b(@Query('size') size: number) { return manager.findAndCount(Item, { take: size, skip: 50000 }); }
  @Get('c') c() { return manager.findAndCount(Item, { take: 20, skip: 10 }); }
}`;
  const typed = {
    ...files,
    'node_modules/typeorm/index.d.ts': `${operatorTypes}
    export interface EntityManager { findAndCount<T>(entity: new () => T, options?: FindManyOptions<T>): Promise<[T[], number]> }`,
  };
  const found = lint(source, typed);
  for (const rule of [RULE_ID, 'orm-deep-offset']) {
    assert.deepEqual(
      found.filter((finding) => finding.ruleId === rule).map(lineOf),
      linesOf(source, ["@Get('a')", "@Get('b')"]),
    );
  }
});

test('Sequelize: an array matched against the key is an id list, as Op.in is', () => {
  const source = `import { Controller, Post, Body } from '@nestjs/common';
import { Model, Op } from 'sequelize';
class User extends Model {}
@Controller() export class Users {
  @Post('a') a(@Body() body: { ids: number[] }) { return User.findAll({ where: { id: body.ids } }); }
  @Post('b') b(@Body() body: { ids: number[] }) { return User.findAll({ where: { id: { [Op.in]: body.ids } } }); }
  @Post('c') c() { return User.findAll({ where: { id: [1, 2] } }); }
  @Post('d') d(@Body() body: { id: number }) { return User.findAll({ where: { id: body.id } }); }
}`;
  assert.deepEqual(
    ruleFindings(source, { ...bodyFiles, ...sequelize }).map(lineOf),
    linesOf(source, ["@Post('a')", "@Post('b')"]),
  );
});

test('Sequelize v7 and a MikroORM driver EntityManager are recognised', () => {
  const sequelizeSource = `import { Get } from '@nestjs/common';
import { Model } from '@sequelize/core';
class User extends Model {}
export class Users { @Get('a') a() { return User.findAll({ where: { active: true } }); } }`;
  const sequelizeCore = {
    ...files,
    'node_modules/@sequelize/core/package.json': '{"name":"@sequelize/core","types":"index.d.ts"}',
    'node_modules/@sequelize/core/index.d.ts': sequelize['node_modules/sequelize/index.d.ts'],
  };
  assert.equal(ruleFindings(sequelizeSource, sequelizeCore).length, 1);
  const mikroSource = `import { Get } from '@nestjs/common';
import type { EntityManager } from '@mikro-orm/postgresql';
declare const manager: EntityManager;
export class Items { @Get('a') a() { return manager.find('Item', { name: 'x' }); } }`;
  const mikroDriver = {
    ...files,
    'node_modules/@mikro-orm/core/index.d.ts': `export class EntityManager {
      find<T>(entity: string, where: object, options?: object): Promise<T[]>;
    }`,
    'node_modules/@mikro-orm/knex/index.d.ts': `import { EntityManager } from '@mikro-orm/core';
      export class SqlEntityManager extends EntityManager { getKnex(): unknown; }`,
    'node_modules/@mikro-orm/postgresql/index.d.ts':
      "export { SqlEntityManager as EntityManager } from '@mikro-orm/knex';",
  };
  assert.equal(ruleFindings(mikroSource, mikroDriver).length, 1);
});

test('raw SQL: a primary key in an AND chain pins the row, in an OR it does not', () => {
  const source = `${header}export class Items {
  @Get('a') async a() { return (await pool.query('select * from items where org_id = $1 and id = $2', [1, userId])).rows; }
  @Get('b') async b() { return (await pool.query('select * from items i where i.org_id = $1 and i.id = $2 order by i.name', [1, userId])).rows; }
  @Get('c') async c() { return (await pool.query('select * from items where org_id = $1 or id = $2', [1, userId])).rows; }
  @Get('d') async d() { return (await pool.query('select * from items where not (org_id = $1 and id = $2)', [1, userId])).rows; }
}`;
  assert.deepEqual(ruleFindings(source, files).map(lineOf), linesOf(source, ["@Get('c')", "@Get('d')"]));
});
