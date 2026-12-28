import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import ts from 'typescript';
import { parse } from 'yaml';
import { packages } from './orm/samples.mjs';
import { releases, verifyReport, installArgs } from './orm/check.mjs';

test('weekly ORM checks cover the pinned versions and distinct live channels', () => {
  assert.deepEqual(releases(['1.0.0'], { latest: '1.0.1', next: '2.0.0-rc.2' }), ['1.0.0', '1.0.1', '2.0.0-rc.2']);
  assert.deepEqual(releases(['1.0.0'], { latest: '1.0.0' }), ['1.0.0']);
  assert.deepEqual(releases(['1.0.0'], { latest: '1.0.1', next: '1.0.1' }), ['1.0.0', '1.0.1']);
  assert.throws(() => releases(['1.0.0'], {}), /latest/);
  assert.throws(() => releases(['1.0.0'], { latest: '1.0.0', next: '*' }), /version/);
  assert.deepEqual(packages.mysql2.pins, ['3.27.0']);
  assert.deepEqual(packages['drizzle-orm'].pins, ['0.45.4', '1.0.0-rc.6']);
  assert.deepEqual(packages['@prisma/orm-postgres'].pins, ['8.0.1']);
  assert.deepEqual(packages['@prisma/orm-sqlite'].pins, ['8.0.1-ea.0']);
  for (const [name, { pins, samples }] of Object.entries(packages)) {
    assert.ok(pins.length && Object.values(samples).some(({ rule }) => rule), name);
    for (const { source } of Object.values(samples)) assert.ok(source.includes(name), name);
  }
});

test('each synthetic input parses and dropping any single expected rule fails its library', () => {
  for (const [name, { samples }] of Object.entries(packages)) {
    const files = Object.entries(samples);
    for (const [file, { source }] of files) {
      const parsed = ts.createSourceFile(file, source, ts.ScriptTarget.Latest);
      assert.deepEqual(parsed.parseDiagnostics, [], `${name}/${file}`);
    }
    for (const checker of ['perf', 'rel']) {
      const findings = files
        .filter(([, sample]) => sample.rule && (sample.checker ?? 'perf') === checker)
        .map(([file, { rule }]) => ({ file, ruleId: rule }));
      const report = { scannedFiles: files.length, findings };
      verifyReport(report, samples, checker);
      for (const expected of findings) {
        const missing = findings.filter((finding) => finding !== expected);
        assert.throws(() => verifyReport({ ...report, findings: missing }, samples, checker), /missing/);
      }
    }
  }
});

test('the SQLite transaction control stays quiet while a client escape is still required', () => {
  const { samples } = packages['@prisma/orm-sqlite'];
  const findings = [
    { file: 'escape.ts', ruleId: 'prisma-transaction-client-escape' },
    { file: 'stale.ts', ruleId: 'prisma-read-modify-write' },
  ];
  const report = { findings, scannedFiles: Object.keys(samples).length };
  verifyReport(report, samples, 'rel');
  assert.throws(() => verifyReport({ ...report, findings: findings.slice(1) }, samples, 'rel'), /escape\.ts missing/);
  const extra = { file: 'inside.ts', ruleId: 'prisma-transaction-client-escape' };
  assert.throws(
    () => verifyReport({ ...report, findings: [...findings, extra] }, samples, 'rel'),
    /inside\.ts unexpected/,
  );
});

test('an unrelated finding, a skipped input or an unexpected plan warning cannot hide a regression', () => {
  const expected = { 'read.ts': { rule: 'orm-query-in-loop' }, 'plan.ts': { forbidden: 'orm-query-in-loop' } };
  const finding = { file: 'read.ts', ruleId: 'orm-query-in-loop' };
  const clean = { scannedFiles: 2, findings: [finding] };
  verifyReport(clean, expected);
  assert.throws(() => verifyReport({ ...clean, findings: [] }, expected), /read\.ts/);
  assert.throws(() => verifyReport({ ...clean, findings: [{ ...finding, file: 'other.ts' }] }, expected), /read\.ts/);
  assert.throws(
    () => verifyReport({ ...clean, findings: [{ ...finding, file: 'other/read.ts' }] }, expected),
    /read\.ts/,
  );
  assert.throws(
    () => verifyReport({ ...clean, findings: [{ ...finding, ruleId: 'other' }] }, expected),
    /orm-query-in-loop/,
  );
  assert.throws(
    () => verifyReport({ ...clean, findings: [finding, { ...finding, file: 'plan.ts' }] }, expected),
    /plan\.ts/,
  );
  assert.throws(() => verifyReport({ ...clean, skippedFiles: ['plan.ts'] }, expected), /incomplete/);
  assert.throws(() => verifyReport({ ...clean, scannedFiles: 1 }, expected), /incomplete/);
});

test('the weekly workflow uses read-only access and installs without lifecycle scripts', () => {
  const workflow = parse(fs.readFileSync(new URL('../workflows/orm-compat.yml', import.meta.url), 'utf8'));
  assert.deepEqual(Object.keys(workflow.on), ['schedule']);
  assert.deepEqual(workflow.permissions, { contents: 'read' });
  const steps = workflow.jobs.compatibility.steps;
  assert.equal(steps[0].with['persist-credentials'], false);
  assert.ok(steps.some(({ run }) => run?.includes('npm ci --ignore-scripts')));
  assert.ok(installArgs.includes('--ignore-scripts'));
  assert.ok(installArgs.includes('--no-bin-links'));
});
