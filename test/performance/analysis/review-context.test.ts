import assert from 'node:assert/strict';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import { lint, withProgram } from '../helpers.js';
import type { FileMap } from '../../types/project-files.js';
import { findSourceFile } from '../../types/source-files.js';
import { sourceFileAt } from '../../types/schema-lookups.js';
import * as performanceAnalyzeModule from '../../../lib/performance/analyze.js';
import { repeatedReviewContext } from '../../../lib/performance/analysis/review-context.js';
import { createTestWriteClassifier, testWriteContext } from '../../../lib/shared/reporting/test-writes.js';
import { loadSyntax } from '../../../lib/shared/analysis/compiler.js';
import * as securityAnalyzeModule from '../../../lib/security/analyze.js';
import { packagePath } from '../../../lib/shared/package-root.js';

const { analyzeFile } = performanceAnalyzeModule;

test('context requires bounded seed data, timed polling or an actual benchmark entry', () => {
  const fixtures = {
    'node_modules/typeorm/index.d.ts': 'export class Repository<T> { findBy(where: object): Promise<T[]>; }',
    'models.ts': 'export const catalogue = [{id:1},{id:2}];',
    'seeds/setup.ts': `import {Repository} from 'typeorm'; import {catalogue} from '../models';
       declare const repo: Repository<object>, input: {id:number}[];
       async function load() {
         for (const record of catalogue) await repo.findBy({id:record.id});
         for (const record of input) await repo.findBy({id:record.id});
       }`,
    'service.spec.ts': `async function check(keys: number[], id: number) {
       for(let index=0;index<30;index++){if(keys.includes(id))return;await new Promise((done)=>setTimeout(done,500));}
       for(let index=0;index<30;index++){if(keys.includes(id))return;}
     }`,
    'model-benchmark.ts': `declare const input:string, list:number[]; const keys:number[]=JSON.parse(input);
       function benchmark() { const filtered=list.filter(id=>keys.includes(id)); process.exit(0); }
       void benchmark();
       export function runtime() { return list.filter(id=>keys.includes(id)); }`,
  };
  withProgram('', fixtures, (program: ProgramAdapter) => {
    const expectedReasons: [string, boolean[]][] = [
      // A seed is contextual either way; only the small literal catalogue has its own reason.
      ['seeds/setup.ts', [true, true]],
      // A test source is contextual either way; only the timed poll has its own reason.
      ['service.spec.ts', [true, true]],
      ['model-benchmark.ts', [true, false]],
    ];
    for (const [filename, expected] of expectedReasons) {
      const file = findSourceFile(program, (item) => item.fileName.replaceAll('\\', '/').endsWith('/' + filename));
      assert.deepEqual(
        analyzeFile(program, file).map((finding) => Boolean(finding.contextualReason)),
        expected,
        filename,
      );
    }
    const spec = findSourceFile(program, (item) => item.fileName.endsWith('service.spec.ts'));
    assert.match(analyzeFile(program, spec)[0].contextualReason ?? '', /polls with a timer/);
    assert.doesNotMatch(analyzeFile(program, spec)[1].contextualReason ?? '', /polls with a timer/);
  });
});

test('a review applies to one advisory rule on the next physical line', () => {
  const source = [
    "import { readFileSync as read } from 'node:fs';",
    'export async function handle() {',
    '  // loadwise-reviewed node-sync-fs-in-async -- Offline snapshot written once.',
    '  read("one");',
    '  read("two");',
    '  // loadwise-reviewed unrelated-rule -- Other review.',
    '  read("three");',
    '  // loadwise-reviewed node-sync-fs-in-async',
    '  read("four");',
    '  /*',
    '  // loadwise-reviewed node-sync-fs-in-async -- Inside a block comment.',
    '  */ read("five");',
    '  const text = `',
    '  // loadwise-reviewed node-sync-fs-in-async -- Inside a template.',
    '  ${read("six")}`;',
    '}',
  ].join('\r\n');
  const findings = lint(source);
  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, contextualReason]),
    [
      [4, 'Reviewed in source: Offline snapshot written once.'],
      [5, undefined],
      [7, undefined],
      [9, undefined],
      [12, undefined],
      [15, undefined],
    ],
  );
});

test('only the loadwise-reviewed spelling dismisses a finding', () => {
  const source = [
    "import { readFileSync as read } from 'node:fs';",
    'export async function handle() {',
    '  // loadwise-reviewed node-sync-fs-in-async -- Current directive name.',
    '  read("one");',
    '  // retired-reviewed node-sync-fs-in-async -- Retired directive name.',
    '  read("two");',
    '}',
  ].join('\n');
  assert.deepEqual(
    lint(source).map(({ line, contextualReason }) => [line, contextualReason]),
    [
      [4, 'Reviewed in source: Current directive name.'],
      [6, undefined],
    ],
  );
});

test('a source review cannot lower a transaction contract', () => {
  const findings = lint(
    [
      "import { Pool } from 'pg';",
      'const pool = new Pool();',
      '// loadwise-reviewed pg-transaction-on-pool -- This annotation cannot waive the contract.',
      "pool.query('BEGIN');",
    ].join('\n'),
    { 'node_modules/pg/index.d.ts': 'export class Pool { query(text: string): Promise<unknown> }' },
  );
  assert.deepEqual(
    findings.map(({ ruleId, contextualReason }) => [ruleId, contextualReason]),
    [['pg-transaction-on-pool', undefined]],
  );
});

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
  const testParent = path.join(directory, 'tests');
  const checkout = path.join(testParent, 'checkout');
  fs.mkdirSync(checkout, { recursive: true });
  const manifest = path.join(checkout, 'package.json');
  fs.writeFileSync(manifest, '{}');
  const classify = createTestWriteClassifier();
  assert.equal(classify(path.join(checkout, 'src', 'service.ts'), 'drizzle-unfiltered-write'), undefined);
  assert.ok(classify(path.join(checkout, 'test', 'setup.ts'), 'drizzle-unfiltered-write'));
});

import * as contextHelpers from '../helpers.js';
import type { ProgramAdapter } from '../../../lib/shared/types.js';
import fs from 'node:fs';
import path from 'node:path';
const pgDeclaration = `export class Pool { query(text: string, values?: unknown[]): Promise<{ rows: unknown[] }> }`;
const prismaFiles = {
  'node_modules/@prisma/client/index.d.ts': "export * from '.prisma/client';",
  'node_modules/.prisma/client/index.d.ts':
    'export interface UserDelegate { findMany(options?: object): Promise<{ id: number }[]> }\n' +
    'export declare class PrismaClient { user: UserDelegate }',
};
const perItemSource = `import { Pool } from 'pg';
  declare const pool: Pool; declare const ids: number[], column: string;
  export async function load() {
    for (const id of ids) await pool.query('SELECT 1 WHERE id = $1', [id]);
    await pool.query('SELECT ' + column + ' FROM t');
  }`;

// Performance and security rules both, since pg-dynamic-query-text moved to security with its
// review reasons.
function contextualReasons(fileName: string, source: string, files: FileMap, ruleIds: readonly string[]) {
  const analyzers = [performanceAnalyzeModule, securityAnalyzeModule];
  return contextHelpers.withProgram('export {};', { [fileName]: source, ...files }, (program: ProgramAdapter) =>
    analyzers
      .flatMap(({ analyzeFile }) =>
        analyzeFile(program, sourceFileAt(program, packagePath('test/performance/virtual-project', fileName))),
      )
      .filter((finding) => ruleIds.includes(finding.ruleId))
      .map((finding) => [finding.ruleId, Boolean(finding.contextualReason)]),
  );
}

test('per-item query and dynamic SQL findings are contextual in tests, seeds and benchmarks only', () => {
  const files = { 'node_modules/pg/index.d.ts': pgDeclaration };
  const rules = ['pg-query-in-loop', 'pg-dynamic-query-text'];
  const perItemCases: [string, boolean][] = [
    ['service.ts', false],
    ['src/testing/service.ts', false],
    ['tests/helpers/db.ts', true],
    ['__tests__/db.ts', true],
    ['users.spec.ts', true],
    ['seeder/users.ts', true],
    ['db/rich-data/users.ts', true],
    ['users.seed.ts', true],
    ['bench/users.ts', true],
    ['users.benchmark.ts', true],
  ];
  for (const [fileName, contextual] of perItemCases) {
    assert.deepEqual(
      contextualReasons(fileName, perItemSource, files, rules),
      rules.map((ruleId) => [ruleId, contextual]),
      fileName,
    );
  }
});

test('Prisma per-item queries are contextual in seed sources', () => {
  const source = `import { PrismaClient } from '@prisma/client';
    declare const prisma: PrismaClient, ids: number[];
    export async function seed() { for (const id of ids) await prisma.user.findMany({ where: { id } }); }`;
  const files = prismaFiles;
  assert.deepEqual(contextualReasons('seeder/run.ts', source, files, ['prisma-query-in-loop']), [
    ['prisma-query-in-loop', true],
  ]);
  assert.deepEqual(contextualReasons('service.ts', source, files, ['prisma-query-in-loop']), [
    ['prisma-query-in-loop', false],
  ]);
});

test('seed and test helper files make blocking calls contextual even inside a loop', () => {
  const source = `import { readFileSync } from 'node:fs';
    export async function load(names: string[]) { for (const name of names) readFileSync(name); }`;
  assert.deepEqual(contextualReasons('service.ts', source, {}, ['node-sync-fs-in-async']), [
    ['node-sync-fs-in-async', false],
  ]);
  for (const fileName of ['rich-account.seed.ts', 'seeder/users.ts', 'tests/helpers/load.ts']) {
    assert.deepEqual(
      contextualReasons(fileName, source, {}, ['node-sync-fs-in-async']),
      [['node-sync-fs-in-async', true]],
      fileName,
    );
  }
});

test('a project that itself lives under a test directory keeps its sources visible', (context) => {
  const directory = tempDirectory(context, 'loadwise-review-');
  const checkout = path.join(directory, 'tests', 'checkout');
  fs.mkdirSync(path.join(checkout, 'src'), { recursive: true });
  const manifest = path.join(checkout, 'package.json');
  fs.writeFileSync(manifest, '{}');
  const ts = loadSyntax();
  const reason = (file: string) => {
    const source = ts.createSourceFile(file, 'hashSync();', ts.ScriptTarget.Latest, true);
    return repeatedReviewContext(source, 'node-sync-fs-in-async', ts.createProgram([], {}).getTypeChecker(), source);
  };
  assert.equal(reason(path.join(checkout, 'src', 'service.ts')), undefined);
  assert.ok(reason(path.join(checkout, 'test', 'helper.ts')));
});

test('a project that itself lives under a bench folder keeps its per-item queries on the request path', (context) => {
  const directory = tempDirectory(context, 'loadwise-review-');
  const checkout = path.join(directory, 'bench', 'app');
  fs.mkdirSync(path.join(checkout, 'src'), { recursive: true });
  fs.writeFileSync(path.join(checkout, 'package.json'), '{}');
  const ts = loadSyntax();
  const reason = (file: string) => {
    const source = ts.createSourceFile(file, 'pool.query();', ts.ScriptTarget.Latest, true);
    return repeatedReviewContext(source, 'pg-query-in-loop', ts.createProgram([], {}).getTypeChecker(), source);
  };
  assert.equal(reason(path.join(checkout, 'src', 'users.ts')), undefined);
  assert.match(reason(path.join(checkout, 'bench', 'run.ts')) ?? '', /in a benchmark/);
});

test('seed, script and tooling sources are contextual for every request-path-only rule', (context) => {
  const directory = tempDirectory(context, 'loadwise-setup-');
  fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  const ts = loadSyntax();
  const reason = (file: string, ruleId: string) => {
    const source = ts.createSourceFile(path.join(directory, file), 'run();', ts.ScriptTarget.Latest, true);
    return repeatedReviewContext(source, ruleId, ts.createProgram([], {}).getTypeChecker(), source);
  };
  const rules = [
    'orm-query-in-loop',
    'prisma-query-in-loop',
    'serial-awaits-in-literal',
    'redis-keys-command',
    'index-missing-order',
    'index-missing-filter',
    'password-hash-pure-js',
    'service-query-in-loop',
    'queue-add-in-loop',
    'typeorm-transaction-in-loop',
    'external-call-in-transaction',
    'http-call-without-timeout',
  ];
  for (const ruleId of rules) {
    for (const file of [
      'prisma/seed.ts',
      'seeds/bootstrap.ts',
      'scripts/backfill.ts',
      'src/database/scripts/fix.ts',
      'users.seed.ts',
      'src/users.spec.ts',
    ]) {
      assert.ok(reason(file, ruleId), `${ruleId} ${file}`);
    }
    assert.equal(reason('src/users.service.ts', ruleId), undefined, ruleId);
  }
});

test('a standalone entry point or a database run script is operator tooling wherever it lives', (context) => {
  const directory = tempDirectory(context, 'loadwise-entry-');
  fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  const ts = loadSyntax();
  const reason = (file: string, text: string) => {
    const source = ts.createSourceFile(path.join(directory, file), text, ts.ScriptTarget.Latest, true);
    return repeatedReviewContext(source, 'service-query-in-loop', ts.createProgram([], {}).getTypeChecker(), source);
  };
  const library = 'export async function run() { return 1; }';
  const exitingMain = 'async function main() { await work(); }\nmain().catch(() => { process.exitCode = 1; });';
  const guardedMain = 'async function main() { await work(); }\nif (require.main === module) void main();';
  assert.match(reason('src/billing/backfill.ts', exitingMain) ?? '', /standalone entry points/);
  assert.match(reason('src/billing/backfill.ts', guardedMain) ?? '', /standalone entry points/);
  assert.ok(reason('src/database/run-balance-conversion.ts', library));
  assert.ok(reason('src/database/tools/reindex.cli.ts', library));
  assert.equal(reason('src/billing/backfill.ts', library), undefined);
  assert.equal(reason('src/billing/run-report.ts', library), undefined);
  // A guarded entry point that also exports, ESM or CommonJS, is imported by other code too.
  for (const exported of [
    'export { main };',
    'module.exports = { main };',
    'module.exports.main = main;',
    'exports.main = main;',
  ])
    assert.equal(
      reason(
        'src/billing/backfill.js',
        `${guardedMain}
${exported}`,
      ),
      undefined,
      exported,
    );
});

test('analyzeFile reads compiler options consistently with or without a policy argument', () => {
  const ts = loadSyntax();
  const source = [
    'export function processItems(items: string[], target: string | null) {',
    '  const out: string[] = [];',
    '  for (const item of items) {',
    '    if (target !== null && item === target) out.push(item);',
    '  }',
    '  return out;',
    '}',
  ].join('\n');
  for (const options of [
    { strict: true, verbatimModuleSyntax: true, noEmit: true },
    { strict: true, strictNullChecks: false, verbatimModuleSyntax: false, noEmit: true },
  ]) {
    const host = ts.createCompilerHost(options);
    const originalGetSourceFile = host.getSourceFile.bind(host);
    const fileName = path.resolve('virtual-analyze-file-options.ts');
    host.getSourceFile = (name, languageVersion, ...rest) =>
      path.resolve(name) === fileName
        ? ts.createSourceFile(fileName, source, languageVersion, true)
        : originalGetSourceFile(name, languageVersion, ...rest);
    const program = ts.createProgram([fileName], options, host);
    const sf = program.getSourceFile(fileName);
    assert.ok(sf);
    const withoutPolicy = performanceAnalyzeModule.analyzeFile(program, sf);
    const withEmptyPolicy = performanceAnalyzeModule.analyzeFile(program, sf, {
      fireAndForget: [],
    });
    assert.deepEqual(withoutPolicy, withEmptyPolicy);
  }
});
