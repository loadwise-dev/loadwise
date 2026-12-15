import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import childProcess, { execFileSync } from 'node:child_process';
import { syncBuiltinESMExports } from 'node:module';
import { before, describe, test, type TestContext } from 'node:test';
import ts from 'typescript';
import { tempDirectory } from '../shared/temp-project.js';
import { withProgram } from './helpers.js';
import { mongoose } from './fixtures/schema/orm-stubs.js';
import { initializerOf } from '../types/schema-lookups.js';
import type { FileMap } from '../types/project-files.js';
import type { Finding, ProgramAdapter } from '../../lib/shared/types.js';
import type { MigrationDialect } from '../../lib/performance/types/migration-operations.js';
import { compareOpenApi } from '../../lib/performance/contracts/openapi.js';
import { compareGraphql } from '../../lib/performance/contracts/graphql.js';
import { compareProtobuf } from '../../lib/performance/contracts/protobuf.js';
import { checkContracts } from '../../lib/performance/contracts/cli.js';
import { MAX_HELPER_WORK, extractCodeFile } from '../../lib/performance/migrations/extract-code.js';
import { extractSqlText, prepareDialect } from '../../lib/performance/migrations/extract-sql.js';
import { annotateUnit } from '../../lib/performance/migrations/operations.js';
import { checkMysqlUnit } from '../../lib/performance/migrations/rules-mysql.js';
import { checkPostgresUnit } from '../../lib/performance/migrations/rules-postgres.js';
import { checkSqliteUnit } from '../../lib/performance/migrations/rules-sqlite.js';
import { collectPaths, discoverMigrations } from '../../lib/performance/migrations/discover.js';
import { unknownReviewDirectives } from '../../lib/performance/migrations/enforce.js';
import { MIGRATION_RULES } from '../../lib/performance/migrations/operations.js';
import { migrationEvents } from '../../lib/performance/schema/project-indexes-events.js';
import { migrationDeclarations, migrationIndexes } from '../../lib/performance/schema/project-indexes.js';
import { mongooseTableOf } from '../../lib/performance/schema/mongoose-schema.js';
import { coverage } from '../../lib/performance/schema/model.js';
import { schemaDelegates } from '../../lib/performance/schema/prisma-owners.js';

const ruleIds = (findings: readonly Pick<Finding, 'ruleId'>[]) => findings.map((finding) => finding.ruleId);

function write(root: string, name: string, text: string) {
  fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
  fs.writeFileSync(path.join(root, name), text);
}

function git(root: string, ...args: string[]) {
  execFileSync('git', ['-c', 'user.name=t', '-c', 'user.email=t@example.com', ...args], { cwd: root, stdio: 'ignore' });
}

// A repository whose commit holds `before`, with `after` written to the working tree uncommitted.
function repository(context: TestContext, before: FileMap, after: FileMap) {
  const root = tempDirectory(context, 'perf-schema-review-');
  git(root, 'init', '-q');
  for (const [name, text] of Object.entries(before)) write(root, name, text);
  git(root, 'add', '.');
  git(root, 'commit', '-q', '-m', 'old');
  for (const [name, text] of Object.entries(after)) write(root, name, text);
  return root;
}

function quietly<Result>(context: TestContext, run: () => Result): Result {
  context.mock.method(console, 'error', () => undefined);
  return run();
}

// Schemas L0..L(levels-1), each level's `width` properties referencing the next level.
function fanDocument(width: number, levels = 9) {
  const schemas: Record<string, unknown> = {};
  for (let level = 0; level < levels; level++) {
    const properties: Record<string, unknown> = {};
    for (let index = 0; index < width; index++) {
      properties['p' + index] =
        level === levels - 1 ? { type: 'string' } : { $ref: '#/components/schemas/L' + (level + 1) };
    }
    schemas['L' + level] = { type: 'object', properties };
  }
  const schema = { $ref: '#/components/schemas/L0' };
  const response = { description: 'ok', content: { 'application/json': { schema } } };
  return JSON.stringify({
    openapi: '3.0.0',
    info: { title: 't', version: '1' },
    paths: { '/a': { get: { responses: { 200: response } } } },
    components: { schemas },
  });
}

describe('OpenAPI comparison budget', () => {
  test('a document whose shared references expand past the field budget finishes as too large', () => {
    const text = fanDocument(6);
    assert.throws(() => compareOpenApi(text, text), /too large to compare/);
  });

  test('the contracts command reports such a document as an incomplete comparison', (context) => {
    const root = repository(context, { 'openapi.json': fanDocument(2) }, { 'openapi.json': fanDocument(6) });
    const errors: string[] = [];
    context.mock.method(console, 'error', (line: string) => errors.push(line));
    const result = checkContracts({ cwd: root, ref: 'HEAD' });
    assert.equal(result.incomplete, true);
    assert.match(errors.join('\n'), /Skipped openapi\.json: incomplete OpenAPI comparison: .*too large to compare/);
  });
});

describe('GraphQL contracts', () => {
  test('changing a named type to another kind is breaking even when its fields match', () => {
    const before = 'type Account { id: ID! }';
    for (const after of ['interface Account { id: ID! }', 'input Account { id: ID! }', 'scalar Account']) {
      assert.deepEqual(ruleIds(compareGraphql(before, after)), ['api-type-changed']);
    }
  });
  const federation = `extend schema @link(url: "https://specs.apollo.dev/federation/v2.3", import: ["@key"])
type Query { user(id: ID!): User  orders: [Int] }
type User @key(fields: "id") { id: ID! name: String }
`;
  const withoutOrders = (schema: string) => schema.replace('orders: [Int]', '');

  test('an Apollo Federation 2 subgraph is compared like the same schema without its link', () => {
    const plain = federation.split('\n').slice(1).join('\n');
    const federated = compareGraphql(federation, withoutOrders(federation));
    assert.ok(federated.length > 0);
    assert.deepEqual(ruleIds(federated), ruleIds(compareGraphql(plain, withoutOrders(plain))));
  });

  test('the legacy comma-separated implements list still reads the field list', () => {
    const schema = 'interface A { id: ID }\ninterface B { id: ID }\ntype T implements A, B { id: ID name: String }\n';
    assert.equal(compareGraphql(schema, schema.replace('name: String', '')).length, 1);
  });

  test('a changed SDL file that cannot be parsed makes the comparison incomplete', (context) => {
    const root = repository(
      context,
      { 'schema.graphql': 'type Query { a: Int }\n' },
      { 'schema.graphql': 'type Query { a: }\n' },
    );
    const result = quietly(context, () => checkContracts({ cwd: root, ref: 'HEAD' }));
    assert.equal(result.incomplete, true);
  });
});

describe('Protobuf contracts', () => {
  const message = (fields: string) => `syntax = "proto3";\nmessage M {\n${fields}\n}\n`;
  const compare = (before: string, after: string) =>
    compareProtobuf(message(before), message(after), 'a.proto', () => null).findings;

  test('empty statements after nested declarations do not hide later fields', () => {
    const before = '  message Detail {}; int32 id = 1;';
    assert.deepEqual(ruleIds(compare(before, before.replace('int32', 'string'))), ['api-type-changed']);
  });

  test('fully qualified map values resolve from the root package', () => {
    const before = '  message Detail {} map<string, .M.Detail> labels = 5;';
    assert.deepEqual(ruleIds(compare(before, before.replace('.M.Detail', 'int32'))), ['api-type-changed']);
    assert.deepEqual(compare(before, before.replace('.M.Detail', 'Detail')), []);
  });

  test('a repeated field whose element wire type changes is reported', () => {
    assert.deepEqual(ruleIds(compare('  repeated string tags = 4;', '  repeated int32 tags = 4;')), [
      'api-type-changed',
    ]);
    assert.deepEqual(compare('  repeated int32 tags = 4;', '  repeated int64 tags = 4;'), []);
  });

  test('a map whose value wire type changes is reported, a same-wire map is not', () => {
    assert.deepEqual(ruleIds(compare('  map<string, string> labels = 5;', '  map<string, int32> labels = 5;')), [
      'api-type-changed',
    ]);
    assert.deepEqual(compare('  map<string, string> labels = 5;', '  map<string, bytes> labels = 5;'), []);
  });
});

describe('tRPC contracts', () => {
  test('baseline files are read in batches instead of one git show each', (context) => {
    const factory = "import { initTRPC } from '@trpc/server'; export const t = initTRPC.create();";
    const router =
      "import { t } from './factory'; export const appRouter = t.router({ get: t.procedure.query(() => null), old: t.procedure.query(() => null) });";
    const unrelated = Object.fromEntries(
      Array.from({ length: 5 }, (_, index) => [`util${index}.ts`, `export const value${index} = ${index};\n`]),
    );
    const root = repository(
      context,
      { 'factory.ts': factory, 'changed.ts': router, ...unrelated },
      { 'changed.ts': router.replace(', old: t.procedure.query(() => null)', '') },
    );
    const shown: string[] = [];
    const originalSpawn = childProcess.spawnSync;
    const spawns = context.mock.method(childProcess, 'spawnSync', (...call: Parameters<typeof originalSpawn>) => {
      const [, args] = call;
      const showIndex = (args ?? []).indexOf('show');
      if (showIndex >= 0) shown.push(String(args?.[showIndex + 1]));
      return originalSpawn(...call);
    });
    syncBuiltinESMExports();
    let result: ReturnType<typeof checkContracts>;
    try {
      result = checkContracts({ cwd: root, ref: 'HEAD' });
    } finally {
      spawns.mock.restore();
      syncBuiltinESMExports();
    }
    assert.deepEqual(ruleIds(result.findings), ['api-removed-operation']);
    assert.ok(!shown.some((object) => /:\.\/util\d\.ts$/.test(object)), shown.join(', '));
  });
});

interface CheckCodeOptions {
  dialect?: MigrationDialect;
  framework?: string;
  file?: string;
}

function checkCode(text: string, { dialect = 'postgres', framework = 'knex', file = 'm.js' }: CheckCodeOptions = {}) {
  const { units } = extractCodeFile(text, { file, dialect });
  return units.flatMap((unit) => {
    annotateUnit(unit.operations, { inTransaction: unit.inTransaction, dialect });
    const checkUnit = dialect === 'mysql' ? checkMysqlUnit : checkPostgresUnit;
    return checkUnit({ file, framework, dialect, operations: unit.operations });
  });
}

function checkSql(sql: string, dialect: MigrationDialect) {
  const { operations } = extractSqlText(sql, { dialect, file: 'm.sql' });
  annotateUnit(operations, { inTransaction: false, dialect });
  const unit = { file: 'm.sql', framework: 'sql', dialect, operations };
  if (dialect === 'sqlite') return checkSqliteUnit(unit);
  return dialect === 'mysql' ? checkMysqlUnit(unit) : checkPostgresUnit(unit);
}

describe('migration extraction', () => {
  before(() => prepareDialect('postgres'));

  test('helper expansion stops at a total budget and says so', () => {
    const width = 40;
    const repeat = (line: string) => Array.from({ length: width }, () => line).join('\n');
    const text = `async function third(knex) {
${repeat("  await knex.raw('ALTER TABLE orders ADD COLUMN note text');")}
}
async function second(knex) {
${repeat('  await third(knex);')}
}
async function first(knex) {
${repeat('  await second(knex);')}
}
exports.up = async function (knex) {
${repeat('  await first(knex);')}
};
`;
    const { units, helpersTruncated } = extractCodeFile(text, { file: 'm.js', dialect: 'postgres' });
    assert.equal(helpersTruncated, true);
    const operations = units.reduce((total, unit) => total + unit.operations.length, 0);
    assert.ok(operations > 0 && operations <= MAX_HELPER_WORK + width, String(operations));
  });

  test('a helper declared inside up is read once', () => {
    const text = `exports.up = async function (knex) {
  const addIndex = async () => {
    await knex.raw('CREATE INDEX idx_orders_created ON orders (created_at)');
  };
  await addIndex();
};
`;
    const indexFindings = checkCode(text).filter((finding) => finding.ruleId === 'migration-index-not-concurrent');
    assert.equal(indexFindings.length, 1);
  });

  test('TypeORM TableIndex isConcurrent creates a concurrent index', () => {
    const migration = (
      transaction: string,
      index: string,
    ) => `import { MigrationInterface, QueryRunner, TableIndex } from 'typeorm';
export class AddIdx1700000000000 implements MigrationInterface {
${transaction}
  public async up(queryRunner: QueryRunner): Promise<void> {
    await queryRunner.createIndex('orders', ${index});
  }
}
`;
    const concurrent = "new TableIndex({ name: 'idx', columnNames: ['created_at'], isConcurrent: true })";
    const options = { framework: 'typeorm', file: '1700000000000-AddIdx.ts' };
    assert.deepEqual(ruleIds(checkCode(migration('  transaction = false;', concurrent), options)), []);
    assert.deepEqual(ruleIds(checkCode(migration('', concurrent), options)), ['migration-concurrent-in-transaction']);
    const plain = "new TableIndex({ name: 'idx', columnNames: ['created_at'] })";
    assert.ok(
      ruleIds(checkCode(migration('  transaction = false;', plain), options)).includes(
        'migration-index-not-concurrent',
      ),
    );
  });

  test('CREATE TABLE IF NOT EXISTS leaves a possibly existing table checked in every dialect', () => {
    const sql =
      'CREATE TABLE IF NOT EXISTS orders (id INT);\nALTER TABLE orders DROP COLUMN note, ALGORITHM=INPLACE, LOCK=NONE;';
    assert.deepEqual(ruleIds(checkSql(sql, 'mysql')), ['migration-breaking-drop']);
    const knex = `exports.up = async function (knex) {
  await knex.schema.createTableIfNotExists('orders', (table) => {
    table.increments('id');
  });
  await knex.schema.alterTable('orders', (table) => {
    table.dropColumn('note');
  });
};
`;
    assert.ok(ruleIds(checkCode(knex)).includes('migration-breaking-drop'));
    assert.deepEqual(
      ruleIds(checkSql('CREATE TABLE orders (id INT);\nALTER TABLE orders DROP COLUMN note;', 'mysql')),
      [],
    );
  });

  test('immutable function defaults are not volatile, and the suggestion keeps the arguments', () => {
    for (const expression of [
      "date_part('year', '2024-01-01'::date)",
      "left('abcdef', 3)",
      'extract(epoch from now())',
    ]) {
      const sql = `ALTER TABLE orders ADD COLUMN value numeric DEFAULT ${expression};`;
      assert.ok(!ruleIds(checkSql(sql, 'postgres')).includes('migration-volatile-default'), expression);
    }
    const [volatile] = checkSql('ALTER TABLE orders ADD COLUMN token bytea DEFAULT gen_random_bytes(16);', 'postgres');
    assert.equal(volatile.ruleId, 'migration-volatile-default');
    assert.match(volatile.message, /SET DEFAULT gen_random_bytes\(\.\.\.\);/);
  });

  test('a SQLite WITH data statement is data, not unparsed', () => {
    const sql =
      'WITH recent AS (SELECT id FROM orders WHERE created_at > 0)\nUPDATE orders SET flag = 1 WHERE id IN (SELECT id FROM recent);';
    assert.deepEqual(ruleIds(checkSql(sql, 'sqlite')), []);
  });

  test('a review directive naming no migration rule is reported', () => {
    const text =
      '-- loadwise-reviewed migration-drop-column -- intended\n-- loadwise-reviewed migration-breaking-drop -- ok\n';
    assert.deepEqual(unknownReviewDirectives(text, true, new Set<string>(MIGRATION_RULES)), [
      { line: 1, ruleId: 'migration-drop-column' },
    ]);
  });
});

describe('migration discovery', () => {
  test('a manifest with unexpected field types does not abort discovery', (context) => {
    for (const manifest of ['{"prisma":{"schema":5}}', '{"dependencies":"pg"}']) {
      const root = tempDirectory(context, 'perf-schema-manifest-');
      write(root, 'package.json', manifest);
      write(root, 'migrations/001_a.sql', 'ALTER TABLE orders DROP COLUMN note;\n');
      assert.throws(() => discoverMigrations(root), /Cannot tell the database dialect/, manifest);
    }
  });

  test('migrations under test fixtures are only checked when named', (context) => {
    const root = tempDirectory(context, 'perf-schema-fixtures-');
    write(root, 'package.json', '{"dependencies":{"pg":"1"}}');
    write(root, 'test/fixtures/migrations/001_a.sql', 'ALTER TABLE orders DROP COLUMN note;\n');
    assert.deepEqual(discoverMigrations(root).files, []);
    const named = collectPaths([path.join(root, 'test', 'fixtures', 'migrations')], { cwd: root, dialect: 'postgres' });
    assert.equal(named.files.length, 1);
  });
});

describe('migration index replay', () => {
  test('a TypeORM DROP COLUMN inside a template literal drops the column', () => {
    const text = 'await queryRunner.query(`ALTER TABLE "b" DROP COLUMN "y"`);\n';
    assert.deepEqual(
      migrationEvents(text, 'Migration.ts').map((event) => event.dropColumns),
      [{ table: 'b', columns: ['y'] }],
    );
  });

  test('code without semicolons keeps every ALTER TABLE', () => {
    const text =
      'await queryRunner.query(`ALTER TABLE "a" ADD COLUMN "x" text`)\nawait queryRunner.query(`ALTER TABLE "b" DROP COLUMN "y"`)\n';
    assert.deepEqual(
      migrationEvents(text, 'Migration.ts').flatMap((event) => (event.dropColumns ? [event.dropColumns] : [])),
      [{ table: 'b', columns: ['y'] }],
    );
  });

  test('unpadded version numbers replay in numeric order', (context) => {
    const root = tempDirectory(context, 'perf-schema-replay-');
    write(root, 'package.json', '{"dependencies":{"pg":"1"}}');
    write(root, 'migrations/V2__index.sql', 'CREATE INDEX idx_orders_note ON orders (note);\n');
    write(root, 'migrations/V10__drop.sql', 'DROP INDEX idx_orders_note;\n');
    assert.deepEqual(
      migrationDeclarations(root).indexes.map((index) => index.name),
      [],
    );
  });

  test('an edit to an existing migration file is seen after the revalidation interval', (context) => {
    const root = tempDirectory(context, 'perf-schema-revalidate-');
    write(root, 'package.json', '{"dependencies":{"pg":"1"}}');
    const migration = path.join(root, 'migrations', '001_init.sql');
    write(root, 'migrations/001_init.sql', 'CREATE TABLE orders (id int, customer_id int);\n');
    const startedAt = Date.now();
    context.mock.timers.enable({ apis: ['Date'], now: startedAt });
    assert.equal(migrationIndexes(root).get('orders')?.indexes.length ?? 0, 0);
    fs.appendFileSync(migration, 'CREATE INDEX orders_customer ON orders (customer_id);\n');
    const later = new Date(startedAt + 60_000);
    fs.utimesSync(migration, later, later);
    context.mock.timers.tick(3000);
    assert.equal(migrationIndexes(root).get('orders')?.indexes.length, 1);
  });
});

describe('schema readers', () => {
  test('Mongoose index directions and TTL fields are indexes', () => {
    const directory = '../fixtures/schema/mongoose-ttl/';
    const files: FileMap = {
      [directory + 'models.ts']: `import mongoose, { Schema } from 'mongoose';
const eventSchema = new Schema({
  createdAt: { type: Date, index: -1 },
  seenAt: { type: Date, index: 1 },
  expiresAt: { type: Date, expires: 3600 },
  note: { type: String },
});
export const Event = mongoose.model('Event', eventSchema);
`,
    };
    for (const [name, contents] of Object.entries(mongoose)) files[directory + name] = contents;
    const main = `import { Event } from '${directory}models';\nexport const reference = Event;`;
    withProgram(main, files, (program: ProgramAdapter, sourceFile) => {
      const expression = initializerOf(sourceFile.statements[1]);
      assert.ok(expression && ts.isIdentifier(expression));
      const table = mongooseTableOf(expression, program.getTypeChecker());
      assert.ok(table);
      assert.equal(coverage(table, 'createdAt'), 'leading');
      assert.equal(coverage(table, 'seenAt'), 'leading');
      assert.equal(coverage(table, 'expiresAt'), 'leading');
      assert.equal(coverage(table, 'note'), 'none');
    });
  });

  test('Prisma delegates read outside a scan follow schema edits', (context) => {
    const root = tempDirectory(context, 'perf-schema-prisma-');
    write(root, 'package.json', '{}');
    write(root, 'prisma/schema.prisma', 'model Order {\n  id Int @id\n}\n');
    assert.equal(schemaDelegates(root).get('order'), 'Order');
    write(root, 'prisma/schema.prisma', 'model Invoice {\n  id Int @id\n}\n');
    assert.equal(schemaDelegates(root).get('invoice'), 'Invoice');
  });
});
