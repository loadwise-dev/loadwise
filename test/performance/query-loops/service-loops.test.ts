import assert from 'node:assert/strict';
import path from 'node:path';
import ts from 'typescript';
import { analyzeFile } from '../../../lib/performance/analyze.js';
import { tempProject } from '../../shared/temp-project.js';
import test from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import { lineOf } from '../../types/finding-fix.js';
import { relatedOf } from '../../types/finding-related.js';
import { requireEntry } from '../../types/schema-lookups.js';

const RULE_ID = 'service-query-in-loop';
const packages = {
  'node_modules/typeorm/index.d.ts': `export class Repository<T> {
      findOne(options: object): Promise<T | null>;
      save(entity: T): Promise<T>;
      create(entity: object): T;
      createQueryBuilder(): UpdateQueryBuilder;
    }
    export class UpdateQueryBuilder {
      update(): UpdateQueryBuilder;
      set(values: object): UpdateQueryBuilder;
      execute(): Promise<object>;
    }
    export class DataSource { transaction<T>(work: () => Promise<T>): Promise<T> }`,
  'node_modules/ioredis/index.d.ts': 'export default class Redis { del(key: string): Promise<number> }',
  'node_modules/bullmq/index.d.ts': 'export class Queue { add(name: string, data: object): Promise<object> }',
};
const services = `import { Repository, DataSource } from 'typeorm';
  import Redis from 'ioredis';
  import { Queue } from 'bullmq';
  export class ContentService {
    constructor(private items: Repository<{ id: string }>) {}
    async approve(id: string) {
      const item = await this.items.findOne({ where: { id } });
      await this.items.save(item!);
    }
  }
  export class PublishingService {
    constructor(private posts: Repository<{ id: string }>, private queue: Queue) {}
    async dispatch(id: string) {
      await this.posts.findOne({ where: { id } });
      await this.queue.add('publish', { id });
    }
    async stamp(id: string) {
      await this.posts.createQueryBuilder().update().set({ id }).execute();
    }
    async build(id: string) { return this.posts.create({ id }); }
    async tryPublish(id: string) {
      try { return id; } catch { await this.posts.save({ id }); }
    }
    async approveAll(ids: string[]) { await this.posts.findOne({ where: { ids } }); }
  }
  export class CacheService {
    constructor(private redis: Redis) {}
    async invalidate(key: string) { await this.redis.del(key); }
  }
  export class Importer {
    constructor(private db: DataSource, private posts: Repository<{ id: string }>) {}
    async importRow(id: string) { await this.db.transaction(async () => this.posts.save({ id })); }
  }`;

function findingsFor(source: string) {
  return lint(source, { ...packages, 'services.ts': services }).filter(
    (finding: Finding) => finding.ruleId === RULE_ID,
  );
}

function reportedLines(source: string) {
  return source.split('\n').flatMap((line, index) => (line.includes('// report') ? [index + 1] : []));
}

test('describes possible service operations without counting mutually exclusive or skipped branches as round trips', () => {
  const source = `import { Repository } from 'typeorm';
    declare const items: Repository<{ id: string }>, ids: string[];
    async function load(id: string) {
      if (id === 'cached') return;
      if (id.startsWith('draft:')) return await items.findOne({ where: { id } });
      return await items.save({ id });
    }
    async function run() {
      for (const id of ids) await load(id);
    }`;
  const findings = findingsFor(source);
  assert.equal(findings.length, 1);
  const [finding] = findings;
  assert.match(finding.message, /can run database calls/);
  assert.doesNotMatch(finding.message, /at least|up to|round trips/);
  assert.match(finding.message, /preserves branch conditions/);
  assert.match(finding.message, /Batch only the ids that would take each operation's branch/);
  assert.equal(finding.impact, undefined);
  assert.deepEqual(
    relatedOf(finding).map((location) => ('message' in location ? location.message : undefined)),
    [
      '`items.findOne` can run here when the loop calls `load()`.',
      '`items.save` can run here when the loop calls `load()`.',
    ],
  );
});

test('includes deeper operations alongside a direct read', () => {
  const source = `import { Repository } from 'typeorm';
    declare const items: Repository<{ id: string }>, ids: string[];
    async function store(id: string) { return items.save({ id }); }
    async function forward(id: string) { return store(id); }
    async function load(id: string) {
      await items.findOne({ where: { id } });
      return forward(id);
    }
    async function run() { for (const id of ids) await load(id); }`;
  const [finding] = findingsFor(source);
  assert.ok(finding);
  assert.match(finding.message, /items\.findOne/);
  assert.match(finding.message, /items\.save/);
  assert.match(finding.message, /listed operations may be incomplete/);
  assert.equal(relatedOf(finding).length, 2);
});

test('a Drizzle helper executing a predicate over a slice batch already makes one trip per batch', () => {
  const source = `import { inArray as includesAny, and, sql, Database, SQL } from 'drizzle-orm';
    declare const db: Database, ids: number[], scope: SQL;
    const batchSize = 1000;
    async function insertRecipients(filter: SQL) { await db.execute(sql\`INSERT INTO recipients SELECT id FROM users WHERE \${filter}\`); }
    async function ignoresFilter(filter: SQL) { await db.execute(sql\`SELECT 1\`); }
    async function projectsFilter(filter: SQL) { await db.execute(sql\`SELECT \${filter} FROM users\`); }
    declare function lookalike(...terms: unknown[]): SQL;
    async function run() {
      for (let offset = 0; offset < ids.length; offset += batchSize) {
        const batch = ids.slice(offset, offset + batchSize);
        await insertRecipients(and(scope, includesAny('id', batch)));
        await insertRecipients(and(scope, includesAny('id', [ids[offset]]))); // report
        await insertRecipients(lookalike(scope, includesAny('id', batch))); // report
        await ignoresFilter(includesAny('id', batch)); // report
        await projectsFilter(includesAny('id', batch)); // report
      }
    }`;
  const files = {
    'node_modules/drizzle-orm/index.d.ts': `export interface SQL { readonly text: string }
      export function inArray(column: string, ids: number[]): SQL;
      export function and(...terms: SQL[]): SQL;
      export function sql(strings: TemplateStringsArray, ...terms: SQL[]): SQL;
      export interface Database { execute(query: SQL): Promise<unknown> }`,
  };
  assert.deepEqual(
    lint(source, files)
      .filter(({ ruleId }) => ruleId === RULE_ID)
      .map(({ line }) => line),
    reportedLines(source),
  );
});

test('reports project calls in loops whose callee queries, one or two levels deep', () => {
  const source = `import { ContentService, PublishingService, CacheService } from './services.js';
    declare const ids: string[];
    class Scheduler {
      constructor(private content: ContentService, private publishing: PublishingService, private cache: CacheService) {}
      async approve(id: string) {
        await this.content.approve(id);
        return id;
      }

      async run() {
        for (const id of ids) await this.approve(id); // report
        await Promise.all(ids.map((id) => this.publishing.dispatch(id))); // report
        for (let index = 0; index < ids.length; index++) await this.cache.invalidate(ids[index]); // report
        ids.forEach(async (id) => { await this.publishing.stamp(id); }); // report
      }
    }`;
  const findings = findingsFor(source);
  assert.deepEqual(
    findings.map((finding: Finding) => finding.line),
    reportedLines(source),
  );
  const [approve, dispatch, invalidate, stamp] = findings;
  assert.match(
    approve.message,
    /^`this\.approve\(\)` can run database calls while processing an item \(items\.findOne, items\.save in services\.ts:7\)/,
  );
  assert.match(approve.message, /`In\(ids\)` read/);
  assert.deepEqual(
    relatedOf(approve).map((link) => [link.file.split('/').pop(), link.line]),
    [
      ['services.ts', 7],
      ['services.ts', 8],
    ],
  );
  assert.match(dispatch.message, /posts\.findOne, queue\.add/);
  assert.match(dispatch.message, /queue and database calls/);
  assert.doesNotMatch(dispatch.message, /Redis/);
  assert.match(dispatch.message, /`addBulk\(\)`/);
  assert.match(invalidate.message, /can run a Redis command while processing an item \(redis\.del/);
  // A query builder chain is one statement, not one per step.
  assert.match(stamp.message, /can run a database call while processing an item \(posts\.execute/);
});

test('skips bounded loops, batches, transactions, failure paths and calls without database work', () => {
  const source = `import { ContentService, PublishingService, Importer } from './services.js';
    declare const ids: string[];
    enum Channel { Sms = 'sms', Email = 'email' }
    const CHAINS = { fast: ['a', 'b'], slow: ['c'] } as const;
    function selectIds() { const chosen = ['x', 'y'].filter(Boolean); return chosen; }
    class Runner {
      constructor(private content: ContentService, private publishing: PublishingService, private importer: Importer) {}
      async local(id: string) { return id.length; }
      async walk(id: string): Promise<void> { for (const child of ids) await this.walk(child); }
      async run(tier: 'fast' | 'slow') {
        for (const id of ['a', 'b', 'c']) await this.content.approve(id);
        for (const id of CHAINS[tier]) await this.content.approve(id);
        for (const id of selectIds()) await this.content.approve(id);
        for (const channel of Object.values(Channel)) await this.content.approve(channel);
        for (const id of ids) await this.publishing.approveAll([id]);
        for (const id of ids) await this.publishing.build(id);
        for (const id of ids) await this.publishing.tryPublish(id);
        for (const id of ids) await this.local(id);
        for (const id of ids) { try { await this.local(id); } catch { await this.content.approve(id); } }
        for (let attempt = 0; attempt < 30; attempt++) await this.content.approve('poll');
        while (ids.length) await this.content.approve(ids.pop()!);
        await this.content.approve('once');
      }
    }`;
  assert.deepEqual(findingsFor(source), []);
});

const extraPackages = {
  ...packages,
  'node_modules/@prisma/client/index.d.ts': `export declare class PrismaClient {
      $executeRaw(query: TemplateStringsArray, ...values: unknown[]): Promise<number>;
    }`,
};
const extraServices = `import { Repository, DataSource } from 'typeorm';
  import { PrismaClient } from '@prisma/client';
  export class CacheLayer {
    async getOrFetch<T>(key: string, load: () => Promise<T>): Promise<T> { return load(); }
  }
  export class Reader {
    constructor(private items: Repository<{ id: string }>, private cache: CacheLayer, private db: DataSource,
      private prisma: PrismaClient) {}
    async lookup(id: string) { return this.items.findOne({ where: { id } }); }
    read(id: string) { return this.cache.getOrFetch(id, () => this.lookup(id)); }
    async approveWhere(filter: { in: string[] }) { await this.items.findOne({ where: { id: filter } }); }
    async importOne(id: string, warnings: string[]) {
      const row = await this.items.findOne({ where: { id } });
      if (!row) this.warn(id, warnings);
    }
    private warn(id: string, warnings: string[]) { warnings.push(id); }
    async importRow(id: string) {
      await this.items.findOne({ where: { id } });
      await this.db.transaction(async () => this.items.save({ id }));
    }
    async bump(id: string) { await this.prisma.$executeRaw\`UPDATE item SET hits = hits + 1 WHERE id = \${id}\`; }
    async longFlow(id: string) {
      const first = id.trim();
      const second = first.toLowerCase();
      const third = second.toUpperCase();
      const fourth = third.length;
      await this.items.findOne({ where: { id: String(fourth) } });
      await this.importRow(id);
    }
  }`;

function extraFindings(source: string) {
  return lint(source, { ...extraPackages, 'extra.ts': extraServices }).filter(
    (finding: Finding) => finding.ruleId === RULE_ID,
  );
}

test('skips memoised, cached, failure-only, small constructed and key-set calls', () => {
  const source = `import { Reader } from './extra.js';
    declare const ids: string[], first: string, second: string | undefined;
    declare const groups: { ids: string[] }[];
    const BASE = ['a', 'b'] as const;
    function picked() { return ['x', ...BASE.filter(Boolean)]; }
    class Runner {
      constructor(private reader: Reader) {}
      private async rollback(created: string[]) {
        for (const id of created) await this.reader.lookup(id);
      }
      async compose() {
        try { return await this.reader.lookup('new'); } catch (error) { await this.rollback(ids); throw error; }
      }
      async run() {
        for (const id of picked()) await this.reader.lookup(id);
        for (const id of ids.slice(0, 2)) await this.reader.lookup(id);
        const pair = [first, second].filter((id): id is string => !!id);
        const loaded = await Promise.all(pair.map(async (id) => id));
        for (const id of loaded) await this.reader.lookup(id);
        let fallback: object | null | undefined;
        for (const id of ids) fallback ??= await this.reader.lookup(id);
        const seen = new Map<string, object | null>();
        for (const id of ids) {
          let row = seen.get(id);
          if (!row) {
            row = await this.reader.lookup(id);
            seen.set(id, row);
          }
        }
        for (const id of ids) await this.reader.read(id);
        for (const group of groups) await this.reader.approveWhere({ in: group.ids });
        return fallback;
      }
    }`;
  assert.deepEqual(extraFindings(source), []);
});

test('reports known operations for output-list arguments, transaction callees and raw templates', () => {
  const source = `import { Reader } from './extra.js';
    declare const ids: string[];
    class Runner {
      constructor(private reader: Reader) {}
      async run() {
        const warnings: string[] = [];
        for (const id of ids) await this.reader.importOne(id, warnings); // report
        for (const id of ids) await this.reader.importRow(id); // report
        for (const id of ids) await this.reader.bump(id); // report
        for (const id of ids) await this.reader.longFlow(id); // report
      }
    }`;
  const findings = extraFindings(source);
  assert.deepEqual(
    findings.map((finding: Finding) => finding.line),
    reportedLines(source),
  );
  const [, importRow, bump, longFlow] = findings;
  assert.match(
    importRow.message,
    /can run database calls while processing an item \(items\.findOne, db\.transaction, items\.save/,
  );
  assert.match(bump.message, /can run a database call while processing an item \(prisma\.\$executeRaw/);
  assert.match(
    longFlow.message,
    /can run database calls while processing an item \(items\.findOne, db\.transaction, items\.save/,
  );
  assert.doesNotMatch(longFlow.message, /at least|up to|round trips/);
});

test('words Promise.all fan-out as concurrent and gives per-item transaction steps an ordering or lease context', () => {
  const ledger = `import { DataSource, EntityManager } from 'typeorm';
    export class Ledger {
      constructor(private db: DataSource) {}
      async settle(id: string, manager: EntityManager) {
        await this.db.transaction(async () => manager.findOne({ where: { id } }));
      }
    }`;
  const files = {
    'node_modules/typeorm/index.d.ts': `export class EntityManager { findOne(options: object): Promise<object | null> }
      export class DataSource { transaction<T>(work: (manager: EntityManager) => Promise<T>): Promise<T> }`,
    'ledger.ts': ledger,
  };
  const source = `import { DataSource, EntityManager } from 'typeorm';
    import { Ledger } from './ledger.js';
    declare const db: DataSource, shared: EntityManager;
    declare class AbortSignal { readonly aborted: boolean }
    declare const ids: string[];
    class Payments {
      constructor(private ledger: Ledger) {}
      async run(lease: AbortSignal) {
        await db.transaction(async (manager) => {
          for (const id of [...ids].sort()) await this.ledger.settle(id, manager); // sorted
          for (const id of ids) await this.ledger.settle(id, manager); // default
        });
        for (const id of ids) {
          if (lease.aborted) break;
          await this.ledger.settle(id, shared); // lease
        }
        await db.transaction(async (manager) => {
          await Promise.all(ids.map((id) => this.ledger.settle(id, manager))); // concurrent
        });
      }
    }`;
  const findings = lint(source, files).filter((finding: Finding) => finding.ruleId === RULE_ID);
  const lines = source.split('\n');
  const byMarker = new Map<string, Finding>(
    findings.map((finding: Finding) => {
      const marker = /\/\/ (\S+)$/.exec(lines[lineOf(finding) - 1] ?? '');
      assert.ok(marker);
      return [marker[1] ?? '', finding];
    }),
  );
  assert.match(requireEntry(byMarker, 'sorted').contextualReason ?? '', /sorted just before it/);
  assert.equal(requireEntry(byMarker, 'default').contextualReason, undefined);
  assert.match(requireEntry(byMarker, 'lease').contextualReason ?? '', /lease is lost/);
  assert.equal(requireEntry(byMarker, 'concurrent').contextualReason, undefined);
  assert.match(requireEntry(byMarker, 'concurrent').message, /`Promise\.all` can overlap and increase concurrent load/);
  assert.match(requireEntry(byMarker, 'default').message, /the loop can repeat this work/);
});

test('only the original injected element qualifies for the service loop exemption', () => {
  const source = `import { ContentService } from './services.js';
    class Registry {
      constructor(private readonly stores: ContentService[] | undefined, private content: ContentService) {}
      async flush(id: string, incoming: ContentService[]) {
        for (const store of this.stores ?? []) await store.approve(id);
        for (const store of this.stores || []) await store.approve(id);
        for (const store of this.stores ?? incoming) await store.approve(id); // report
        for (const store of this.stores || [...incoming]) await store.approve(id); // report
        for (const store of this.stores ?? []) {
          if (id) {
            const store = this.content;
            await store.approve(id); // report
          }
        }
        for (let store of this.stores ?? []) {
          store = this.content;
          await store.approve(id); // report
        }
        this.stores?.forEach(store => store.approve(id));
        (this.stores ?? []).forEach(store => {
          store = this.content;
          store.approve(id); // report
        });
        (this.stores ?? []).reduce((selected, store) => {
          selected.approve(id); // report
          store.approve(id);
          return store;
        }, this.content);
        (this.stores ?? []).reduceRight((selected, store) => {
          selected.approve(id); // report
          store.approve(id);
          return selected;
        }, this.content);
      }
    }`;
  assert.deepEqual(
    findingsFor(source).map(({ line }) => line),
    reportedLines(source),
  );
});

test('reducers over records supplied by a dependency still report per-record queries', () => {
  const source = `import { ContentService } from './services.js';
    class Worker {
      constructor(private readonly feed: { records: ContentService[] }, private records: ContentService[],
        private readonly jobs: { service: ContentService }[]) {}
      run(id: string) {
        this.feed.records.reduce((count, record) => {
          record.approve(id); // report
          return count + 1;
        }, 0);
        this.feed.records.reduceRight((count, record) => {
          record.approve(id); // report
          return count + 1;
        }, 0);
        this.records.reduce((count, record) => {
          record.approve(id); // report
          return count + 1;
        }, 0);
        this.jobs.reduce((count, job) => {
          job.service.approve(id); // report
          return count + 1;
        }, 0);
      }
    }`;
  assert.deepEqual(
    findingsFor(source).map(({ line }) => line),
    reportedLines(source),
  );
});

test('skips calls on the injected stores a service walks and keeps wording accurate for ordered loops', () => {
  const source = `import { ContentService } from './services.js';
    declare const ids: string[];
    class Registry {
      constructor(private content: ContentService, private readonly stores: ContentService[]) {}
      private readonly pending: ContentService[] = [];
      async flush(id: string) {
        for (const store of this.stores ?? []) await store.approve(id);
        for (const store of this.pending) await store.approve(id); // report
        for (const item of ids) await this.content.approve(item); // report
      }
    }`;
  const findings = findingsFor(source);
  assert.deepEqual(
    findings.map((finding: Finding) => finding.line),
    reportedLines(source),
  );
  assert.doesNotMatch(findings[1].message, /grows with the list/);
  assert.match(findings[1].message, /the loop can repeat this work/);
  assert.match(
    findings[1].message,
    /only if it preserves branch conditions, per-item validation, input order, failure handling and transaction scope/,
  );
});
test('cold generated Prisma clients prove per-item repository reads through direct and immutable delegate bindings', (context) => {
  const source = [
    "import { PrismaClient } from './prisma-client.js';",
    "import { PrismaClient as FakeClient } from './unrelated.js';",
    'class Repository {',
    '  constructor(private client: PrismaClient, private fakeClient: FakeClient) {}',
    '  async findDirect(id: number) { return this.client.user.findUnique({ where: { id } }); }',
    '  async findAliased(id: number) {',
    '    const client = this.client;',
    '    const delegate = client.user;',
    '    return delegate.findFirst({ where: { id } });',
    '  }',
    '  async findUnknown(id: number) { return this.client.unknown.findFirst({ where: { id } }); }',
    '  async findFake(id: number) { return this.fakeClient.user.findUnique({ where: { id } }); }',
    '  async prepare(id: number) { this.client.user.findUnique({ where: { id } }); }',
    '  async findAll(ids: number[]) { return this.client.user.findMany({ where: { id: { in: ids } } }); }',
    '  async run(ids: number[]) {',
    '    const rows = await this.findAll(ids);',
    '    const cached = new Map(rows.map((row: { id: number }) => [row.id, row]));',
    '    for (const id of ids) {',
    '      await this.findDirect(id);',
    '      await this.findAliased(id);',
    '      await this.findUnknown(id);',
    '      await this.findFake(id);',
    '      await this.prepare(id);',
    '      cached.get(id);',
    '    }',
    '  }',
    '}',
  ].join('\n');
  const root = tempProject(context, {
    'package.json': '{}',
    'schema.prisma': 'model User {\n  id Int @id\n}\n',
    'prisma-client.ts': "export * from './generated/prisma/client.js';",
    'unrelated.ts': "export * from './fake-library.js';",
    'main.ts': source,
  });
  const file = path.join(root, 'main.ts');
  const program = ts.createProgram([file], {
    target: ts.ScriptTarget.ES2022,
    module: ts.ModuleKind.NodeNext,
    types: [],
  });
  const parsed = program.getSourceFile(file);
  assert.ok(parsed);
  const findings = analyzeFile(program, parsed).filter(({ ruleId }) => ruleId === RULE_ID);
  assert.deepEqual(
    findings.map(({ line, column, contextualReason }) => [line, column, contextualReason]),
    [
      [19, 18, undefined],
      [20, 18, undefined],
    ],
  );
  assert.match(findings[0].message, /user\.findUnique/);
  assert.match(findings[1].message, /delegate\.findFirst/);
});

test('cold Prisma client provenance rejects non-generated forwarders and sibling-package schemas', (context) => {
  const root = tempProject(context, {
    'package.json': '{}',
    'pnpm-workspace.yaml': 'packages:\n  - packages/*\n',
    'packages/db/package.json': '{}',
    'packages/db/schema.prisma': 'model Account {\n  id Int @id\n}\n',
    'packages/db/prisma-client.ts': "export * from './generated/prisma/client.js';",
    'packages/fake/package.json': '{}',
    'packages/fake/prisma-client.ts': "export * from './generated/prisma/client.js';",
    'packages/fake/generated/prisma/client.ts': 'export type PrismaClient = ReturnType<typeof JSON.parse>;',
    'packages/app/package.json': '{}',
    'packages/app/schema.prisma': 'model User {\n  id Int @id\n}\n',
    'packages/app/main.ts': [
      "import { PrismaClient } from '../db/prisma-client.js';",
      "import { PrismaClient as NonGeneratedClient } from '../fake/prisma-client.js';",
      'class Repository {',
      '  constructor(private db: PrismaClient, private fake: NonGeneratedClient) {}',
      '  async findAccount(id: number) { return this.db.account.findUnique({ where: { id } }); }',
      '  async findSiblingUser(id: number) { return this.db.user.findUnique({ where: { id } }); }',
      '  async findNonGenerated(id: number) { return this.fake.user.findUnique({ where: { id } }); }',
      '  async run(ids: number[]) {',
      '    for (const id of ids) {',
      '      await this.findAccount(id);',
      '      await this.findSiblingUser(id);',
      '      await this.findNonGenerated(id);',
      '    }',
      '  }',
      '}',
    ].join('\n'),
  });
  const file = path.join(root, 'packages/app/main.ts');
  const program = ts.createProgram([file], {
    target: ts.ScriptTarget.ES2022,
    module: ts.ModuleKind.NodeNext,
    types: [],
  });
  const parsed = program.getSourceFile(file);
  assert.ok(parsed);
  const findings = analyzeFile(program, parsed).filter(({ ruleId }) => ruleId === RULE_ID);
  assert.deepEqual(
    findings.map(({ line, column }) => [line, column]),
    [[10, 18]],
  );
  assert.match(findings[0].message, /account\.findUnique/);
});

test('a not-found validation loop after a batched read that throws on the first miss is not per item', () => {
  const source = `import { Repository } from 'typeorm';
    declare const ids: string[];
    declare const blockedStatus: string;
    class NotFoundException extends Error {}
    class ItemService {
      constructor(private itemRepository: Repository<{ id: string }>) {}
      async validate(ids: string[]) {
        const items = await this.itemRepository.find({ where: { ids } });
        const byId = new Map(items.map((item) => [item.id, item]));
        for (const id of ids) {
          if (!byId.has(id)) {
            await this.findItemOrThrow(id);
          }
        }
      }
      async validateAndRepair(ids: string[]) {
        const items = await this.itemRepository.find({ where: { ids } });
        const byId = new Map(items.map((item) => [item.id, item]));
        for (const id of ids) {
          if (!byId.has(id)) {
            await this.findItemOrNull(id); // report
          }
        }
      }
      async singleRowLookup(ids: string[]) {
        const found = await this.itemRepository.findOne({ where: { ids } });
        const byId = new Map([[found!.id, found]]);
        for (const id of ids) {
          if (!byId.has(id)) {
            await this.findItemOrThrow(id); // report
          }
        }
      }
      async optionalThrow(ids: string[]) {
        const items = await this.itemRepository.find({ where: { ids } });
        const byId = new Map(items.map((item) => [item.id, item]));
        for (const id of ids) {
          if (!byId.has(id)) {
            await this.findItemThrowingWhenStrict(id, false); // report
          }
        }
      }
      async propertyComparison(ids: string[]) {
        const items = await this.itemRepository.find({ where: { ids } });
        const byId = new Map(items.map((item) => [item.id, item]));
        for (const id of ids) {
          if (!byId.has(id)) {
            await this.findItemBlocked(id); // report
          }
        }
      }
      async caughtMiss(ids: string[]) {
        const items = await this.itemRepository.find({ where: { ids } });
        const byId = new Map(items.map((item) => [item.id, item]));
        for (const id of ids) {
          if (!byId.has(id)) {
            try {
              await this.findItemOrThrow(id); // report
            } catch {}
          }
        }
      }
      async negatedComparison(ids: string[]) {
        const items = await this.itemRepository.find({ where: { ids } });
        const byId = new Map(items.map((item) => [item.id, item]));
        for (const id of ids) {
          if (!byId.has(id)) {
            await this.findItemThrowingOnFound(id); // report
          }
        }
      }
      async concurrentMiss(ids: string[]) {
        const items = await this.itemRepository.find({ where: { ids } });
        const byId = new Map(items.map((item) => [item.id, item]));
        await Promise.all(
          ids.map(async (id) => {
            if (!byId.has(id)) {
              await this.findItemOrThrow(id); // report
            }
          }),
        );
      }
      async unguarded(ids: string[]) {
        for (const id of ids) {
          await this.findItemOrThrow(id); // report
        }
      }
      private async findItemOrThrow(id: string) {
        const item = await this.itemRepository.findOne({ where: { id } });
        if (!item) throw new NotFoundException();
        return item;
      }
      private async findItemThrowingWhenStrict(id: string, strict: boolean) {
        const item = await this.itemRepository.findOne({ where: { id } });
        if (strict) {
          if (!item) throw new NotFoundException();
        }
        return item;
      }
      private async findItemBlocked(id: string) {
        const item = await this.itemRepository.findOne({ where: { id } });
        if (item?.status === blockedStatus) throw new NotFoundException();
        return item;
      }
      private async findItemThrowingOnFound(id: string) {
        const item = await this.itemRepository.findOne({ where: { id } });
        if (!(item === null)) throw new NotFoundException();
        return item;
      }
      private async findItemOrNull(id: string) {
        const item = await this.itemRepository.findOne({ where: { id } });
        if (!item) return null;
        return item;
      }
    }`;
  assert.deepEqual(
    lint(source, packages)
      .filter(({ ruleId }) => ruleId === RULE_ID)
      .map(({ line }) => line),
    reportedLines(source),
  );
});

test('a throw-on-miss helper that throws through a never-returning call after another awaited call is not per item', () => {
  const source = `import { Repository } from 'typeorm';
    class NotFoundException extends Error {}
    declare function throwNotFound(text: string): never;
    declare function noteMissing(text: string): void;
    class YearService {
      constructor(private repo: Repository<{ id: string }>, private schools: Repository<{ id: string }>) {}
      async validate(ids: string[]) {
        const years = await this.repo.find({ where: { id: ids } });
        const byId = new Map(years.map((year) => [year.id, year] as const));
        for (const id of ids) {
          if (!byId.has(id)) {
            await this.findYearOrThrow(id);
          }
        }
      }
      async neverCallsBeforeNormalExit(ids: string[]) {
        for (const id of ids) {
          const year = await this.repo.findOne({ where: { id } });
          if (!year) {
            throwNotFound('missing');
          }
          await this.ensureCopy(year); // report
        }
      }
      async plainLoopOverCatalogs(years: { id: string }[]) {
        for (const year of years) {
          await this.ensureCopy(year); // report
        }
      }
      private async ensureCopy(year: { id: string }) {
        await this.schools.findOne({ where: { id: year.id } });
      }
      async validateQuietly(ids: string[]) {
        const years = await this.repo.find({ where: { id: ids } });
        const byId = new Map(years.map((year) => [year.id, year] as const));
        for (const id of ids) {
          if (!byId.has(id)) {
            await this.findYearVoidHelper(id); // report
          }
        }
      }
      private async findYearOrThrow(id: string) {
        await this.schools.findOne({ where: { id } });
        const year = await this.repo.findOne({ where: { id } });
        if (!year) {
          throwNotFound('missing');
        }
        return year;
      }
      private async findYearVoidHelper(id: string) {
        await this.schools.findOne({ where: { id } });
        const year = await this.repo.findOne({ where: { id } });
        if (!year) {
          noteMissing('missing');
        }
        return year;
      }
    }`;
  assert.deepEqual(
    lint(source, packages)
      .filter(({ ruleId }) => ruleId === RULE_ID)
      .map(({ line }) => line),
    reportedLines(source),
  );
});

test('advises a batch read for a read-only loop, a bulk write for a write-only loop, and a neutral batch otherwise', () => {
  const files = {
    ...packages,
    'services.ts': `import { Repository } from 'typeorm';
      export class OrderService {
        constructor(private orders: Repository<{ id: string }>) {}
        async getOrder(id: string) { return this.orders.findOne({ where: { id } }); }
        async saveOrder(id: string) { await this.orders.save({ id }); }
        async stampOrder(id: string) { await this.orders.createQueryBuilder().update().set({ id }).execute(); }
      }`,
  };
  const source = `import { OrderService } from './services.js';
    declare const ids: string[], service: OrderService;
    async function run() {
      for (const id of ids) await service.getOrder(id);
      for (const id of ids) await service.saveOrder(id);
      for (const id of ids) await service.stampOrder(id);
    }`;
  const [reads, writes, unclear] = lint(source, files).filter(({ ruleId }) => ruleId === RULE_ID);
  assert.match(reads.message, /\(one `In\(ids\)` read\) and call it once/);
  assert.match(writes.message, /\(one bulk write over `In\(ids\)`\) and call it once/);
  assert.match(unclear.message, /\(one batched query\) and call it once/);
});

test('reports loop-exiting catches while retaining context for handlers that continue with the next item', () => {
  const source = `import type { ContentService } from './services.js';
    declare const ids: string[], service: ContentService;
    async function run() {
      for (const id of ids) { try { await service.approve(id); } catch { return; } } // firm
      for (const id of ids) { try { await service.approve(id); } catch { break; } } // firm
      outer: for (const id of ids) { try { await service.approve(id); } catch { break outer; } } // firm
      for (const id of ids) { try { await service.approve(id); } catch { continue; } } // isolated
      next: for (const id of ids) { try { await service.approve(id); } catch { continue next; } } // isolated
      for (const id of ids) { try { await service.approve(id); } catch { switch (id) { default: break; } } } // isolated
      for (const id of ids) { local: { try { await service.approve(id); } catch { break local; } } } // isolated
      for (const id of ids) { try { await service.approve(id); } catch { (() => { return; })(); } } // isolated
      main: for (const outerId of ids) {
        for (const id of ids) { try { await service.approve(id); } catch { continue main; } } // firm
      }
      for (const id of ids) { try { await service.approve(id); } catch { if (id) return; } } // isolated
      for (const id of ids) { try { await service.approve(id); } catch { if (id) throw id; } } // isolated
      for (const id of ids) { try { await service.approve(id); } catch { if (false) return; } } // isolated
      for (const id of ids) { try { try { await service.approve(id); } catch { throw id; return; } } catch {} } // isolated
      for (const id of ids) { try { await service.approve(id); } catch { if (id) return; else break; } } // firm
      for (const id of ids) { try { await service.approve(id); } catch { return; } finally { continue; } } // isolated
      for (const id of ids) { try { await service.approve(id); } catch { break; } finally { if (id) continue; } } // isolated
      for (const id of ids) { try { await service.approve(id); } catch { continue; } finally { break; } } // firm
      for (const id of ids) { try { await service.approve(id); } catch { try { return; } finally { continue; } } } // isolated
      await Promise.all(ids.map(async (id) => { try { await service.approve(id); } catch { return; } })); // isolated
    }`;
  const findings = findingsFor(source);
  const marker = (line: number) => source.split('\n')[line - 1].split('// ')[1];
  assert.deepEqual(
    findings.map((finding) => [marker(lineOf(finding)), Boolean(finding.contextualReason)]),
    [
      ['firm', false],
      ['firm', false],
      ['firm', false],
      ['isolated', true],
      ['isolated', true],
      ['isolated', true],
      ['isolated', true],
      ['isolated', true],
      ['firm', false],
      ['isolated', true],
      ['isolated', true],
      ['isolated', true],
      ['isolated', true],
      ['firm', false],
      ['isolated', true],
      ['isolated', true],
      ['firm', false],
      ['isolated', true],
      ['isolated', true],
    ],
  );
});

test('Medusa list lookups stay contextual when the injected service or its method is replaced', () => {
  const source = `import { ModulesSdkTypes, InferEntityType } from '@medusajs/framework/types';
    import { ModulesSdkUtils, InjectTransactionManager } from '@medusajs/framework/utils';
    import { Line } from './models';
    class Store extends ModulesSdkUtils.MedusaService({ Line }) {
      protected lines: ModulesSdkTypes.IMedusaInternalService<InferEntityType<typeof Line>>;
      constructor({lines}: Dependencies) { super(); this.lines = lines; }
      @InjectTransactionManager()
      async update(ids: string[]) {
        for (const id of ids) await this.lines.list({ id });
      }
    }`;
  const check = (input: string) => {
    const findings = lint(input, { 'models.ts': 'export const Line = {};' }).filter(({ ruleId }) => ruleId === RULE_ID);
    assert.equal(findings.length, 1, input);
    return Boolean(findings[0].contextualReason);
  };
  assert.equal(check(source), false);
  const variants = [
    source.replace('super();', 'super(); lines = memory;'),
    source.replace('{lines}:', '{memory: lines}:'),
    source.replace('super();', 'super(); lines.list = memory.list;'),
    source.replace('super();', "super(); lines['list'] = memory.list;"),
    source.replace('for (const id', "this['lines'] = memory; for (const id"),
    source.replace('for (const id', "const reader = this['lines']; reader.list = memory.list; for (const id"),
    source.replace('for (const id', "this.lines['list'] = memory.list; for (const id"),
    source.replace('for (const id', 'const reader = this.lines; reader.list = memory.list; for (const id'),
  ];
  for (const variant of variants) assert.equal(check(variant), true, variant);
  const renamed = source.replace('{lines}:', '{lines: reader}:').replace('this.lines = lines;', 'this.lines = reader;');
  assert.equal(check(renamed), false);
  assert.equal(check(source.replace('this.lines = lines;', "this['lines'] = lines;")), false);
});

test('Payload source lookups require adapter reads on both draft and live paths', (context) => {
  const client = `type Drafts = (args: object) => Promise<{ docs: object[] }>;
  type Read = (args: object) => Promise<object>;
  interface BaseDatabaseAdapter {
    queryDrafts: Drafts;
    findOne: Read;
  }
  declare const db: BaseDatabaseAdapter;
  type Args = {id: string; data?: object; draft?: boolean};
  async function operation(args: Args) {
    let doc: object;
    if (args.draft) {
      const {docs} = await db.queryDrafts(args);
      doc = docs[0];
    } else {
      doc = await db.findOne(args);
    }
    return doc;
  }
  function local(args: Args) {
    const request = {...args};
    return operation(request);
  }
  export class BasePayload {
    findByID = async (args: Args) => {return local(args)};
  }`;
  const guarded =
    `import { executeAccess } from './access.js';\n` +
    client.replace(
      'let doc:',
      'const allowed = !args.draft ? await executeAccess(args) : true; if (allowed === false) { return null!; } let doc:',
    );
  const root = tempProject(context, {
    ...packages,
    'packages/payload/package.json': '{"name":"payload"}',
    'packages/payload/client.ts': client,
    'packages/payload/access.ts': 'export const executeAccess = async (args: {id:string}) => !!args.id;',
    'packages/payload/guarded.ts': guarded,
    'packages/payload/early.ts': guarded.replace('allowed === false', 'args.draft === false'),
    'packages/payload/alternate.ts': guarded.replace('return null!', 'return args.data'),
    'packages/payload/foreign.ts': guarded.replace('./access.js', '../../access.js'),
    'access.ts': 'export const executeAccess = async (args: {id:string}) => !!args.id;',
    'packages/payload/cached.ts': client.replace('const request =', 'if (args.id) return {}; const request ='),
    'packages/payload/preloaded.ts': client.replace('let doc:', 'if (args.id) return {}; let doc:'),
    'packages/payload/iterator.ts': client.replace('function operation', 'function* operation'),
    'packages/payload/lazy.ts': client.replace('function local', 'function* local'),
    'packages/payload/partial.ts': client.replace('doc = await db.findOne(args);', 'doc = args.data ?? {};'),
    'src/main.ts': `import type {BasePayload} from '../packages/payload/client.js';
    import type {BasePayload as PartialClient} from '../packages/payload/partial.js';
    async function work(ids: string[], client: BasePayload, partial: PartialClient, options: object, cached: import('../packages/payload/cached.js').BasePayload) {
      for (const id of ids) await client.findByID({id});
      for (const id of ids) await client.findByID({id, data:{id}});
      for (const id of ids) await client.findByID({id, ...options});
      for (const id of ids) await partial.findByID({id});
      for (const id of ids) await cached.findByID({id});
      const preloaded = client as import('../packages/payload/preloaded.js').BasePayload;
      for (const id of ids) await preloaded.findByID({id});
      const iterator = client as import('../packages/payload/iterator.js').BasePayload;
      for (const id of ids) await iterator.findByID({id});
      const lazy = client as import('../packages/payload/lazy.js').BasePayload;
      for (const id of ids) await lazy.findByID({id});
      const guarded = client as import('../packages/payload/guarded.js').BasePayload;
      for (const id of ids) await guarded.findByID({id});
      for (const id of ids) await guarded.findByID({id, data:{id}});
      const early = client as import('../packages/payload/early.js').BasePayload;
      for (const id of ids) await early.findByID({id});
      const alternate = client as import('../packages/payload/alternate.js').BasePayload;
      for (const id of ids) await alternate.findByID({id});
      const foreign = client as import('../packages/payload/foreign.js').BasePayload;
      for (const id of ids) await foreign.findByID({id});
    }`,
  });
  const file = path.join(root, 'src/main.ts');
  const program = ts.createProgram([file], {
    target: ts.ScriptTarget.ES2022,
    module: ts.ModuleKind.NodeNext,
    types: [],
  });
  const parsed = program.getSourceFile(file);
  assert.ok(parsed);
  const findings = analyzeFile(program, parsed).filter((f) => f.ruleId === RULE_ID);
  assert.deepEqual(
    findings.map((f) => [f.line, Boolean(f.contextualReason)]),
    [
      [4, false],
      [5, true],
      [6, true],
      [7, true],
      [8, true],
      [10, true],
      [12, true],
      [14, true],
      [16, false],
      [17, true],
      [19, true],
      [21, true],
      [23, true],
    ],
  );
});

test('a direct deep Local API lookup needs Payload ownership and no preloaded row', (context) => {
  const lookup = `import type { Repository } from 'typeorm';
    function runLookup(repository: Repository<{ id: string }>, id: string) {
      return repository.findOne({ where: { id } });
    }
    function findByIDLocal(repository: Repository<{ id: string }>, id: string) {
      return runLookup(repository, id);
    }
    export class BasePayload {
      constructor(private repository: Repository<{ id: string }>) {}
      findByID = async ({ id, data }: { id: string; data?: object }) => data ?? findByIDLocal(this.repository, id);
    }`;
  const source = `import type { BasePayload as Source } from '../packages/payload/client.js';
    import type { BasePayload as Unrelated } from '../packages/unrelated/client.js';
    import type { BasePayload as InMemory } from '../packages/payload/memory.js';
    import type { BasePayload as Installed } from 'payload';
    async function read(ids: string[], source: Source, unrelated: Unrelated, memory: InMemory, installed: Installed) {
      for (const id of ids) await source.findByID({ id });
      for (const id of ids) await unrelated.findByID({ id });
      for (const id of ids) await memory.findByID({ id });
      for (const id of ids.slice(0, 2)) await source.findByID({ id });
      for (const id of ids) await source.findByID({ id, data: { id } });
      for (const id of ids) await installed.findByID({ id });
      for (const id of ids) await source.findByID({ id, data: undefined });
      for (const id of ids) await source.findByID({ id, __proto__: { data: { id } } });
      async function withShadowedUndefined(undefined: object) {
        for (const id of ids) await source.findByID({ id, data: undefined });
      }
    }`;
  const root = tempProject(context, {
    ...packages,
    'packages/payload/package.json': '{ "name": "payload" }',
    'packages/payload/client.ts': lookup,
    'packages/payload/memory.ts': `export class BasePayload {
      private rows = new Map<string, object>();
      findByID = async ({ id }: { id: string }) => this.rows.get(id);
    }`,
    'packages/unrelated/package.json': '{ "name": "unrelated" }',
    'packages/unrelated/client.ts': lookup,
    'node_modules/payload/package.json': '{ "name": "payload", "types": "index.d.ts" }',
    'node_modules/payload/index.d.ts': `export declare class BasePayload {
      findByID(args: { id: string }): Promise<object | null>;
    }`,
    'src/main.ts': source,
  });
  const file = path.join(root, 'src/main.ts');
  const program = ts.createProgram([file], {
    target: ts.ScriptTarget.ES2022,
    module: ts.ModuleKind.NodeNext,
    types: [],
  });
  const parsed = program.getSourceFile(file);
  assert.ok(parsed);
  const findings = analyzeFile(program, parsed).filter(({ ruleId }) => [RULE_ID, 'orm-query-in-loop'].includes(ruleId));
  assert.deepEqual(
    findings.map(({ line, ruleId, contextualReason }) => [line, ruleId, Boolean(contextualReason)]),
    [
      [6, RULE_ID, false],
      [7, RULE_ID, true],
      [10, RULE_ID, true],
      [11, 'orm-query-in-loop', false],
      [12, RULE_ID, false],
      [13, RULE_ID, true],
      [15, RULE_ID, true],
    ],
  );
  assert.match(findings[0].message, /repository\.findOne/);
  assert.match(findings[1].contextualReason ?? '', /deeper than the callee/);
});

test('versioned predefined migrations keep per-item queries visible with operator context', (context) => {
  const migration = 'predefinedMigrations/v2-v3/resave.ts';
  const runtime = 'runtime/v2-v3/resave.ts';
  const unversioned = 'predefinedMigrations/runtime/resave.ts';
  const source = `import type { ContentService } from '../../services.js';
    export async function resave(ids: string[], service: ContentService) {
      for (const id of ids) {
        try { await service.approve(id); } catch (error) { throw error; }
      }
    }`;
  const fixture = {
    ...packages,
    'services.ts': services,
    [migration]: source,
    [runtime]: source,
    [unversioned]: source,
  };
  for (const isolate of [true, false]) {
    const root = tempProject(context, fixture, { isolate });
    const cwd = process.cwd();
    const files = [migration, runtime, unversioned].map((file) => path.join(root, file));
    const program = ts.createProgram(files, { module: ts.ModuleKind.NodeNext, types: [] });
    const reasons = () =>
      files.map((file) => {
        const parsed = program.getSourceFile(file);
        assert.ok(parsed);
        const findings = analyzeFile(program, parsed).filter(({ ruleId }) => ruleId === RULE_ID);
        assert.equal(findings.length, 1);
        return findings[0].contextualReason;
      });
    if (!isolate) assert.deepEqual(reasons(), [undefined, undefined, undefined]);
    process.chdir(root);
    try {
      const [migrationReason, runtimeReason, unversionedReason] = reasons();
      assert.match(migrationReason ?? '', /in operator tooling/);
      assert.equal(runtimeReason, undefined);
      assert.equal(unversionedReason, undefined);
    } finally {
      process.chdir(cwd);
    }
  }
});
