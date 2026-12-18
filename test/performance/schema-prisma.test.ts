import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { createTempDirectory, removeTempDirectory } from '../shared/temp-project.js';
import {
  parsePrismaSchema,
  findPrismaSchemaFiles,
  loadPrismaSchema,
} from '../../lib/performance/schema/prisma-schema.js';
import { coverage, patternIndex } from '../../lib/performance/schema/model.js';
import type { PrismaSchema } from '../../lib/performance/types/prisma-schema.js';
import { requireColumn, requireIndex, requireTable } from '../types/schema-lookups.js';
import { packagePath } from '../../lib/shared/package-root.js';

const shopRoot = packagePath('test/performance/fixtures', 'schema', 'prisma-shop');
// Generous enough for a slow CI machine; the parser takes a few milliseconds on a 2,400-line
// schema.
const parseBudgetMilliseconds = 500;
// A single parse on a loaded macOS stress runner once took 644 ms. The fastest of a few parses leaves out such a
// pause, while a parser that is really slow misses the budget every time.
const parseAttempts = 3;

function loadSchema(root: string): PrismaSchema {
  const schema = loadPrismaSchema(root);
  assert.ok(schema, 'expected a Prisma schema under ' + root);
  return schema;
}

function parse(text: string) {
  return parsePrismaSchema([{ file: 'schema.prisma', text }]);
}

test('keeps SQL dialects and mapped schema namespaces', () => {
  for (const [provider, dialect] of Object.entries({ sqlite: 'sqlite', sqlserver: 'sqlserver', mongodb: 'mongo' })) {
    const schema = parse('datasource db {\n provider = "' + provider + '"\n}\nmodel Contact {\n id Int @id\n}');
    assert.equal(schema.dialect, dialect);
  }
  const namespaced = parse('model Contact {\n id Int @id\n @@map("members")\n @@schema("sales")\n}');
  assert.equal(namespaced.models.get('Contact')?.dbName, 'sales.members');
});

test('reads one-line models and consumes nested Unsupported literals before attributes', () => {
  const schema = parse(
    [
      'model Item { id Int @id }',
      'model Embedding {',
      '  weights Unsupported("vector(1536)")[] @map("vectors")',
      '  details Unsupported("custom(1) @ignore")? @map("metadata")',
      '}',
    ].join('\n'),
  );
  assert.equal(coverage(requireTable(schema.models, 'Item'), 'id'), 'leading');
  const embedding = requireTable(schema.models, 'Embedding');
  assert.equal(requireColumn(embedding, 'weights').type, 'Unsupported[]');
  assert.equal(requireColumn(embedding, 'details').dbName, 'metadata');
});

test('named map arguments set database column and table names', () => {
  const schema = parse('model Entry {\n id Int @id @map(name: "entry_id")\n @@map(name: "entries")\n}');
  const entry = requireTable(schema.models, 'Entry');
  assert.equal(entry.dbName, 'entries');
  assert.equal(requireColumn(entry, 'id').dbName, 'entry_id');
});

test('an inaccessible schema directory does not crash Prisma discovery', (context) => {
  context.mock.method(fs, 'statSync', () => {
    throw new Error('access denied');
  });
  assert.deepEqual(findPrismaSchemaFiles(shopRoot), []);
});

test('a Prisma file that disappears during discovery does not crash the scan', (context) => {
  const readFile = fs.readFileSync;
  context.mock.method(fs, 'readFileSync', (...call: Parameters<typeof readFile>) => {
    if (String(call[0]).endsWith('.prisma')) throw new Error('vanished');
    return readFile(...call);
  });
  assert.equal(loadPrismaSchema(shopRoot), undefined);
});

test('reads the datasource, mapped names, unique fields and block indexes', () => {
  const schema = loadSchema(shopRoot);
  assert.equal(schema.dialect, 'postgres');
  const user = requireTable(schema.models, 'User');
  assert.equal(user.dbName, 'user');
  assert.equal(user.line, 12);
  assert.equal(coverage(user, 'id'), 'leading');
  assert.equal(coverage(user, 'email'), 'leading', '@unique counts');
  assert.equal(coverage(user, 'role'), 'leading');
  assert.equal(coverage(user, 'name'), 'none', 'a Gin trigram index cannot serve equality');
  assert.equal(patternIndex(user, 'name'), true);
  assert.equal(requireColumn(user, 'active').type, 'Boolean');
  const product = requireTable(schema.models, 'Product');
  assert.equal(requireColumn(product, 'createdAt').dbName, 'created_at');
  assert.equal(coverage(product, 'storeId'), 'leading', '@@unique counts');
  assert.equal(coverage(product, 'isActive'), 'non-leading');
  assert.equal(patternIndex(product, 'description'), false);
});

test('records relation scalars as foreign keys and enum columns by kind', () => {
  const schema = loadSchema(shopRoot);
  const order = requireTable(schema.models, 'Order');
  assert.deepEqual(requireColumn(order, 'customerId').foreignKey, { table: 'User', column: 'id', position: 0 });
  assert.equal(requireColumn(order, 'status').type, 'enum');
  assert.equal(order.columns.has('customer'), false, 'relation fields are not columns');
  const sorted = requireIndex(order, (index) => index.keys.length === 3);
  assert.deepEqual(sorted.keys, [{ column: 'storeId' }, { column: 'createdAt', direction: 'desc' }, { column: 'id' }]);
  assert.equal(requireIndex(order, (index) => index.method === 'hash').keys[0].column, 'couponCode');
  assert.equal(schema.views.has('OrderSummary'), true);
  assert.equal(schema.models.has('OrderSummary'), false, 'views are never treated as tables');
});

test('joins multi-line attributes, skips comments and reads partial and named indexes', () => {
  const schema = parse(`datasource db {
  provider = "mysql" // comment with "quotes"
}
model Post {
  id       Int    @id
  authorId Int    @map("author_id")
  title    String // @unique in a comment is ignored
  body     Unsupported("tsvector")?
  @@index([
    authorId,
    title(length: 20)
  ], map: "post_author_title")
  @@index([title], where: raw("\\"authorId\\" IS NOT NULL"))
  @@ignore
}
model Tag {
  name String
  slug String
  @@id([name, slug])
}`);
  assert.equal(schema.dialect, 'mysql');
  assert.equal(schema.models.has('Post'), false, '@@ignore models are skipped');
  const tag = requireTable(schema.models, 'Tag');
  assert.equal(coverage(tag, 'name'), 'leading');
  assert.equal(coverage(tag, 'slug'), 'non-leading');
  const post = requireTable(
    parse(`model Post {
  id       Int    @id
  authorId Int    @map("author_id")
  title    String // @unique in a comment is ignored
  @@index([
    authorId,
    title(length: 20)
  ], map: "post_author_title")
  @@index([title], where: raw("\\"authorId\\" IS NOT NULL"))
}`).models,
    'Post',
  );
  assert.equal(requireColumn(post, 'authorId').dbName, 'author_id');
  assert.equal(post.indexes.length, 3);
  assert.equal(post.indexes[1]?.name, 'post_author_title');
  assert.equal(post.indexes[1]?.line, 5);
  assert.equal(post.indexes[2]?.predicate, '"authorId" IS NOT NULL');
  assert.equal(coverage(post, 'title'), 'non-leading', 'partial indexes do not count');
});

test('finds package.json#prisma.schema and multi-file schema folders', () => {
  const root = createTempDirectory('prisma-schema-');
  try {
    fs.mkdirSync(path.join(root, 'prisma', 'schema', 'models'), { recursive: true });
    fs.writeFileSync(path.join(root, 'package.json'), '{}');
    fs.writeFileSync(
      path.join(root, 'prisma', 'schema', 'main.prisma'),
      'datasource db {\n  provider = "postgresql"\n}\n',
    );
    fs.writeFileSync(path.join(root, 'prisma', 'schema', 'models', 'user.prisma'), 'model User {\n  id Int @id\n}\n');
    assert.equal(findPrismaSchemaFiles(root).length, 2);
    const schema = loadSchema(root);
    assert.equal(schema.dialect, 'postgres', 'the datasource in another file applies');
    assert.equal(
      requireTable(schema.models, 'User').file,
      path.join(root, 'prisma', 'schema', 'models', 'user.prisma'),
    );
    fs.mkdirSync(path.join(root, 'db'));
    fs.writeFileSync(path.join(root, 'db', 'custom.prisma'), 'model Custom {\n  id Int @id\n}\n');
    fs.writeFileSync(path.join(root, 'package.json'), '{"prisma":{"schema":"db/custom.prisma"}}');
    assert.deepEqual(findPrismaSchemaFiles(root), [path.join(root, 'db', 'custom.prisma')]);
  } finally {
    removeTempDirectory(root);
  }
  assert.equal(loadPrismaSchema(packagePath('test/performance/fixtures', 'sql')), undefined);
});

test('parses a 2,400-line schema within the time budget', () => {
  const models = [];
  for (let model = 0; model < 120; model++) {
    const fields = [];
    for (let field = 0; field < 14; field++) fields.push(`  field${field} String @map("field_${field}") // note`);
    models.push(`model Model${model} {
  id        String   @id @default(cuid())
  ownerId   String
  owner     Model${(model + 1) % 120} @relation("Link${model}", fields: [ownerId], references: [id])
${fields.join('\n')}
  @@index([ownerId, field1(sort: Desc)])
  @@unique([field2, field3])
}`);
  }
  const text = 'datasource db {\n  provider = "postgresql"\n}\n' + models.join('\n');
  assert.ok(text.split('\n').length >= 2400);
  let fastest = Infinity;
  for (let attempt = 0; attempt < parseAttempts; attempt++) {
    const started = performance.now();
    const schema = parse(text);
    const elapsed = performance.now() - started;
    assert.equal(schema.models.size, 120);
    if (elapsed < parseBudgetMilliseconds) return;
    fastest = Math.min(fastest, elapsed);
  }
  assert.fail(`fastest of ${parseAttempts} parses took ${fastest.toFixed(1)} ms`);
});

test('reads the nativeDistinct preview feature and ignores a commented-out list', () => {
  const enabled = parse(
    'generator client {\n  previewFeatures = [\n    "strictUndefinedChecks",\n    "nativeDistinct"\n  ]\n}\n',
  );
  assert.equal(enabled.nativeDistinct, true);
  assert.equal(enabled.strictUndefinedChecks, true);
  const commented = parse('generator client {\n  // previewFeatures = ["nativeDistinct"]\n}\n');
  assert.equal(commented.nativeDistinct, undefined);
});

test('reads single-field indexes written without brackets', () => {
  const schema = parse(
    'model Folder {\n id String @id\n projectId String\n name String\n @@unique([name, projectId])\n @@index(projectId)\n}',
  );
  assert.equal(coverage(requireTable(schema.models, 'Folder'), 'projectId'), 'leading');
});
