import { test } from 'node:test';
import type { TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { lint } from '../helpers.js';
import { scanWithFixes, onlyChange, requireOnlyChange } from '../site-fix-helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import { fixOf, noteOf } from '../../types/finding-fix.js';

const delegates = `
  export interface UserDelegate {
    findMany(options?: object): Promise<{ id: number, tenantId: number }[]>;
    groupBy(options: object): Promise<object[]>;
  }
  export declare class PrismaClient { user: UserDelegate }`;
const files = {
  'node_modules/@prisma/client/index.d.ts': "export * from '.prisma/client';",
  'node_modules/.prisma/client/index.d.ts': delegates,
};
const header = "import type { PrismaClient } from '@prisma/client';\n";
const rules = new Set(['prisma-distinct-in-memory', 'prisma-relation-count-in-list']);

function findings(body: string) {
  return lint(`${header}async function run(db: PrismaClient, ids: number[]) { ${body} }`, files).filter(
    (finding: Finding) => rules.has(finding.ruleId),
  );
}

test('distinct findMany is reported and mentions groupBy', () => {
  const [finding, ...rest] = findings("await db.user.findMany({ distinct: ['tenantId'] });");
  assert.equal(rest.length, 0);
  assert.equal(finding.ruleId, 'prisma-distinct-in-memory');
  assert.match(finding.message, /groupBy/);
});

test('findMany without distinct, and other receivers, are quiet', () => {
  assert.deepEqual(findings('await db.user.findMany({ where: { id: { in: ids } } });'), []);
  assert.deepEqual(
    findings("await db.user.findMany({ distinct: ['id', 'tenantId'] });"),
    [],
    'the primary key is already unique',
  );
  assert.deepEqual(
    findings("const other = { findMany(options: object) { return options; } }; other.findMany({ distinct: ['a'] });"),
    [],
  );
});

test('relation _count in a paged list names the model and relation', () => {
  const [finding, ...rest] = findings(
    'await db.user.findMany({ take: 20, select: { id: true, _count: { select: { posts: true } } } });',
  );
  assert.equal(rest.length, 0);
  assert.equal(finding.ruleId, 'prisma-relation-count-in-list');
  assert.match(finding.message, /User/);
  assert.match(finding.message, /posts/);
  assert.equal(findings('await db.user.findMany({ take: 5, include: { _count: true } });').length, 1);
});

test('unpaged lists, count-free selects and empty _count are quiet', () => {
  assert.deepEqual(findings('await db.user.findMany({ select: { _count: { select: { posts: true } } } });'), []);
  assert.deepEqual(findings('await db.user.findMany({ take: 5, select: { id: true } });'), []);
  assert.deepEqual(findings('await db.user.findMany({ take: 5, include: { posts: { take: 1 } } });'), []);
});

test('nativeDistinct preview feature suppresses the distinct finding', (context) => {
  const { findings: scanned } = scanWithFixes(context, {
    ...files,
    'package.json': '{}',
    'prisma/schema.prisma':
      'generator client {\n  provider = "prisma-client-js"\n  previewFeatures = ["nativeDistinct"]\n}\n',
    'main.ts': `${header}async function run(db: PrismaClient) { await db.user.findMany({ distinct: ['tenantId'] }); }`,
  });
  assert.deepEqual(
    scanned.filter((finding) => rules.has(finding.ruleId)),
    [],
  );
});

test('select limited to distinct fields becomes groupBy', (context) => {
  const { findings: scanned } = scanWithFixes(context, {
    ...files,
    'package.json': '{}',
    'main.ts': `${header}async function run(db: PrismaClient, ids: number[]) {
  await db.user.findMany({ where: { id: { in: ids } }, select: { tenantId: true }, distinct: ['tenantId'], orderBy: { tenantId: 'asc' } });
  await db.user.findMany({ select: { id: true, tenantId: true }, distinct: ['tenantId'] });
  await db.user.findMany({ select: { tenantId: true }, distinct: ['tenantId'], orderBy: { id: 'asc' } });
  await db.user.findMany({ distinct: ['tenantId'] });
}`,
  });
  const distinct = scanned.filter((finding) => finding.ruleId === 'prisma-distinct-in-memory');
  assert.equal(distinct.length, 4);
  assert.match(
    requireOnlyChange(distinct[0]).after,
    /db\.user\.groupBy\(\{ by: \['tenantId'\], where: \{ id: \{ in: ids \} \}, orderBy: \{ tenantId: 'asc' \} \}\)/,
  );
  for (const unfixable of distinct.slice(1)) assert.equal(unfixable.fix, undefined);
});

test('distinct rewrites require the exact selection even when the grouping tuple has several fields', (context) => {
  const { findings } = scanWithFixes(context, {
    ...files,
    'main.ts': `${header}async function read(db: PrismaClient) {
      await db.user.findMany({ distinct: ['region', 'team'], select: { region: true } });
      await db.user.findMany({ distinct: ['region', 'team'], select: { team: true, region: true } });
    }`,
  });
  const [subset, exact] = findings.filter((item) => item.ruleId === 'prisma-distinct-in-memory');
  assert.equal(subset.fix, undefined);
  assert.match(requireOnlyChange(exact).after, /groupBy/);
});

test('a distinct page becomes groupBy ordered by the distinct field', (context) => {
  const { findings: scanned } = scanWithFixes(context, {
    ...files,
    'package.json': '{}',
    'main.ts': `${header}async function run(db: PrismaClient) {
  await db.user.findMany({ select: { tenantId: true }, distinct: ['tenantId'], take: 10 });
}`,
  });
  const [finding] = scanned.filter((candidate) => candidate.ruleId === 'prisma-distinct-in-memory');
  assert.match(
    requireOnlyChange(finding).after,
    /db\.user\.groupBy\(\{ by: \['tenantId'\], orderBy: \{ tenantId: 'asc' \}, take: 10 \}\)/,
  );
  assert.match(noteOf(finding), /ascending order/);
});

const relationSchema = `model User {
  id    Int    @id
  posts Post[]
  notes Note[] @relation("authored")
}
model Post {
  id       Int  @id
  authorId Int
  author   User @relation(fields: [authorId], references: [id])
}
model Note {
  id       Int  @id
  writerId Int
  writer   User @relation("authored", fields: [writerId], references: [id])
}
`;

function relationCountFindings(context: TestContext, body: string, schema = relationSchema) {
  const { findings: scanned } = scanWithFixes(context, {
    ...files,
    'package.json': '{}',
    'prisma/schema.prisma': schema,
    'main.ts': `${header}async function run(db: PrismaClient, active: boolean) {\n${body}\n}`,
  });
  return scanned.filter((finding) => finding.ruleId === 'prisma-relation-count-in-list');
}

test('relation-count fixes recognize model headers indented with nonbreaking spaces', (context) => {
  const query = 'return db.user.findMany({ take: 10, select: { id: true, _count: { select: { posts: true } } } });';
  const schema = relationSchema.replace('model Post', '\u00a0model Post');
  const [finding] = relationCountFindings(context, query, schema);
  assert.match(requireOnlyChange(finding).after, /db\.post\.groupBy\(\{ by: \["authorId"\]/);
});

test('a nonbreaking space before a closing brace keeps unrelated Prisma fields out of a composite relation', (context) => {
  const query = 'return db.user.findMany({ take: 10, select: { id: true, _count: { select: { posts: true } } } });';
  const schema = `model User {
  id Int @id
  tenantId Int
  posts Post[]
  notes Note[]
  @@unique([id, tenantId])
}
model Post {
  id Int @id
  authorId Int
  tenantId Int
  author User @relation(fields: [authorId, tenantId], references: [id, tenantId])
\u00a0}
model Note {
  id Int @id
  writerId Int
  writer User @relation(fields: [writerId], references: [id])
}`;
  const [finding] = relationCountFindings(context, query, schema);
  assert.equal(finding.fix, undefined);
});

test('relation-count map joins require both key fields to materialize as the same primitive', (context) => {
  const query = 'return db.user.findMany({ take: 10, select: { id: true, _count: { select: { posts: true } } } });';
  for (const scalar of ['DateTime', 'Bytes', 'Decimal', 'String']) {
    const [finding] = relationCountFindings(context, query, relationSchema.replaceAll('Int', scalar));
    assert.equal(Boolean(finding.fix), scalar === 'String', scalar);
  }
});

test('a paged relation _count becomes one groupBy over the page ids, merged back as _count', (context) => {
  const [finding] = relationCountFindings(
    context,
    [
      '  const rows = await db.user.findMany({',
      '    take: 20,',
      '    select: { id: true, _count: { select: { posts: { where: { published: active } } } } },',
      '  });',
      '  return rows;',
    ].join('\n'),
  );
  assert.deepEqual(onlyChange(finding), {
    before: ['  select: { id: true, _count: { select: { posts: { where: { published: active } } } } },', '});'].join(
      '\n',
    ),
    after: [
      '  select: { id: true },',
      '}).then(async (pageRows) => {',
      '  const pageIds = pageRows.map((row) => row.id);',
      '  const postsGroups = await db.post.groupBy({ by: ["authorId"], where: { AND: [{ authorId: { in: pageIds } }, { published: active }] }, _count: { _all: true } });',
      '  const postsCountById = new Map(postsGroups.map((group) => [group.authorId, group._count._all]));',
      '  return pageRows.map((row) => ({ ...row, _count: { posts: postsCountById.get(row.id) ?? 0 } }));',
      '});',
    ].join('\n'),
  });
  assert.match(noteOf(finding), /separate query/);
});

test('moving _count out of include keeps other requested relations', (context) => {
  const [finding] = relationCountFindings(
    context,
    '  return db.user.findMany({ take: 5, include: { notes: true, _count: { select: { posts: true } } } });',
  );
  const change = onlyChange(finding);
  assert.ok(change);
  assert.match(change.after, /include: \{ notes: true \}/);
});

test('named relations resolve their foreign key; batch transactions and missing schemas get no fix', (context) => {
  const [named] = relationCountFindings(
    context,
    '  return db.user.findMany({ take: 5, include: { _count: { select: { notes: true } } } });',
  );
  const lastChange = fixOf(named).changes.at(-1);
  assert.ok(lastChange);
  assert.match(lastChange.after, /db\.note\.groupBy\(\{ by: \["writerId"\], where: \{ writerId: \{ in: pageIds \} \}/);
  const [batched] = relationCountFindings(
    context,
    '  return (db as any).$transaction([db.user.findMany({ take: 5, include: { _count: { select: { posts: true } } } })]);',
  );
  assert.equal(batched.fix, undefined, 'a batch whose page is not bound to a name has nowhere to merge the counts');
  const [unknown] = relationCountFindings(
    context,
    '  return db.user.findMany({ take: 5, include: { _count: { select: { likes: true } } } });',
  );
  assert.equal(unknown.fix, undefined);
});

test('a page bound from a batch transaction gets its counts merged right after the batch', (context) => {
  const [finding] = relationCountFindings(
    context,
    [
      '  const [rows, total] = await db.$transaction([',
      '    db.user.findMany({ take: 20, include: { _count: { select: { posts: true } } } }),',
      '    db.user.count(),',
      '  ]);',
      '  return { rows, total };',
    ].join('\n'),
  );
  assert.deepEqual(onlyChange(finding), {
    before: [
      'const [rows, total] = await db.$transaction([',
      '  db.user.findMany({ take: 20, include: { _count: { select: { posts: true } } } }),',
      '  db.user.count(),',
      ']);',
    ].join('\n'),
    after: [
      'const [pageRows, total] = await db.$transaction([',
      '  db.user.findMany({ take: 20 }),',
      '  db.user.count(),',
      ']);',
      'const pageIds = pageRows.map((row) => row.id);',
      'const postsGroups = await db.post.groupBy({ by: ["authorId"], where: { authorId: { in: pageIds } }, _count: { _all: true } });',
      'const postsCountById = new Map(postsGroups.map((group) => [group.authorId, group._count._all]));',
      'const rows = pageRows.map((row) => ({ ...row, _count: { posts: postsCountById.get(row.id) ?? 0 } }));',
    ].join('\n'),
  });
  assert.match(noteOf(finding), /outside the batch transaction/);
  const [secondElement] = relationCountFindings(
    context,
    [
      '  const [, rest] = await db.$transaction([',
      '    db.user.count(),',
      '    db.user.findMany({ take: 20, include: { _count: { select: { posts: true } } } }),',
      '  ]);',
      '  const [first] = await db.$transaction([db.user.findMany({ take: 2, include: { _count: { select: { posts: true } } } })]);',
      '  return [rest, first];',
    ].join('\n'),
  );
  assert.ok(secondElement.fix, 'a named binding at the matching position is enough');
});

test('prisma-distinct-in-memory checks the resolved Prisma schema primary key', (context) => {
  const customPkSchema = `model User {
  accountKey String @id
  id         Int
  team       String
}
model Membership {
  orgId  String
  userId String
  role   String
  @@id([orgId, userId])
}
`;
  const { findings } = scanWithFixes(context, {
    ...files,
    'package.json': '{}',
    'prisma/schema.prisma': customPkSchema,
    'node_modules/.prisma/client/index.d.ts': `export interface UserDelegate {
      findMany(args?: { distinct?: string | string[] }): Promise<unknown[]>;
      groupBy(args: unknown): Promise<unknown[]>;
    }
    export interface MembershipDelegate {
      findMany(args?: { distinct?: string | string[] }): Promise<unknown[]>;
      groupBy(args: unknown): Promise<unknown[]>;
    }
    export declare class PrismaClient {
      user: UserDelegate;
      membership: MembershipDelegate;
    }`,
    'main.ts': `${header}async function read(db: PrismaClient) {
      await db.user.findMany({ distinct: ['accountKey'] });
      await db.user.findMany({ distinct: ['id'] });
      await db.user.findMany({ distinct: ['team'] });
      await db.membership.findMany({ distinct: ['orgId'] });
      await db.membership.findMany({ distinct: ['orgId', 'userId'] });
    }`,
  });
  const distinct = findings.filter((item) => item.ruleId === 'prisma-distinct-in-memory');
  assert.deepEqual(
    distinct.map((item) => item.line),
    [4, 5, 6],
  );
});

test('prisma-distinct-in-memory ignores key attributes inside schema comments', (context) => {
  const { findings } = scanWithFixes(context, {
    ...files,
    'package.json': '{}',
    'prisma/schema.prisma': `model User {
  label String // @id identifies the next field
  id    Int @id
}
`,
    'node_modules/.prisma/client/index.d.ts': `export interface UserDelegate {
      findMany(args?: { distinct?: string | string[] }): Promise<unknown[]>;
      groupBy(args: unknown): Promise<unknown[]>;
    }
    export declare class PrismaClient {
      user: UserDelegate;
    }`,
    'main.ts': `${header}async function read(db: PrismaClient) {
      await db.user.findMany({ distinct: ['id'] });
      await db.user.findMany({ distinct: ['label'] });
    }`,
  });
  const distinct = findings.filter((item) => item.ruleId === 'prisma-distinct-in-memory');
  assert.deepEqual(
    distinct.map((item) => item.line),
    [4],
  );
});

test('prisma-distinct-in-memory splits compound keys only at top-level commas', (context) => {
  const { findings } = scanWithFixes(context, {
    ...files,
    'package.json': '{}',
    'prisma/schema.prisma': `model User {
  id   Int
  team String
  @@id([id(length: 100, sort: Desc), team(length: 10)])
}
`,
    'node_modules/.prisma/client/index.d.ts': `export interface UserDelegate {
      findMany(args?: { distinct?: string | string[] }): Promise<unknown[]>;
      groupBy(args: unknown): Promise<unknown[]>;
    }
    export declare class PrismaClient {
      user: UserDelegate;
    }`,
    'main.ts': `${header}async function read(db: PrismaClient) {
      await db.user.findMany({ distinct: ['id', 'team'] });
      await db.user.findMany({ distinct: ['id'] });
    }`,
  });
  const distinct = findings.filter((item) => item.ruleId === 'prisma-distinct-in-memory');
  assert.deepEqual(
    distinct.map((item) => item.line),
    [4],
  );
});

test('a commented-out nativeDistinct preview feature leaves the distinct finding on', (context) => {
  const { findings: scanned } = scanWithFixes(context, {
    ...files,
    'package.json': '{}',
    'prisma/schema.prisma':
      'generator client {\n  provider = "prisma-client-js"\n  // previewFeatures = ["nativeDistinct"]\n}\n',
    'main.ts': `${header}async function run(db: PrismaClient) { await db.user.findMany({ distinct: ['tenantId'] }); }`,
  });
  assert.equal(scanned.filter((finding) => finding.ruleId === 'prisma-distinct-in-memory').length, 1);
});

test('a multi-file schema folder supplies the preview features and the primary key', (context) => {
  const projectFiles = (generator: string) => ({
    ...files,
    'package.json': '{}',
    'prisma/schema/generator.prisma': generator,
    'prisma/schema/user.prisma': 'model User {\n  handle   String @id\n  tenantId Int\n}\n',
    'main.ts': `${header}async function run(db: PrismaClient) {
      await db.user.findMany({ distinct: ['handle'] });
      await db.user.findMany({ distinct: ['tenantId'] });
    }`,
  });
  const plain = scanWithFixes(context, projectFiles('generator client {\n  provider = "prisma-client-js"\n}\n'));
  assert.deepEqual(
    plain.findings.filter((finding) => finding.ruleId === 'prisma-distinct-in-memory').map((finding) => finding.line),
    [4],
  );
  const native = scanWithFixes(
    context,
    projectFiles('generator client {\n  provider = "prisma-client-js"\n  previewFeatures = ["nativeDistinct"]\n}\n'),
  );
  assert.deepEqual(
    native.findings.filter((finding) => finding.ruleId === 'prisma-distinct-in-memory'),
    [],
  );
});
