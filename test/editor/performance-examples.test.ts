import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import { exampleFor } from '../../lib/editor/performance-examples.js';
import { exampleFor as reliabilityExampleFor } from '../../lib/editor/reliability-examples.js';
import type { FixExample } from '../../lib/editor/types/fix-example.js';
import { rubyModelEvidenceRule } from '../../lib/performance/polyglot.js';
import { packageRoot } from '../../lib/shared/package-root.js';
import { attachExample } from '../../lib/shared/reporting/finding-text.js';
import { polyglotRules as performanceRules } from '../../lib/shared/rules/performance/rule-ids.js';
import { polyglotRules as reliabilityRules } from '../../lib/shared/rules/reliability/rule-ids.js';
import type { Finding } from '../../lib/shared/types.js';

const root = packageRoot;

// Findings built from query plans and traces are not part of the source-rule list.
const planAndTraceRules = [
  'duplicate-key-read',
  'repeated-db-span',
  'redis-keys-scan',
  'redis-repeated-read',
  'pg-sequential-scan',
  'pg-disk-sort',
  'pg-deep-offset',
  'mongo-collection-scan',
  'mongo-disk-sort',
  'mongo-deep-skip',
];

// An example the test expects the editor to offer.
function exampleOf(ruleId: string, languageId: string, message?: string): FixExample {
  const example = exampleFor(ruleId, languageId, message);
  assert.ok(example, ruleId + ' has no example');
  return example;
}

function parseDiagnostics(code: string, language: string) {
  const kinds: Record<string, readonly [string, ts.ScriptKind]> = {
    tsx: ['snippet.tsx', ts.ScriptKind.TSX],
    typescript: ['snippet.ts', ts.ScriptKind.TS],
  };
  const [fileName, scriptKind] = kinds[language] ?? ['snippet.js', ts.ScriptKind.JS];
  const { parseDiagnostics } = ts.createSourceFile(fileName, code, ts.ScriptTarget.Latest, true, scriptKind);
  assert.ok(parseDiagnostics);
  return parseDiagnostics;
}

test('each CLI source rule has a syntactically valid hover example', async () => {
  const { sourceRules } = await import('../../lib/shared/rules/performance/rule-ids.js');
  const reliability = await import('../../lib/shared/rules/reliability/rule-ids.js');
  assert.ok(sourceRules.length > 0);
  for (const id of [...sourceRules, ...reliability.sourceRules]) {
    const example = reliabilityExampleFor(id, 'javascript');
    assert.ok(example, id + ' has no example');
    const { code, language } = example;
    assert.ok(code.length, id);
    if (language === 'sql') continue;
    // Frontend rules show JSX or decorators, so their examples are tsx or typescript; the rest stay
    // plain JavaScript.
    assert.ok(['javascript', 'tsx', 'typescript'].includes(language), id);
    assert.deepEqual(parseDiagnostics(code, language), [], id);
  }
});

test('every known rule and every plan or trace rule has a compact example', async () => {
  const { knownRules } = await import('../../lib/shared/rules/performance/rule-ids.js');
  const { sourceRules } = await import('../../lib/shared/rules/reliability/rule-ids.js');
  for (const id of [...knownRules, ...sourceRules, ...planAndTraceRules]) {
    // The reliability examples fall back to the performance ones, so they cover both pillars.
    const example = reliabilityExampleFor(id, 'typescript');
    assert.ok(example?.code, id + ' has no example');
    assert.ok(example.code.split(String.fromCharCode(10)).length <= 6, id + ' example is longer than six lines');
  }
});

test('promise callback rules have distinct before and after examples for JavaScript and TypeScript', () => {
  for (const id of ['async-array-predicate', 'async-promise-executor']) {
    for (const language of ['javascript', 'typescript']) {
      const example = reliabilityExampleFor(id, language);
      assert.ok(example?.before && example.note, id);
      assert.equal(example.language, language, id);
      assert.notEqual(example.before, example.code, id);
      assert.deepEqual(parseDiagnostics(example.before, language), [], id);
      assert.deepEqual(parseDiagnostics(example.code, language), [], id);
    }
  }
});

test('plan, trace, index and migration examples show a before and an after that parse', async () => {
  const { indexRules, databaseRules } = await import('../../lib/shared/rules/performance/rule-ids.js');
  const { migrationRules, contractRules } = await import('../../lib/shared/rules/reliability/rule-ids.js');
  const standalone = [
    ...indexRules,
    ...migrationRules,
    ...contractRules,
    ...databaseRules,
    ...planAndTraceRules,
    'redis-command-in-loop',
    'password-hash-sync-in-async',
  ];
  for (const id of standalone) {
    const { before, code, language, note } = exampleOf(id, 'typescript');
    assert.ok(before, id + ' has no before');
    assert.ok(note, id + ' has no note');
    assert.ok(before.split(String.fromCharCode(10)).length <= 6 && note.length > 0, id);
    assert.notEqual(before, code, id);
    if (['javascript', 'tsx', 'typescript'].includes(language)) {
      assert.deepEqual(parseDiagnostics(before, language), [], id + ' before');
      assert.deepEqual(parseDiagnostics(code, language), [], id);
    }
  }
});

for (const [checker, rules, lookup] of [
  ['performance', performanceRules, exampleFor],
  ['reliability', reliabilityRules, reliabilityExampleFor],
] as const) {
  test(`each ${checker} polyglot match gets an example for its language`, () => {
    const ids: string[] = [];
    const directory = path.join(root, 'polyglot', checker, 'rules');
    for (const name of fs.readdirSync(directory)) {
      if (!name.endsWith('.yml') || name === 'input.yml') continue;
      const language = path.basename(name, '.yml');
      const source = fs.readFileSync(path.join(directory, name), 'utf8');
      for (const match of source.matchAll(/^id: (.+)$/gm)) {
        const ruleId = match[1].trim();
        if (ruleId === rubyModelEvidenceRule) continue;
        ids.push(ruleId);
        const example = lookup(ruleId, language);
        assert.equal(example?.language, language, ruleId);
        assert.ok(example?.code.trim() && example.note?.trim(), ruleId);
        assert.equal(lookup(ruleId, 'javascript'), undefined, ruleId);
      }
    }
    assert.deepEqual(ids.sort(), [...rules].sort());
  });
}

test('polyglot reports include examples for PHP, Ruby and both Kotlin extensions', () => {
  for (const [file, ruleId, language] of [
    ['orders.php', 'php-eloquent-query-in-loop', 'php'],
    ['orders.rb', 'ruby-active-record-query-in-loop', 'ruby'],
    ['worker.kt', 'kotlin-run-blocking-in-suspend', 'kotlin'],
    ['worker.kts', 'kotlin-run-blocking-in-suspend', 'kotlin'],
  ]) {
    const finding: Finding = { file, ruleId, message: '' };
    attachExample(finding);
    const expected = reliabilityExampleFor(ruleId, language);
    assert.ok(expected, file);
    assert.deepEqual(finding.example, { language, code: expected.code, note: expected.note }, file);
  }
});

test('specializes the suggested operation to the finding and ignores unrelated IDs', () => {
  assert.match(
    exampleOf('promise-combinator-serial-await', 'typescript', 'Promise.allSettled').code,
    /Promise\.allSettled/,
  );
  assert.match(exampleOf('numeric-sort-for-extreme', 'typescriptreact', 'maximum').code, /value > extreme/);
  assert.match(
    exampleOf('orm-count-materialization', 'javascriptreact', 'Consider Model.countDocuments()').code,
    /countDocuments\(filter\)/,
  );
  assert.match(exampleOf('orm-query-in-loop', 'typescript', 'Mongoose Model.find').code, /\$in/);
  assert.match(
    exampleOf('pool-created-per-request-or-item', 'javascript', 'redis.createClient').code,
    /redis\.connect\(/,
  );
  assert.equal(exampleFor('toString', 'typescript'), undefined);
  assert.equal(exampleFor('pg-query-in-loop', 'go'), undefined);
});

test('write diagnostics show a write and batch reads preserve an authorization filter', () => {
  const fsWrite = exampleOf('node-sync-fs-in-async', 'typescript', 'fs.writeFileSync blocks the event loop');
  assert.match(fsWrite.code, /await writeFile\(filename, contents, options\)/);
  for (const [method, replacement] of [
    ['create', 'createMany'],
    ['update', 'updateMany'],
    ['delete', 'deleteMany'],
    ['upsert', 'upsert'],
  ]) {
    const write = exampleOf('prisma-query-in-loop', 'typescript', 'Prisma ' + method + '() is called per iteration.');
    assert.ok(write.code.includes('.' + replacement + '('));
    assert.doesNotMatch(write.code, /findMany/);
  }
  for (const orm of ['TypeORM', 'Sequelize', 'Mongoose', 'Knex', 'Kysely']) {
    assert.match(
      exampleOf('orm-query-in-loop', 'typescript', orm + '.findOne()').code,
      /scope|authorizedOrganizationId/,
    );
  }
});

test('Node file I/O rules have distinct before and after examples with review notes', () => {
  for (const id of ['discarded-file-write-count', 'same-file-stream-truncation']) {
    for (const language of ['javascript', 'typescript']) {
      const example = reliabilityExampleFor(id, language);
      assert.ok(example?.before && example.note, id);
      assert.equal(example.language, language, id);
      assert.notEqual(example.before, example.code, id);
      assert.deepEqual(parseDiagnostics(example.before, language), [], id);
      assert.deepEqual(parseDiagnostics(example.code, language), [], id);
    }
  }
});

test('native array operations have valid examples and review notes', () => {
  for (const id of ['array-shift-in-fifo-drain', 'numeric-array-default-sort']) {
    for (const language of ['javascript', 'typescript']) {
      const example = exampleOf(id, language);
      assert.equal(example.language, language, id);
      assert.ok(example.note, id);
      assert.deepEqual(parseDiagnostics(example.code, language), [], id);
    }
  }
});

test('the Mongoose conversion example warns about redactions even when copied without its note', () => {
  const example = exampleOf('mongoose-hydrate-for-to-object', 'javascript');
  const [warning, query] = example.code.split('\n');
  assert.match(warning, /schema and plugin redactions/);
  assert.match(query, /\.lean\(/);
  assert.match(example.note ?? '', /schema and plugin redactions/);
});
