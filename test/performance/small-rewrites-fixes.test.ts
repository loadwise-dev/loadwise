import assert from 'node:assert/strict';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { scanWithFixes, onlyChange, requireOnlyChange } from './site-fix-helpers.js';
import type { Finding } from '../../lib/shared/types.js';
import { noteOf, fixOf, requireText } from '../types/finding-fix.js';

function fixesFor(context: TestContext, source: string, ruleId: string, files = {}) {
  const { findings } = scanWithFixes(context, { 'package.json': '{}', ...files, 'src/service.ts': source });
  return findings.filter((finding) => finding.ruleId === ruleId);
}

function fixedAfter(findings: Finding[]) {
  assert.equal(findings.length, 1, 'expected one finding');
  return onlyChange(findings[0])?.after;
}

test('json-roundtrip-clone becomes structuredClone and asks for review', (context) => {
  const findings = fixesFor(
    context,
    `export function run(items: object[]) {
  const copies: object[] = [];
  for (const item of items) copies.push(JSON.parse(JSON.stringify({ amount: 2, tags: ['a'] })));
  return copies;
}`,
    'json-roundtrip-clone',
  );
  assert.equal(
    fixedAfter(findings),
    "for (const item of items) copies.push(structuredClone({ amount: 2, tags: ['a'] }));",
  );
  assert.equal(fixOf(findings[0]).requiresReview, true);
  assert.match(noteOf(findings[0]), /Dates.*Maps.*undefined/);
});

test('a two-step json-roundtrip-clone is withheld when a comment sits in the removed stringify line', (context) => {
  const twoStep = (comment: string) =>
    fixesFor(
      context,
      `export function run(items: object[]) {
  const copies: object[] = [];
  for (const item of items) {
    const text = JSON.stringify({ active: true });${comment}
    copies.push(JSON.parse(text));
  }
  return copies;
}`,
      'json-roundtrip-clone',
    );
  assert.match(onlyChange(twoStep('')[0])?.after ?? '', /copies\.push\(structuredClone\(\{ active: true \}\)\);/);
  assert.equal(twoStep(' // defaults for new rows')[0]?.fix, undefined);
});

test('json-roundtrip-clone never proposes a replacement for an unproven value', (context) => {
  const findings = fixesFor(
    context,
    `export function run(items: object[]) {
      return items.map(item => JSON.parse(JSON.stringify(item)));
    }`,
    'json-roundtrip-clone',
  );
  assert.equal(findings.length, 1);
  assert.equal(findings[0].fix, undefined);
});

test('json-roundtrip-clone ignores a one-off migration loop', (context) => {
  const report = scanWithFixes(context, {
    'package.json': '{}',
    'database/migration/20260119000000_backfill/migration.ts': `export function migrate(items: object[]) {
      return items.map(item => JSON.parse(JSON.stringify(item)));
    }`,
  });
  assert.equal(report.findings.filter(({ ruleId }) => ruleId === 'json-roundtrip-clone').length, 0);
});

test('json-roundtrip-clone with a replacer or indentation is reported without a fix', (context) => {
  const findings = fixesFor(
    context,
    `export function run(items: object[]) {
  for (const item of items) JSON.parse(JSON.stringify(item, null, 2));
}`,
    'json-roundtrip-clone',
  );
  assert.deepEqual(findings, []);
});

test('json-roundtrip-clone withholds when structuredClone is shadowed and handles bracket/two-step forms', (context) => {
  const shadowed = fixesFor(
    context,
    `function structuredClone(v: unknown) { return v; }
export function run(items: object[]) {
  const copies: object[] = [];
  for (const item of items) copies.push(JSON.parse(JSON.stringify(item)));
  return copies;
}`,
    'json-roundtrip-clone',
  );
  assert.equal(shadowed.length, 1);
  assert.equal(onlyChange(shadowed[0]), undefined);

  const bracket = fixesFor(
    context,
    `export function run(items: object[]) {
  const copies: object[] = [];
  for (const item of items) copies.push(JSON['parse'](JSON['stringify']({ active: true })));
  return copies;
}`,
    'json-roundtrip-clone',
  );
  assert.equal(fixedAfter(bracket), 'for (const item of items) copies.push(structuredClone({ active: true }));');

  const destructuredShadow = fixesFor(
    context,
    `export function run(items: object[], { structuredClone }: { structuredClone: (value: unknown) => unknown }) {
  const copies: object[] = [];
  for (const item of items) copies.push(JSON.parse(JSON.stringify(item)));
  return copies;
}`,
    'json-roundtrip-clone',
  );
  assert.equal(destructuredShadow[0]?.fix, undefined);

  const sideEffectBefore = fixesFor(
    context,
    `export function run(items: { n: number }[]) {
  const copies: object[] = [];
  for (const item of items) {
    const serialized = JSON.stringify(item);
    copies.push((item.n = 2, JSON.parse(serialized)));
  }
  return copies;
}`,
    'json-roundtrip-clone',
  );
  assert.equal(sideEffectBefore[0]?.fix, undefined);

  const loopInitializerShadow = fixesFor(
    context,
    `export function run(items: object[]) {
  const copies: object[] = [];
  for (const structuredClone of [(_value: unknown) => null]) {
    for (const item of items) {
      copies.push(JSON.parse(JSON.stringify(item)));
    }
  }
  return copies;
}`,
    'json-roundtrip-clone',
  );
  assert.equal(loopInitializerShadow[0]?.fix, undefined);

  const conditionalParse = fixesFor(
    context,
    `export function run(items: object[], enabled: boolean, nextItem: (item: object) => object) {
  const copies: unknown[] = [];
  for (const item of items) {
    const serialized = JSON.stringify(nextItem(item));
    copies.push(enabled && JSON.parse(serialized));
  }
  return copies;
}`,
    'json-roundtrip-clone',
  );
  assert.equal(conditionalParse[0]?.fix, undefined);

  const optionalCallArgument = fixesFor(
    context,
    `export function run(items: object[], copies: unknown[] | undefined, nextItem: (item: object) => object) {
  for (const item of items) {
    const serialized = JSON.stringify(nextItem(item));
    copies?.push(JSON.parse(serialized));
  }
}`,
    'json-roundtrip-clone',
  );
  assert.equal(optionalCallArgument[0]?.fix, undefined);

  const loopHeaderParse = fixesFor(
    context,
    `export function run(item: object, nextItem: (item: object) => object) {
  let remaining = 2;
  const serialized = JSON.stringify(nextItem(item));
  while (JSON.parse(serialized).ok && remaining-- > 0) {}
}`,
    'json-roundtrip-clone',
  );
  assert.equal(loopHeaderParse[0]?.fix, undefined);

  const forOfHeaderShadow = fixesFor(
    context,
    `export function run(items: number[][]) {
  for (const item of items) {
    const serialized = JSON.stringify(item);
    for (const item of JSON.parse(serialized)) void item;
  }
}`,
    'json-roundtrip-clone',
  );
  assert.equal(forOfHeaderShadow[0]?.fix, undefined);

  const classShadow = fixesFor(
    context,
    `export function run(items: object[]) {
  class structuredClone {}
  return items.map((item) => JSON.parse(JSON.stringify(item)));
}`,
    'json-roundtrip-clone',
  );
  assert.equal(classShadow[0]?.fix, undefined);

  const catchShadow = fixesFor(
    context,
    `export function run(item: object) {
  try {
    return null;
  } catch (structuredClone) {
    return JSON.parse(JSON.stringify(item));
  }
}`,
    'json-roundtrip-clone',
  );
  assert.equal(catchShadow[0]?.fix, undefined);
});

test('return-newline joins the next line into the return', (context) => {
  const findings = fixesFor(
    context,
    `function labeledBlock() {
  return
  { error: 'Unavailable' }
}
function parenthesized() {
  return
  ({ ok: true });
}`,
    'return-newline',
  );
  assert.equal(findings.length, 2);
  assert.deepEqual(
    findings.map((finding) => requireOnlyChange(finding).after),
    ["return { error: 'Unavailable' };", 'return ({ ok: true });'],
  );
  assert.ok(findings.every((finding) => fixOf(finding).requiresReview));
});

const prismaFiles = {
  'node_modules/@prisma/client/index.d.ts': `export interface StoreDelegate {
  count(args?: object): Promise<number>;
  findFirst(args?: object): Promise<{ id: number } | null>;
}
export declare class PrismaClient { store: StoreDelegate }`,
  'prisma/schema.prisma': 'model Store {\n  id Int @id\n  slug String\n}\n',
};
const prismaHeader = `import { PrismaClient } from '@prisma/client';
declare const prisma: PrismaClient;
declare const where: { slug: string };
`;

test('prisma-count-for-existence uses findFirst selecting the id for each comparison shape', (context) => {
  const cases = [
    [
      '(await prisma.store.count({ where })) > 0',
      'return (await prisma.store.findFirst({ where, select: { id: true } })) !== null;',
    ],
    ['(await prisma.store.count()) === 0', 'return (await prisma.store.findFirst({ select: { id: true } })) === null;'],
    [
      '1 > (await prisma.store.count({ where }))',
      'return (await prisma.store.findFirst({ where, select: { id: true } })) === null;',
    ],
    [
      '(await prisma.store.count({ where })) >= 1',
      'return (await prisma.store.findFirst({ where, select: { id: true } })) !== null;',
    ],
  ];
  for (const [comparison, expected] of cases) {
    const findings = fixesFor(
      context,
      `${prismaHeader}export async function exists() { return ${comparison}; }`,
      'prisma-count-for-existence',
      prismaFiles,
    );
    assert.equal(fixedAfter(findings), `export async function exists() { ${expected} }`);
  }
});

test('prisma-count-for-existence keeps commented empty options manual', (context) => {
  const findings = fixesFor(
    context,
    `${prismaHeader}export async function exists() { return (await prisma.store.count({ /* all stores */ })) > 0; }`,
    'prisma-count-for-existence',
    prismaFiles,
  );
  assert.equal(findings.length, 1);
  assert.equal(findings[0].fix, undefined);
});

test('prisma-count-for-existence keeps parentheses inside a larger expression', (context) => {
  const findings = fixesFor(
    context,
    `${prismaHeader}export async function exists() { return [(await prisma.store.count({ where })) > 0].length; }`,
    'prisma-count-for-existence',
    prismaFiles,
  );
  assert.match(requireText(fixedAfter(findings)), /\[\(await prisma\.store\.findFirst/);
});

test('prisma-count-for-existence stays manual without a known single id field', (context) => {
  const source = `${prismaHeader}export async function exists() { return (await prisma.store.count({ where })) > 0; }`;
  const compoundId = { ...prismaFiles, 'prisma/schema.prisma': 'model Store {\n  a Int\n  b Int\n  @@id([a, b])\n}\n' };
  for (const files of [compoundId, { ...prismaFiles, 'prisma/schema.prisma': '' }]) {
    const findings = fixesFor(context, source, 'prisma-count-for-existence', files);
    assert.equal(findings.length, 1);
    assert.equal(findings[0].fix, undefined);
  }
});

test('prisma-count-for-existence selects a differently named @id field', (context) => {
  const files = { ...prismaFiles, 'prisma/schema.prisma': 'model Store {\n  slug String @id\n}\n' };
  const findings = fixesFor(
    context,
    `${prismaHeader}export async function exists() { return (await prisma.store.count({ where })) > 0; }`,
    'prisma-count-for-existence',
    files,
  );
  assert.match(requireText(fixedAfter(findings)), /select: \{ slug: true \}/);
});

const typeormFiles = {
  'node_modules/typeorm/index.d.ts': `export class Repository<Row> {
  findAndCount(options?: object): Promise<[Row[], number]>;
  findAndCountBy(where: object): Promise<[Row[], number]>;
}
export class SelectQueryBuilder<Row> {
  take(size: number): this;
  getManyAndCount(): Promise<[Row[], number]>;
}`,
};
const typeormHeader = `import { Repository, SelectQueryBuilder } from 'typeorm';
declare const logs: Repository<{ id: number }>;
declare const builder: SelectQueryBuilder<{ id: number }>;
declare const where: { schoolId: number };
`;

test('typeorm-unused-count drops the unused total, including a trailing hole', (context) => {
  const findings = fixesFor(
    context,
    `${typeormHeader}export async function read() {
  const [first] = await logs.findAndCount({ where });
  const [second, ,] = await logs.findAndCountBy(where);
  const [third] = await (builder.take(8).getManyAndCount());
  return [first, second, third];
}`,
    'typeorm-unused-count',
    typeormFiles,
  );
  assert.deepEqual(
    findings.map((finding) => requireOnlyChange(finding).after),
    [
      'const first = await logs.find({ where });',
      'const second = await logs.findBy(where);',
      'const third = await (builder.take(8).getMany());',
    ],
  );
});

test('typeorm-unused-count keeps a typed destructuring manual', (context) => {
  const findings = fixesFor(
    context,
    `${typeormHeader}export async function read() {
  const [rows]: [{ id: number }[], number] = await logs.findAndCount({ where });
  return rows;
}`,
    'typeorm-unused-count',
    typeormFiles,
  );
  assert.equal(findings.length, 1);
  assert.equal(findings[0].fix, undefined);
});
