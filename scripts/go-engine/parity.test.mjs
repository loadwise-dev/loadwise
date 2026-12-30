import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import { invalidInputs, statementTexts } from '../../engine/internal/pgquery/parity/inputs.mjs';
import { compareDumps, parseArguments } from './yaml-parity.mjs';

test('PostgreSQL parity splits one BOM-stripped read per migration', (context) => {
  const sql = 'select 1;'.repeat(1024);
  const reads = context.mock.method(fs, 'readFileSync', () => '\ufeff' + sql);
  const statements = statementTexts(['first.sql', 'second.sql'], (source) => {
    assert.equal(source, sql);
    return Array.from(source.matchAll(/[^;]+;/g), (match) => ({
      start: match.index,
      end: match.index + match[0].length,
    }));
  });
  assert.equal(reads.mock.callCount(), 2);
  assert.equal(statements.length, 2048);
  assert.ok(statements.every((statement) => statement === 'select 1;'));
});

test('mutation sampling reaches every statement even when its count divides the number of mutations', () => {
  const inputs = ['select 1;', 'select 2;'];
  const rejectTypo = (query) => (query.startsWith('SELEC ') ? { error: 'typo' } : {});
  const selected = invalidInputs(inputs, 2, rejectTypo);
  assert.deepEqual([...selected].sort(), ['SELEC select 1;', 'SELEC select 2;']);
  assert.deepEqual(invalidInputs(inputs, 1, rejectTypo), selected.slice(0, 1));
  assert.deepEqual(invalidInputs(inputs, 0, rejectTypo), []);
  assert.deepEqual(invalidInputs([inputs[0], inputs[0]], 2, rejectTypo), ['SELEC select 1;']);
});

test('YAML parity rejects invalid sample sizes and missing values before collecting files', () => {
  for (const value of ['0', '-1', '1.5', 'bad', 'Infinity', '9007199254740992', '--no-hand']) {
    assert.throws(() => parseArguments(['--limit', value]), /--limit/);
  }
  assert.throws(() => parseArguments(['--binary', '--no-hand']), /--binary/);
  assert.throws(() => parseArguments(['--show', '-1']), /--show/);
  const options = parseArguments(['--no-hand', '--limit', '3', '--show', '0']);
  assert.equal(options.limit, 3);
  assert.equal(options.show, 0);
  assert.equal(options.hand, false);
});

const yamlInputs = ['first.yml', 'second.yml', 'third.yml'].map((file) => ({ file, group: 'files' }));
const dumpLines = (...records) =>
  records.map((record, index) => yamlInputs[index].file + '\t' + JSON.stringify(record));

test('YAML parity refuses unreadable inputs and runs with no comparable documents', async () => {
  const inputs = yamlInputs.slice(0, 1);
  await assert.rejects(compareDumps(inputs, dumpLines({ skipped: 'unreadable' }), 1), /first.yml/);
  await assert.rejects(compareDumps(inputs, dumpLines({ skipped: 'invalid utf-8' }), 1), /no.*compar/i);
  await assert.rejects(compareDumps([], [], 1), /no.*compar/i);
  await assert.rejects(compareDumps(inputs, [], 1), /0 of 1/);
});

test('YAML parity accepts equal tokens alongside intentionally skipped non-UTF-8 input', async (context) => {
  const reads = context.mock.method(fs, 'readFileSync', () => '');
  const lines = dumpLines({ skipped: 'invalid utf-8' }, { lexemes: [], lineStarts: [0], tokens: [] });
  const report = await compareDumps(yamlInputs.slice(0, 2), lines, 1);
  assert.deepEqual(report.totals.files, { skipped: 1, compared: 1, different: 0 });
  assert.equal(report.differenceCount, 0);
  assert.equal(reads.mock.callCount(), 1);
});

test('YAML parity counts every difference but only keeps the requested examples', async (context) => {
  context.mock.method(fs, 'readFileSync', () => '');
  const lines = dumpLines({ skipped: 'invalid utf-8' }, {}, {});
  for (const show of [0, 1, 2]) {
    const report = await compareDumps(yamlInputs, lines, show);
    assert.deepEqual(report.totals.files, { skipped: 1, compared: 2, different: 2 });
    assert.equal(report.compared, 2);
    assert.equal(report.differenceCount, 2);
    assert.equal(report.differences.length, show);
  }
});
