import assert from 'node:assert/strict';
import test from 'node:test';
import { lint } from '../helpers.js';
import { nativeAvailable, runOnNativeEngine } from '../index-rules-fixtures.js';
import type { Finding } from '../../../lib/shared/types.js';
import { lineOf } from '../../types/finding-fix.js';

const onNativeEngine = process.env.PERF_CHECK_TEST_NATIVE === '1';

const files = {
  'node_modules/typeorm/index.d.ts':
    'export class Repository<T> { findOne(options: object): Promise<T | null>; findOneBy(where: object): Promise<T | null>; existsBy(where: object): Promise<boolean>; }',
};
const header = `import { Repository } from 'typeorm';
declare const repo: Repository<{ id: number; prevId: number; parentId: number }>;
declare const ids: number[];
`;

function reportedLines(body: string) {
  const source = header + body;
  const headerLines = header.split('\n').length - 1;
  return lint(source, files)
    .filter((finding: Finding) => finding.ruleId === 'orm-query-in-loop')
    .map((finding: Finding) => lineOf(finding) - headerLines);
}

test('a cursor assigned from a query that reads the cursor is a chain walk', () => {
  assert.deepEqual(
    reportedLines(`async function walk() {
  let cursor = await repo.findOneBy({ id: 1 });
  while (cursor) {
    cursor = await repo.findOne({ where: { id: cursor.prevId } });
  }
}`),
    [],
  );
});

test('an assignment that never reads its target is still a per-iteration query', () => {
  assert.deepEqual(
    reportedLines(`async function poll() {
  let row = await repo.findOneBy({ id: 1 });
  while (row) {
    row = await repo.findOneBy({ id: 2 });
  }
}`),
    [4],
  );
});

test('a boolean continuation flag or a cursor advanced in the incrementor controls the next pass', () => {
  assert.deepEqual(
    reportedLines(`async function drain() {
  let hasMore = true;
  while (hasMore) { hasMore = await repo.existsBy({ ready: true }); }
  for (; hasMore; hasMore = await repo.existsBy({ ready: true })) {}
  for (let cursor = await repo.findOneBy({ id: 1 }); cursor; cursor = await repo.findOneBy({ id: cursor.prevId })) {}
  for (let i = 0; i < ids.length; i++) hasMore = await repo.existsBy({ id: ids[i] });
}`),
    [6],
  );
});

test('a per-item query in a for-of loop stays reported next to a nested chain walk', () => {
  assert.deepEqual(
    reportedLines(`async function ancestors() {
  for (const id of ids) {
    let node = await repo.findOneBy({ id });
    while (node && node.parentId) {
      node = await repo.findOneBy({ id: node.parentId });
    }
  }
}`),
    [3],
  );
});

test('a per-item query inside the walking loop is reported while the walk step is skipped', () => {
  assert.deepEqual(
    reportedLines(`async function audit() {
  for (const id of ids) {
    let node: { parentId: number } | null = { parentId: id };
    do {
      await repo.findOneBy({ id });
      node = await repo.findOneBy({ id: node.parentId });
    } while (node);
  }
}`),
    [5],
  );
});

test('a destructuring with a skipped element does not stop the loop analysis', () => {
  const source = `${header}async function loadRow(id: number): Promise<[number, { id: number } | null, number]> {
  return [id, await repo.findOneBy({ id }), id];
}
export async function run() {
  for (let index = 0; index < ids.length; index++) {
    const [first, , third] = await loadRow(ids[index]);
    console.log(first, third);
  }
}`;
  const findings = lint(source, files).filter((finding: Finding) => finding.ruleId === 'service-query-in-loop');
  assert.equal(findings.length, 1);
});

test('the skipped-element case on the TypeScript 7 engine', { skip: onNativeEngine || !nativeAvailable() }, () => {
  const result = runOnNativeEngine(import.meta.filename);
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.match(result.stdout, /# pass [1-9]d*/);
});

function loopBody(forOfLine: string) {
  return `export async function run() {
  while (true) {
    const rows = await repo.findOneBy({ id: 1 });
${forOfLine}
      console.log(rows);
    }
    if (!rows) break;
  }
}`;
}

function reportedFindings(body: string) {
  return lint(header + body, files).filter((finding: Finding) => finding.ruleId === 'orm-query-in-loop');
}

test('an empty for-of declaration list in a result-dependent loop is analysed as result-driven without throwing', () => {
  const findings = reportedFindings(loopBody('    for (const of rows) {'));
  assert.deepEqual(findings, []);
});

test('a for-of single binding over the result is treated as result-driven', () => {
  const findings = reportedFindings(loopBody('    for (const row of rows) {'));
  assert.deepEqual(findings, []);
});

test('a for-of destructured binding over the result is treated as result-driven', () => {
  const findings = reportedFindings(loopBody('    for (const { id } of rows) {'));
  assert.deepEqual(findings, []);
});

test('a member cursor written from the fetched row is a chain walk while an unrelated member stays per-iteration', () => {
  assert.deepEqual(
    reportedLines(`async function walk(state: { next: number | null; count: number }) {
  while (state.next) {
    const row = await repo.findOne({ where: { id: state.next } });
    state.next = row ? row.prevId : null;
  }
  for (const id of ids) {
    await repo.findOneBy({ id });
  }
  while (state.count > 0) {
    const row = await repo.findOne({ where: { id: state.next } });
    state.next = row ? row.prevId : null;
  }
}`),
    [7, 10],
  );
});

test('a member cursor assigned directly from a query that reads it is a chain walk', () => {
  assert.deepEqual(
    reportedLines(`async function walk(state: { next: number | null }) {
  while (state.next) {
    state.next = await repo.findOne({ where: { id: state.next } });
  }
}`),
    [],
  );
  assert.deepEqual(
    reportedLines(`async function poll(state: { next: number | null }) {
  while (state.next) {
    state.next = await repo.findOne({ where: { id: 2 } });
  }
}`),
    [3],
  );
});

test('a destructured member cursor written from the query result is a chain walk', () => {
  assert.deepEqual(
    reportedLines(`async function walk(state: { next: number | null }) {
  while (state.next) {
    const row = await repo.findOne({ where: { id: state.next } });
    ({ next: state.next } = { next: row ? row.prevId : null });
  }
}`),
    [],
  );
});
