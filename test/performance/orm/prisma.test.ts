import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint, withProgram } from '../helpers.js';
import type { Node, SourceFile } from 'typescript';
import type { Finding, PerformanceRuleContext, ProgramAdapter } from '../../../lib/shared/types.js';
import { lineOfFinding } from '../../types/finding-line.js';
import { checkPrismaRawTemplate } from '../../../lib/performance/orm/prisma.js';
import { loadSyntax } from '../../../lib/shared/analysis/compiler.js';

const delegateDeclaration = `
  export interface UserDelegate {
    findMany(options?: object): Promise<{ id: number, active: boolean }[]>;
    findUnique(options: object): Promise<{ id: number } | null>;
    count(options?: object): Promise<number>;
    create(options: object): Promise<{ id: number }>;
    createMany(options: object): Promise<{ count: number }>;
  }`;
const legacyFiles = {
  'node_modules/@prisma/client/index.d.ts': "export * from '.prisma/client';",
  'node_modules/.prisma/client/index.d.ts':
    delegateDeclaration + 'export declare class PrismaClient { user: UserDelegate }',
};

test('Prisma group updates need the accumulated map value and the matching group key', () => {
  const source = `import { PrismaClient } from '@prisma/client';
    export async function sync(db: PrismaClient, rows: {id: string; status: string}[], other: string[]) {
      const groups = new Map<string,string[]>();
      const singletons = new Map<string,string[]>();
      for (const {id,status} of rows) {
        const prior = groups.get(status);
        if (prior) prior.push(id);
        else groups.set(status,[id]);
        singletons.set(id,[id]);
      }
      for (const [status, ids] of groups) {
        await db.user.updateMany({where:{id:{in:ids}},data:{status}});
        await db.user.updateMany({where:{id:{in:other}},data:{status}});
        await db.user.updateMany({where:{id:{in:ids}},data:{status:'other'}});
      }
      for (const [status, ids] of singletons) {
        await db.user.updateMany({where:{id:{in:ids}},data:{status}});
      }
    }`;
  const findings = lint(source, {
    'node_modules/@prisma/client/index.d.ts': `
    export interface UserDelegate { updateMany(options: object): Promise<number> }
    export declare class PrismaClient { user: UserDelegate }`,
  });
  assert.deepEqual(
    findings
      .filter((finding) => finding.ruleId === 'prisma-query-in-loop')
      .map((finding) => [finding.line, !!finding.contextualReason]),
    [
      [12, true],
      [13, false],
      [14, false],
      [17, false],
    ],
  );
});

test('Prisma distinguishes actual raw batches and per-item mutations', () => {
  const source = `import {PrismaClient, Prisma} from '@prisma/client';
    export async function run(db: PrismaClient, ids: number[]) {
      for(let index=0;index<ids.length;index+=50) {
        const chunk = ids.slice(index,index+50);
        await db.$queryRaw\`SELECT id FROM users WHERE id = ANY(\${chunk})\`;
        await db.$queryRaw\`SELECT id FROM users WHERE id IN (\${Prisma.join(chunk)})\`;
        await db.$queryRawUnsafe('SELECT id FROM users WHERE id = $1',ids[index]);
        await db.user.deleteMany({where: ({id: ({in:chunk})})});
        await db.user.deleteMany({where: {id:ids[index]}});
      }
    }`;
  const findings = lint(source, {
    'node_modules/@prisma/client/index.d.ts': `
    export interface UserDelegate {deleteMany(options: object): Promise<number>}
    export declare class PrismaClient {
      user: UserDelegate;
      $queryRaw(query: TemplateStringsArray, ...values: unknown[]): Promise<unknown>;
      $queryRawUnsafe(query: string, ...values: unknown[]): Promise<unknown>;
    }
    export declare namespace Prisma {function join(ids: number[]): string}`,
  });
  assert.deepEqual(
    findings.filter((finding) => finding.ruleId === 'prisma-query-in-loop').map((finding) => finding.line),
    [7, 9],
  );
});

test('Prisma loop advice qualifies per-item effect and result dependencies', () => {
  const source = `import type {PrismaClient} from '@prisma/client';
    declare function upload(value: number): Promise<{ key: string }>;
    declare function enqueue(id: number): Promise<void>;
    async function run(db: PrismaClient, items: number[]) {
      for (const item of items) {
        const uploaded = await upload(item);
        await db.user.create({ data: { name: uploaded.key } }); // earlier
      }
      await Promise.all(items.map(async (item) => {
        const created = await db.user.create({ data: { id: item } }); // later
        await enqueue(created.id);
      }));
      for (const item of items) {
        const metadata = await upload(item);
        await db.user.create({ data: { id: item, name: '' as typeof metadata.key } }); // independent at runtime
      }
      for (const item of items) {
        let created = await db.user.create({ data: { id: item } });
        created = { id: item };
        await enqueue(created.id);
      }
      for (const locale of ['en', 'fr']) {
        await db.user.create({ data: { locale } });
      }
      for (const item of items) {
        const uploaded = await upload(item);
        uploaded.key = String(item);
        await db.user.create({ data: { name: uploaded.key } }); // overwritten
      }
      for (const item of items) {
        const created = await db.user.create({ data: { id: item } }); // replaced
        created.id = item;
        await enqueue(created.id);
      }
    }`;
  const findings = lint(source, legacyFiles).filter(({ ruleId }) => ruleId === 'prisma-query-in-loop');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [7, 10, 15, 18, 28, 31],
  );
  assert.match(findings[0].contextualReason ?? '', /earlier awaited operation/);
  assert.match(findings[1].contextualReason ?? '', /returned row/);
  assert.doesNotMatch(findings[0].message + findings[1].message, /Use `createMany`/);
  assert.equal(findings[2].contextualReason, undefined);
  assert.match(findings[2].message, /Use `createMany`/);
  assert.equal(findings[3].contextualReason, undefined);
  assert.equal(findings[4].contextualReason, undefined);
  assert.equal(findings[5].contextualReason, undefined);
});

test('loop queries distinguish a terminating lookup from repeats through retries and outer items', () => {
  const source = `import type {PrismaClient} from '@prisma/client';
    async function check(db: PrismaClient, ids: number[]) {
      for (const id of ids) {
        if (id < 0) {
          const row = await db.user.findMany({ where: { id } });
          throw Error(String(row));
        }
        await db.user.findMany({ where: { id } }); // repeat
      }
      for (const id of ids) {
        try { return await db.user.findMany({ where: { id } }); } catch { continue; } // repeat
      }
      for (const outer of ids) for (const id of ids) {
        await db.user.findMany({ where: { id } }); // repeat
        break;
      }
      for (const id of ids) {
        if (id > 0) {
          await db.user.findMany({ where: { id } }); // repeat
          if (id < 100) continue;
        }
        throw Error();
      }
      for (const id of ids) {
        const rows = await db.user.findMany({ where: { id } });
        return rows;
      }
    }`;
  const repeated = source.split('\n').flatMap((line, index) => (line.includes('// repeat') ? [index + 1] : []));
  assert.deepEqual(
    lint(source, legacyFiles)
      .filter((finding: Finding) => finding.ruleId === 'prisma-query-in-loop')
      .map((finding: Finding) => finding.line),
    repeated,
  );
});

test('bulk predicates and advancing keysets are distinguished from per-item and stationary reads', () => {
  const source = `import type {PrismaClient} from '@prisma/client';
    async function check(db: PrismaClient, pages: {id:number}[][], fixedIds: number[]) {
      for (const page of pages) {
        const ids = [...new Set(page.map(record => record.id))];
        await db.user.findMany({ where: { owner: { in: ids } } });
        await db.user.findMany({ where: { OR: page.map(record => ({ id: record.id })) } });
        for (const item of page) {
          await db.user.findMany({ where: { id: item.id, owner: { in: ids } } }); // repeat
        }
        await db.user.findMany({ where: { id: { in: fixedIds } } }); // repeat
      }
      let after: number | undefined;
      for (;;) {
        const rows = await db.user.findMany({ where: { id: { gt: after } }, orderBy: { id: 'asc' }, take: 100 });
        const last = rows.at(-1);
        if (!last) break;
        after = last.id;
      }
      for (;;) {
        const rows = await db.user.findMany({ where: { id: 10 }, take: 100 }); // repeat
        if (!rows.length) break;
        after = rows[rows.length - 1].id;
      }
    }`;
  const repeated = source.split('\n').flatMap((line, index) => (line.includes('// repeat') ? [index + 1] : []));
  assert.deepEqual(
    lint(source, legacyFiles)
      .filter((finding: Finding) => finding.ruleId === 'prisma-query-in-loop')
      .map((finding: Finding) => finding.line),
    repeated,
  );
});

test('a keyset advances the same ordered field by a strict boundary or an explicitly skipped cursor', () => {
  const ordered = "orderBy: { id: 'asc' }, take: 100";
  const cases = [
    [`where: after ? { id: { gt: after } } : undefined, ${ordered}`],
    [`where: { enabled: true, ...(after ? { id: { gt: after } } : {}) }, ${ordered}`],
    ["where: { id: { lt: after } }, orderBy: { id: 'desc' }, take: 100"],
    [`cursor: { id: after }, skip: 1, ${ordered}`],
    [`where: { id: after }, ${ordered}`, 'repeat'],
    [`where: { id: { gte: after } }, ${ordered}`, 'repeat'],
    [`where: { id: { lt: after } }, ${ordered}`, 'repeat'],
    [`where: { other: { gt: after } }, ${ordered}`, 'repeat'],
    ["where: { id: { gt: after } }, orderBy: { id: 'asc' }, take: 1", 'repeat'],
    ["where: { id: { gt: after } }, orderBy: { id: 'asc' }, take: dynamicSize", 'repeat'],
    [`where: { id: { gt: after } }, ${ordered}, ...overrides`, 'repeat'],
    [`where: { id: { gt: after }, ...overrides }, ${ordered}`, 'repeat'],
    [`cursor: { id: after }, ${ordered}`, 'repeat'],
    [`where: { OR: [{ id: { gt: after } }, {}] }, ${ordered}`, 'repeat'],
    [`where: { id: { gt: after } }, ${ordered}`, 'repeat', 'rows[rows.length - 1].active'],
    [`where: { id: { gt: after } }, ${ordered}`, 'repeat', undefined, 'after = 0;'],
  ];
  const source = `import type {PrismaClient} from '@prisma/client';
    async function check(db: PrismaClient, dynamicSize: number, overrides: object) {
      let after: number | boolean = 0;
      ${cases
        .map(
          ([options, label, assigned, reset]) =>
            `while (true) { const rows = await db.user.findMany({${options}}); if (!rows.length) break; after = ${assigned || 'rows[rows.length - 1].id'}; ${reset || ''} } // ${label || 'page'}`,
        )
        .join('\n')}
    }`;
  const expected = source.split('\n').flatMap((line, index) => (line.endsWith('// repeat') ? [index + 1] : []));
  assert.deepEqual(
    lint(source, legacyFiles)
      .filter((finding: Finding) => finding.ruleId === 'prisma-query-in-loop')
      .map((finding: Finding) => finding.line),
    expected,
  );
});

test('effective positive batch filters retain singleton grouping, mixed OR, negation and later overrides', () => {
  const source = `import type {PrismaClient} from '@prisma/client';
    async function check(db: PrismaClient, groups: number[][], ids: number[], overrides: object) {
      const singletonGroups = ids.map(id => [id]);
      for (const group of singletonGroups) await db.user.findMany({where: {id: {in: group}}}); // repeat
      for (const group of groups) {
        await db.user.findMany({where: {OR: [{id: {in: group}}, {enabled: true}]}}); // repeat
        await db.user.findMany({where: {NOT: {id: {in: group}}}}); // repeat
        await db.user.findMany({where: {id: {in: group}, ...overrides}}); // repeat
        await db.user.findMany({where: {id: {in: group}, [String('id')]: 1}}); // repeat
        await db.user.findMany({where: {id: {in: group}}, ...overrides}); // repeat
        await db.user.findMany({where: {id: {in: group.map(item => 42)}}}); // repeat
        await db.user.findMany({where: {id: {in: group}, id: 1}}); // repeat
        await db.user.findMany({where: {OR: [{id: {in: group}}, {owner: {in: group}}]}});
        await db.user.findMany({where: {AND: [{id: {in: group}}, {enabled: true}]}});
        await db.user.findMany({where: {AND: {AND: {id: {in: group}}}}});
        await db.user.findMany({where: {AND: [{NOT: {id: {in: group}}}]}}); // repeat
        await db.user.findMany({where: {AND: {id: {in: group}}, ...overrides}}); // repeat
        await db.user.findMany({where: {...overrides, id: {in: group}}});
      }
    }`;
  const expected = source.split('\n').flatMap((line, index) => (line.endsWith('// repeat') ? [index + 1] : []));
  assert.deepEqual(
    lint(source, legacyFiles)
      .filter((finding: Finding) => finding.ruleId === 'prisma-query-in-loop')
      .map((finding: Finding) => finding.line),
    expected,
  );
});

test('flags per-item reads and single-row writes through the resolved Prisma delegate', () => {
  const source = `import { PrismaClient as Database } from '@prisma/client';
    import type * as Prisma from '@prisma/client';
    async function load(db: Prisma.PrismaClient, ids: number[]) {
      const users = db.user;
      for (const id of ids) {
        await users.findMany({ where: { id } });
        await users.create({ data: { id } });
      }
    }
    const db = new Database();
    const jobs = [1, 2].map(id => db.user.findUnique({ where: { id } }));`;
  const findings = lint(source, legacyFiles);
  assert.deepEqual(
    findings.map((finding: Finding) => [finding.line, finding.ruleId]),
    [
      [6, 'prisma-query-in-loop'],
      [7, 'prisma-query-in-loop'],
    ],
  );
});

test('lazy Prisma builders and concurrent unique lookups stay quiet while sequential and consumed queries report', () => {
  const source = `import { PrismaClient } from '@prisma/client';
    async function run(db: PrismaClient, ids: number[]) {
      ids.map(id => db.user.findMany({ where: { id } }));
      await Promise.all(ids.map(id => db.user.findUnique({ where: { id } })));
      for (const id of ids) {
        db.user.findMany({ where: { id } });
        await db.user.findUnique({ where: { id } });
        db.user.findMany({ where: { id } }).then(rows => rows.length);
      }
      await Promise.all(ids.map(id => db.user.findMany({ where: { id } })));
      (await db.user.findMany()).length;
    }`;
  assert.deepEqual(
    lint(source, legacyFiles)
      .filter(({ ruleId }) => ruleId !== 'floating-promise')
      .map(({ line, ruleId }) => [line, ruleId]),
    [
      [7, 'prisma-query-in-loop'],
      [8, 'prisma-query-in-loop'],
      [10, 'prisma-query-in-loop'],
    ],
  );
});

test('count materialization requires a direct awaited length and count-compatible options', () => {
  const source = `import { PrismaClient } from '@prisma/client';
    async function counts(db: PrismaClient) {
      const where = { enabled: true };
      const direct = (await db.user.findMany()).length;
      const filtered = (await (db.user.findMany({ where }))).length;
      const options = { distinct: ['id'] };
      const distinct = (await db.user.findMany(options)).length;
      const distinctLiteral = (await db.user.findMany({ distinct: ['id'] })).length;
      const spread = (await db.user.findMany({ ...options })).length;
      const page = (await db.user.findMany({ take: 10 })).length;
      const selected = (await db.user.findMany({ select: { id: true } })).length;
      const rows = await db.user.findMany();
      const first = rows[0];
      const total = await db.user.count({ where });
      (await db.user.findMany()).length = 0;
    }`;
  const findings = lint(source, legacyFiles);
  assert.deepEqual(
    findings.map((finding: Finding) => [finding.line, finding.ruleId]),
    [
      [4, 'prisma-count-materialization'],
      [5, 'prisma-count-materialization'],
    ],
  );
});

test('resolves a delegate from modern project-local generated model declarations', () => {
  const files = {
    'orm/models/User.ts':
      "/* This is code generated by Prisma. */ import type * as runtime from '@prisma/client/runtime/client';" +
      delegateDeclaration,
    'orm/client.ts':
      "import type { UserDelegate } from './models/User';" + ' export interface PrismaClient { user: UserDelegate }',
    'node_modules/@prisma/client/runtime/client.d.ts': 'export {};',
  };
  const findings = lint(
    `import type { PrismaClient } from './orm/client';
    async function counts(db: PrismaClient) { return (await db.user.findMany({})).length; }`,
    files,
  );
  assert.deepEqual(
    findings.map((finding: Finding) => finding.ruleId),
    ['prisma-count-materialization'],
  );
});

test('first-row materialization keeps filters, ordering and nullable result semantics explicit', () => {
  const findings = lint(
    `import { PrismaClient } from '@prisma/client';
async function first(db: PrismaClient, options: object, fake: {findMany(): Promise<number[]>}) {
  const where = {enabled: true};
  const orderBy = [{score: 'desc'}, {id: 'asc'}];
  const first = (await db.user.findMany({where, orderBy}))[0];
  const projected = (await db.user.findMany({select: {id: true}}))[0]?.id;
  const specified = (await db.user.findMany({take: 1}))[0];
  const cursor = (await db.user.findMany({cursor: {id: 10}}))[0];
  const skipped = (await db.user.findMany({skip: 5}))[0];
  const distinct = (await db.user.findMany({distinct: ['id']}))[0];
  const dynamic = (await db.user.findMany(options))[0];
  const spread = (await db.user.findMany({...options}))[0];
  const second = (await db.user.findMany())[1];
  const other = (await fake.findMany())[0];
  (await db.user.findMany())[0].id = 0;
  delete (await db.user.findMany())[0];
  return (await db.user.findMany())[0];
}`,
    legacyFiles,
  );
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [
      ['prisma-first-materialization', 5],
      ['prisma-first-materialization', 6],
      ['prisma-first-materialization', 17],
    ],
  );
  assert.match(findings[0].message, /findFirst/);
  assert.match(findings[0].message, /null/);
  assert.match(findings[0].message, /undefined/);
});

test('Prisma recognizes simple inline filters and top-K sorts on unbounded model queries', () => {
  const findings = lint(
    `import { PrismaClient } from '@prisma/client';
async function load(db: PrismaClient, key: number, method: (row: {id:number}) => boolean) {
  const booleans = (await db.user.findMany({select: {active: true}})).filter(row => row.active === false);
  const negative = (await db.user.findMany({where: {active: true}})).filter(row => row.id === -1);
  const top = (await db.user.findMany()).sort((a,b) => b.id - a.id).slice(0, 2);
  const first = (await db.user.findMany({orderBy: {id: 'desc'}})).sort((a,b) => a.id - b.id)[0];
  const pushed = await db.user.findMany({where: {active: true}, orderBy: {id: 'asc'}, take: 2});
  const page = (await db.user.findMany({take: 2})).filter(row => row.active === true);
  const omitted = (await db.user.findMany({select: {id: true}})).filter(row => row.active === true);
  const opaque = (await db.user.findMany()).filter(method);
  const externalValue = (await db.user.findMany()).filter(row => row.id === key);
  const computed = (await db.user.findMany()).filter(row => row.id * 2 === 4);
  const compound = (await db.user.findMany()).filter(row => row.active === true && row.id === 2);
  const offset = (await db.user.findMany()).sort((a,b) => a.id - b.id).slice(1, 2);
  const noPrefix = (await db.user.findMany()).sort((a,b) => a.id - b.id);
  const valueComparison = (await db.user.findMany()).sort((a,b) => Number(a.active) - Number(b.active))[0];
  if (key === 3 || key === 5) {
    const narrowedTop = (await db.user.findMany()).sort((a, b) => b.id - a.id).slice(0, key);
  }
}`,
    legacyFiles,
  );
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    [
      ['prisma-filter-materialization', 3],
      ['prisma-filter-materialization', 4],
      ['prisma-top-k-materialization', 5],
      ['prisma-top-k-materialization', 6],
      ['prisma-top-k-materialization', 18],
    ],
  );
  // The comparator decides the order: `b.id - a.id` is descending, `a.id - b.id` ascending.
  assert.match(findings[2].message, /field: 'desc'/);
  assert.match(findings[3].message, /field: 'asc'/);
});

test('leaves lookalike repositories, batched queries, and deferred callbacks alone', () => {
  const source = `import { PrismaClient } from '@prisma/client';
    import type * as runtime from '@prisma/client/runtime/client';
    interface UserDelegate { findMany(): Promise<number[]> }
    async function load(db: PrismaClient, fake: UserDelegate, ids: number[]) {
      const rows = await db.user.findMany({ where: { id: { in: ids } } });
      const callbacks = [];
      for (const id of ids) {
        await fake.findMany();
        callbacks.push(() => db.user.findMany({ where: { id } }));
      }
      return rows;
    }`;
  assert.deepEqual(
    lint(source, {
      ...legacyFiles,
      'node_modules/@prisma/client/runtime/client.d.ts': 'export {};',
    }),
    [],
  );
});

test('discarded counts, filters and sorted prefixes do not suggest server-side materialization changes', () => {
  assert.deepEqual(
    lint(
      `import type { PrismaClient } from '@prisma/client';
    async function run(db: PrismaClient) {
      void (await db.user.findMany()).length;
      ((await db.user.findMany())[0], 1);
      void (await db.user.findMany()).filter(row => row.active === true);
      (await db.user.findMany()).sort((a, b) => a.id - b.id).slice(0, 2);
    }`,
      legacyFiles,
    ),
    [],
  );
});

test('a page OR built through a per-row filter helper is one batched read', () => {
  const source = `import type {PrismaClient} from '@prisma/client';
    function windowFor(id: number, since: number) { return { id, owner: { gt: since } }; }
    async function check(db: PrismaClient, pages: {id: number, since: number}[][]) {
      for (const page of pages) {
        await db.user.findMany({ where: { OR: page.map((row) => windowFor(row.id, row.since)) } });
        for (const row of page) await db.user.findMany({ where: { OR: [windowFor(row.id, row.since)] } }); // repeat
      }
    }`;
  const expected = source.split('\n').flatMap((line, index) => (line.endsWith('// repeat') ? [index + 1] : []));
  assert.deepEqual(
    lint(source, legacyFiles)
      .filter((finding: Finding) => finding.ruleId === 'prisma-query-in-loop')
      .map((finding: Finding) => finding.line),
    expected,
  );
});

// analyze.cjs visits calls only, so this drives the check over a TypeScript 6 program directly.
test(
  'raw Prisma tagged templates awaited per item are loop queries',
  {
    skip: process.env.PERF_CHECK_TEST_NATIVE === '1' && 'builds a TypeScript 6 program',
  },
  () => {
    const ts = loadSyntax();
    const source = `import { PrismaClient } from '@prisma/client';
    async function run(db: PrismaClient, ids: number[]) {
      for (const id of ids) await db.$executeRaw\`UPDATE item SET hits = hits + 1 WHERE id = \${id}\`; // repeat
      await db.$transaction(ids.map((id) => db.$executeRaw\`UPDATE item SET hits = 0 WHERE id = \${id}\`));
      for (const id of [1]) await db.$queryRaw\`SELECT \${id}\`;
      await db.$queryRaw\`SELECT 1\`;
    }`;
    const files = {
      'node_modules/@prisma/client/index.d.ts': `export declare class PrismaClient {
      $executeRaw(query: TemplateStringsArray, ...values: unknown[]): Promise<number>;
      $queryRaw(query: TemplateStringsArray, ...values: unknown[]): Promise<unknown>;
      $transaction(queries: Promise<unknown>[]): Promise<unknown[]>;
    }`,
    };
    const lines = withProgram(source, files, (program: ProgramAdapter, sourceFile: SourceFile) => {
      const reported: number[] = [];
      const context: PerformanceRuleContext = {
        checker: program.getTypeChecker(),
        program,
        strictNullChecks: true,
        verbatimModuleSyntax: false,
        fireAndForgetNames: new Set(),
        isPackageType: () => false,
        isRepeated: () => false,
        report: (node: Node) =>
          reported.push(sourceFile.getLineAndCharacterOfPosition(node.getStart(sourceFile)).line + 1),
      };
      (function visit(node: Node): void {
        if (ts.isTaggedTemplateExpression(node)) checkPrismaRawTemplate(node, context);
        ts.forEachChild(node, visit);
      })(sourceFile);
      return reported;
    });
    assert.deepEqual(
      lines,
      source.split('\n').flatMap((line, index) => (line.endsWith('// repeat') ? [index + 1] : [])),
    );
  },
);

test('async callbacks report a lookup per item unless findUnique starts in the same tick, and untyped receivers are contextual', () => {
  const source = `import { PrismaClient } from '@prisma/client';
    declare function audit(id: number): Promise<void>;
    async function run(db: PrismaClient, ids: number[], untyped: any) {
      await Promise.all(ids.map(async (id) => db.user.findUnique({ where: { id } }))); // batched
      await Promise.all(ids.map(async (id) => { await audit(id); return db.user.findUnique({ where: { id } }); })); // report
      ids.forEach(async (id) => { await db.user.findFirst({ where: { id } }); }); // report
      await Promise.all(untyped.map(async (id: number) => { await audit(id); return db.user.findUnique({ where: { id } }); })); // untyped
      untyped.forEach(async (id: number) => { await db.user.findFirst({ where: { id } }); }); // untyped
    }`;
  const firstFiles = {
    'node_modules/@prisma/client/index.d.ts': `export interface UserDelegate {
      findUnique(options: object): Promise<{ id: number } | null>;
      findFirst(options: object): Promise<{ id: number } | null>;
    }
    export declare class PrismaClient { user: UserDelegate }`,
  };
  const lineOf = (marker: string) =>
    source.split('\n').flatMap((line, index) => (line.includes('// ' + marker) ? [index + 1] : []));
  const findings = lint(source, firstFiles).filter(({ ruleId }) => ruleId === 'prisma-query-in-loop');
  assert.deepEqual(
    findings.filter((finding: Finding) => !finding.contextualReason).map((finding: Finding) => finding.line),
    lineOf('report'),
  );
  assert.deepEqual(
    findings
      .filter((finding: Finding) => /untyped/.test(finding.contextualReason ?? ''))
      .map((finding: Finding) => finding.line),
    lineOf('untyped'),
  );
  assert.ok(!findings.some((finding: Finding) => lineOf('batched').includes(lineOfFinding(finding))));
});

test('a source-only tRPC input validated as an unbounded Zod array proves per-recipient Prisma writes', () => {
  const source = (procedureImport: string, schemaImport: string, beforeMap = '', saveResult = true) => `
    import type { PrismaClient } from '@prisma/client';
    import { procedure } from '${procedureImport}';
    import { schema } from '${schemaImport}';
    declare const prisma: PrismaClient;
    export const create = procedure.input(schema).output(schema).mutation(async ({ input }) => {
      const { recipients: rows } = input;
      ${beforeMap}
      await Promise.all(rows.map(async (recipient) => {
        const created = await prisma.user.create({ data: { email: recipient.email } });
        ${saveResult ? 'const fields = ' : ''}await prisma.user.createMany({ data: [{ recipientId: created.id }] });
        return { created${saveResult ? ', fields' : ''} };
      }));
    });`;
  const schema = (from: string, bound = '') => `import { z } from '${from}';
    export const schema = z.object({ recipients: z.array(z.object({ email: z.string() }))${bound} });`;
  const files = {
    ...legacyFiles,
    'procedure.ts': `import { initTRPC as factory } from '@trpc/server';
      const trpc = factory.meta<object>().context<object>().create({});
      export const procedure = trpc.procedure.use((context: any) => context.next());`,
    'plain-procedure.ts': `import { initTRPC } from '@trpc/server';
      const trpc = initTRPC.create();
      export const procedure = trpc.procedure;`,
    'limited-procedure.ts': `import { initTRPC } from '@trpc/server';
      const trpc = initTRPC.create();
      const middleware = trpc.middleware(async ({ getRawInput, next }) => {
        if ((await getRawInput()).recipients.length > 1) throw new Error('too many');
        return next();
      });
      export const procedure = trpc.procedure.use(middleware);`,
    'in-memory-procedure.ts': 'export declare const procedure: any;',
    'schema.ts': schema('zod'),
    'bounded.ts': schema('zod', '.max(3)'),
    'lookalike.ts': schema('./in-memory-validator.js'),
    'in-memory-validator.ts': 'export declare const z: any;',
  };
  const reports = (procedureImport: string, schemaImport: string, beforeMap = '', saveResult = true) =>
    lint(source(procedureImport, schemaImport, beforeMap, saveResult), files).filter(
      ({ ruleId }) => ruleId === 'prisma-query-in-loop',
    );

  const [write] = reports('./procedure.js', './schema.js');
  assert.ok(write);
  assert.equal(write.contextualReason, undefined);
  assert.doesNotMatch(write.message, /Use `createMany`/);
  assert.match(write.message, /later.*returned row/);
  for (const [procedureImport, schemaImport] of [
    ['./in-memory-procedure.js', './schema.js'],
    ['./procedure.js', './bounded.js'],
    ['./procedure.js', './lookalike.js'],
    ['./limited-procedure.js', './schema.js'],
  ]) {
    const [control] = reports(procedureImport, schemaImport);
    assert.ok(control?.contextualReason);
  }
  for (const beforeMap of [
    'if (rows.length > 3) throw new Error("too many");',
    'if (3 <= rows.length) return;',
    'trim(input);',
    'const view = rows; view.length = 0;',
    'const selected = rows; selected.splice(1);',
  ]) {
    const [control] = reports('./procedure.js', './schema.js', beforeMap);
    assert.ok(control?.contextualReason, beforeMap);
  }
  for (const [procedureImport, beforeMap, saveResult] of [
    ['./plain-procedure.js', '', true],
    ['./procedure.js', '', false],
    ['./procedure.js', 'if (rows.length < 1) return;', true],
  ] as const) {
    const [control] = reports(procedureImport, './schema.js', beforeMap, saveResult);
    assert.ok(control);
    assert.equal(control.contextualReason, undefined);
    assert.match(control.message, /later.*returned row/);
  }
});

const pageDelegateFiles = {
  'node_modules/@prisma/client/index.d.ts': `
    export interface UserDelegate {
      findMany(options?: object): Promise<{ id: number; createdAt: Date }[]>;
      upsert(options: object): Promise<{ id: number }>;
    }
    export declare class PrismaClient { user: UserDelegate }`,
};

function loopFindings(source: string) {
  return lint(source, pageDelegateFiles)
    .filter((finding) => finding.ruleId === 'prisma-query-in-loop')
    .map((finding) => [finding.line, !!finding.contextualReason]);
}

test('a loop that isolates each item failure stays visible with a review reason', () => {
  const isolated = `import { PrismaClient } from '@prisma/client';
    export async function sync(db: PrismaClient, profiles: { id: number }[]) {
      for (const profile of profiles) {
        try {
          await db.user.upsert({ where: { id: profile.id }, create: {}, update: {} });
        } catch (error) {
          console.error(error);
        }
      }
    }`;
  assert.deepEqual(loopFindings(isolated), [[5, true]]);
  const unguarded = isolated.replaceAll(/try \{|\} catch \(error\) \{\s*console.error\(error\);\s*\}/g, '');
  assert.deepEqual(loopFindings(unguarded), [[5, false]]);
});
