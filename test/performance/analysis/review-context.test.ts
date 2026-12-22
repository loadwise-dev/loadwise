import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import { createTestWriteClassifier, testWriteContext } from '../../../lib/shared/reporting/test-writes.js';
import { withReviewFirstOptIn } from '../../shared/show-review-first.js';
import { scanDirectory } from '../cli/scan-project.js';

test('only test write advisories receive an automatic test-path context', () => {
  for (const file of [
    'service.spec.ts',
    'src/model.test.mts',
    'test/integration/setup.ts',
    'src\\__tests__\\setup.js',
  ]) {
    assert.ok(testWriteContext(file, 'prisma-dependent-writes'));
    assert.ok(testWriteContext(file, 'drizzle-unfiltered-write'));
    assert.equal(testWriteContext(file, 'pg-transaction-on-pool'), undefined);
  }
  for (const file of ['src/contest/setup.ts', 'src/testing-service.ts', 'src/testimonials.js']) {
    assert.equal(testWriteContext(file, 'drizzle-unfiltered-write'), undefined);
  }
});

test('test-directory context is relative to the owning package, independently of invocation directory', (context) => {
  const directory = tempDirectory(context, 'loadwise-review-');
  const checkout = path.join(directory, 'tests', 'checkout');
  fs.mkdirSync(checkout, { recursive: true });
  fs.writeFileSync(path.join(checkout, 'package.json'), '{}');
  const classify = createTestWriteClassifier();
  assert.equal(classify(path.join(checkout, 'src', 'service.ts'), 'drizzle-unfiltered-write'), undefined);
  assert.ok(classify(path.join(checkout, 'test', 'setup.ts'), 'drizzle-unfiltered-write'));
});

const perItemQuery = `import { Pool } from 'pg';
declare const pool: Pool;
export async function load(ids: number[]) {
  for (const id of ids) await pool.query('SELECT 1 WHERE id = $1', [id]);
}`;
const exitingMain = 'async function main() { await work(); }\nmain().catch(() => { process.exitCode = 1; });';
const guardedMain = 'async function main() { await work(); }\nif (require.main === module) void main();';
// A standalone entry point exports nothing, so its query function is not exported.
const entryPoint = (main: string) =>
  `${perItemQuery.replace('export async', 'async')}\ndeclare function work(): Promise<void>;\n${main}`;

// The reason each file's per-item query is expected to carry; null keeps it on the request path.
const expected: Record<string, [string, RegExp | null]> = {
  'src/users.ts': [perItemQuery, null],
  'bench/run.ts': [perItemQuery, /in a benchmark/],
  'test/helper.ts': [perItemQuery, /in a test source/],
  'prisma/seed.ts': [perItemQuery, /seed or demo-data/],
  'seeds/bootstrap.ts': [perItemQuery, /seed or demo-data/],
  'users.seed.ts': [perItemQuery, /seed or demo-data/],
  'src/users.spec.ts': [perItemQuery, /in a test source/],
  'scripts/backfill.ts': [perItemQuery, /operator tooling/],
  'src/database/scripts/fix.ts': [perItemQuery, /operator tooling/],
  'src/database/run-balance-conversion.ts': [perItemQuery, /operator tooling/],
  'src/database/tools/reindex.cli.ts': [perItemQuery, /operator tooling/],
  'src/billing/exiting.ts': [entryPoint(exitingMain), /standalone entry points/],
  'src/billing/guarded.ts': [entryPoint(guardedMain), /standalone entry points/],
  'src/billing/run-report.ts': [perItemQuery, null],
  'src/billing/named.ts': [entryPoint(`${guardedMain}\nexport { main };`), null],
  'src/billing/assigned.ts': [entryPoint(`${guardedMain}\nmodule.exports = { main };`), null],
  'src/billing/member.ts': [entryPoint(`${guardedMain}\nmodule.exports.main = main;`), null],
  'src/billing/short.ts': [entryPoint(`${guardedMain}\nexports.main = main;`), null],
};

test('a project below test and bench folders keeps its request path, and setup or tooling files are contextual', (context) => {
  const project = path.join(tempDirectory(context, 'loadwise-review-'), 'tests', 'bench', 'app');
  const files = {
    'package.json': '{}',
    'tsconfig.json': JSON.stringify({ compilerOptions: { target: 'ES2022', types: [] }, include: ['**/*.ts'] }),
    'node_modules/pg/index.d.ts': 'export class Pool { query(text: string, values?: unknown[]): Promise<unknown> }',
    ...Object.fromEntries(Object.entries(expected).map(([file, [source]]) => [file, source])),
  };
  for (const [name, contents] of Object.entries(withReviewFirstOptIn(files))) {
    fs.mkdirSync(path.dirname(path.join(project, name)), { recursive: true });
    fs.writeFileSync(path.join(project, name), contents);
  }
  const findings = scanDirectory(project).filter((finding) => finding.ruleId === 'pg-query-in-loop');
  assert.equal(findings.length, Object.keys(expected).length);
  for (const [file, [, reason]] of Object.entries(expected)) {
    const finding = findings.find((candidate) => candidate.file?.replaceAll('\\', '/') === file);
    assert.ok(finding, file);
    if (reason) assert.match(finding.contextualReason ?? '', reason, file);
    else assert.equal(finding.contextualReason, undefined, file);
  }
});
