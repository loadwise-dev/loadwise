import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';

import { pillars } from '../../lib/shared/reporting/pillars.js';
import { rulesByPillar } from '../../lib/shared/rule-registry.js';
import type { Finding, Pillar } from '../../lib/shared/types.js';
import { evaluateCase } from '../../bench/recall/runner.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from './temp-project.js';

interface ManifestCase {
  id: string;
  project: string;
  pillar: Pillar;
  ruleId: string;
  file: string;
  line: number;
  source?: string;
  controlFile?: string;
  mode?: 'polyglot';
}

interface RecallManifest {
  cases: ManifestCase[];
}

const recallDir = packagePath('bench/recall');
const manifest: RecallManifest = JSON.parse(fs.readFileSync(path.join(recallDir, 'manifest.json'), 'utf8'));
const knownRuleIdsByPillar = new Map(pillars.map(({ name, jsonKey }) => [name, rulesByPillar[jsonKey].impactByRule]));

// The benchmark itself reports misses; this guards the manifest so a typo is never counted as a
// rule miss.
test('every recall case names a real rule id and a target line inside its file', () => {
  for (const entry of manifest.cases) {
    assert.ok(
      Object.hasOwn(knownRuleIdsByPillar.get(entry.pillar) ?? {}, entry.ruleId),
      `${entry.id}: unknown ${entry.pillar} rule ${entry.ruleId}`,
    );
    const source = fs.readFileSync(path.join(recallDir, 'cases', entry.project, entry.file), 'utf8');
    assert.ok(
      entry.line >= 1 && entry.line <= source.split('\n').length,
      `${entry.id}: line ${entry.line} out of range`,
    );
    assert.ok(entry.source, `${entry.id}: missing source reference`);
    if (entry.controlFile) {
      assert.notEqual(entry.controlFile, entry.file, `${entry.id}: control must be a separate file`);
      assert.ok(fs.statSync(path.join(recallDir, 'cases', entry.project, entry.controlFile)).isFile());
    }
  }
});

test('recall case ids are unique', () => {
  const ids = manifest.cases.map((entry) => entry.id);
  assert.equal(new Set(ids).size, ids.length);
});

test('each checker has a recall case', () => {
  assert.deepEqual(new Set(manifest.cases.map(({ pillar }) => pillar)), new Set(knownRuleIdsByPillar.keys()));
});

test('recall manifest covers representative source and polyglot rules with paired controls', () => {
  for (const ruleId of [
    'json-stringify-in-loop',
    'async-callback-unhandled-rejection',
    'dependency-cycle',
    'bcrypt-low-cost',
  ]) {
    assert.ok(
      manifest.cases.some((entry) => entry.ruleId === ruleId && entry.controlFile),
      ruleId,
    );
  }
  for (const extension of ['.py', '.go', '.java', '.rs', '.cs']) {
    assert.ok(
      manifest.cases.some((entry) => path.extname(entry.file) === extension && entry.controlFile),
      extension,
    );
  }
});

test('evaluateCase matches the rule within one line of the target and rejects other rules', () => {
  const entry: ManifestCase = {
    id: 'case',
    project: 'app',
    pillar: 'sec',
    ruleId: 'open-redirect',
    file: 'server.ts',
    line: 10,
  };
  const finding: Finding = { ruleId: 'open-redirect', file: 'server.ts', line: 11, message: '' };
  assert.equal(evaluateCase(entry, [finding]).matched, true);
  assert.equal(evaluateCase(entry, [{ ...finding, line: 13 }]).matched, false);
  assert.equal(evaluateCase(entry, [{ ...finding, ruleId: 'ssrf-request-url' }]).matched, false);
});

test('evaluateCase matches only the exact path relative to the fixture', () => {
  const entry: ManifestCase = {
    id: 'case',
    project: 'app',
    pillar: 'perf',
    ruleId: 'example-rule',
    file: 'server.ts',
    line: 10,
  };
  const project = path.join(recallDir, 'cases', entry.project);
  const finding = { ruleId: entry.ruleId, line: entry.line, message: '' };
  const match = (file: string, target = entry.file) =>
    evaluateCase({ ...entry, file: target }, [{ ...finding, file }]).matched;

  assert.equal(match(path.join(project, 'server.ts')), true);
  assert.equal(match('observer.ts'), false);
  assert.equal(match('other/server.ts'), false);
  assert.equal(match(path.join(project, '..', 'other', 'server.ts')), false);
  assert.equal(match('api\\server.ts', 'api/server.ts'), true);
  assert.equal(match(path.join(project, 'api', 'server.ts').replaceAll('/', '\\'), 'api/server.ts'), true);
  assert.equal(match('other\\api\\server.ts', 'api/server.ts'), false);
});

const runnerPath = packagePath('dist/bench/recall/runner.js');
const selectedCase: ManifestCase = {
  id: 'selected-case',
  project: 'app',
  pillar: 'perf',
  ruleId: 'example-rule',
  file: 'server.ts',
  line: 10,
};

test('recall requires positive integer line numbers even when a malformed finding coerces to a match', () => {
  const finding = { ruleId: selectedCase.ruleId, file: selectedCase.file, message: '' };
  const firstLine = { ...selectedCase, line: 1 };
  for (const line of [0, -1, 1.5, '1', 'unknown', null]) {
    const findings: Finding[] = JSON.parse(JSON.stringify([{ ...finding, line }]));
    assert.equal(evaluateCase(firstLine, findings).matched, false);
  }
  assert.equal(evaluateCase(firstLine, [{ ...finding, line: 2 }]).matched, true);
});

function recallFixture(context: test.TestContext, cases: ManifestCase[], extraFiles: Record<string, string> = {}) {
  const polyglotFiles = Object.fromEntries(
    cases
      .filter(({ mode }) => mode === 'polyglot')
      .flatMap(({ project, file, controlFile }) =>
        (controlFile ? [file, controlFile] : [file]).map((filename) => [
          `bench/recall/cases/${project}/${filename}`,
          'package fixture\n',
        ]),
      ),
  );
  const root = fs.realpathSync(
    tempProject(context, {
      'package.json': JSON.stringify({ type: 'module' }),
      'bench/recall/manifest.json': JSON.stringify({
        cases,
        projectSources: { app: ['server.ts', 'server-fixed.ts'] },
      }),
      'bench/recall/cases/app/package.json': '{}',
      'bench/recall/cases/app/server.ts': '',
      'bench/recall/cases/app/server-fixed.ts': '',
      'dist/bench/recall/runner.js': fs.readFileSync(runnerPath, 'utf8'),
      'dist/lib/shared/package-root.js': fs.readFileSync(packagePath('dist/lib/shared/package-root.js'), 'utf8'),
      'dist/scripts/test-timeout.js': fs.readFileSync(packagePath('dist/scripts/test-timeout.js'), 'utf8'),
      'dist/bin/loadwise.js': '',
      ...polyglotFiles,
      ...extraFiles,
    }),
  );

  return {
    setChecker(report: unknown, status: number) {
      fs.writeFileSync(
        path.join(root, 'dist/bin/loadwise.js'),
        `import { realpathSync, statSync } from 'node:fs';
import { dirname } from 'node:path';
const input = process.argv[3] === 'polyglot' ? process.argv[4] : process.argv[3];
const project = statSync(input).isFile() ? dirname(input) : input;
if (realpathSync(process.cwd()) !== realpathSync(project)) throw new Error('Expected fixture working directory');
console.log(${JSON.stringify(JSON.stringify(report))});
process.exitCode = ${status};`,
      );
    },
    run(...args: string[]) {
      return spawnSync(process.execPath, [path.join(root, 'dist/bench/recall/runner.js'), '--json', ...args], {
        cwd: root,
        encoding: 'utf8',
      });
    },
  };
}

test('recall rejects a missing or unknown case ID and an empty manifest', (context) => {
  const fixture = recallFixture(context, [selectedCase]);
  for (const args of [['--case'], ['--case', '--json']]) {
    const result = fixture.run(...args);
    assert.equal(result.status, 2);
    assert.match(result.stderr, /--case requires a case ID/);
  }
  const unknown = fixture.run('--case', 'unknown-case');
  assert.equal(unknown.status, 2);
  assert.match(unknown.stderr, /unknown recall case.*unknown-case/i);

  const empty = recallFixture(context, []).run();
  assert.equal(empty.status, 2);
  assert.match(empty.stderr, /no recall cases/i);

  for (const argument of ['--cases', '--jsn', 'selected-case']) {
    const misspelled = fixture.run(argument);
    assert.equal(misspelled.status, 2);
    assert.match(misspelled.stderr, new RegExp(`Unknown argument: ${argument}`));
  }
});

test('recall can run a bounded group of selected cases in one gate', (context) => {
  const secondCase = { ...selectedCase, id: 'second-case', line: 40 };
  const fixture = recallFixture(context, [selectedCase, secondCase]);
  const finding = { ruleId: selectedCase.ruleId, line: selectedCase.line, file: selectedCase.file, message: '' };
  fixture.setChecker(
    { performance: { scannedFiles: 2, findings: [finding, { ...finding, line: secondCase.line }] } },
    1,
  );
  const scored = fixture.run('--case', selectedCase.id, '--case', secondCase.id);
  assert.equal(scored.status, 0, scored.stderr);
  assert.equal(JSON.parse(scored.stdout).hits, 2);

  const unknown = fixture.run('--case', 'unknown-case', '--case', secondCase.id);
  assert.equal(unknown.status, 2);
  assert.match(unknown.stderr, /unknown recall case.*unknown-case/i);
});

test('recall refuses duplicate case IDs and duplicate targets before scanning', (context) => {
  const duplicateId = recallFixture(context, [selectedCase, { ...selectedCase, line: 40 }]);
  const byId = duplicateId.run('--case', selectedCase.id);
  assert.equal(byId.status, 2);
  assert.match(byId.stderr, /duplicate recall case ID.*selected-case/i);

  const duplicateTarget = recallFixture(context, [
    selectedCase,
    { ...selectedCase, id: 'second-case', file: '.\\server.ts' },
  ]).run();
  assert.equal(duplicateTarget.status, 2);
  assert.match(duplicateTarget.stderr, /duplicate recall target.*selected-case.*second-case/i);
});

test('overlapping recall windows share a scan but require distinct findings', (context) => {
  const later = { ...selectedCase, id: 'later', line: selectedCase.line + 2 };
  const fixture = recallFixture(context, [later, selectedCase]);
  const shared = { ruleId: selectedCase.ruleId, line: selectedCase.line + 1, file: selectedCase.file, message: '' };
  fixture.setChecker({ performance: { scannedFiles: 2, findings: [shared] } }, 1);
  const one = fixture.run();
  assert.equal(one.status, 1, one.stderr);
  assert.equal(JSON.parse(one.stdout).hits, 1);

  const earlier = { ...shared, line: selectedCase.line - 1 };
  fixture.setChecker({ performance: { scannedFiles: 2, findings: [shared, earlier] } }, 1);
  const both = fixture.run();
  assert.equal(both.status, 0, both.stderr);
  const report = JSON.parse(both.stdout);
  assert.equal(report.hits, 2);
  assert.deepEqual(
    report.results.map((entry: ManifestCase) => entry.id),
    [later.id, selectedCase.id],
  );
});

test('recall refuses partial checker output even when the target finding is present', (context) => {
  const fixture = recallFixture(context, [selectedCase]);
  const finding = { ruleId: selectedCase.ruleId, line: selectedCase.line, file: selectedCase.file, message: '' };
  fixture.setChecker({ performance: { findings: [finding] } }, 2);
  const incomplete = fixture.run('--case', selectedCase.id);
  assert.equal(incomplete.status, 2);
  assert.match(incomplete.stderr, /incomplete scan.*app.*perf.*exit status 2/i);
  assert.equal(incomplete.stdout, '');

  fixture.setChecker({ performance: null }, 0);
  const missing = fixture.run('--case', selectedCase.id);
  assert.equal(missing.status, 2);
  assert.match(missing.stderr, /incomplete scan.*missing checker findings/i);

  fixture.setChecker({ performance: { scannedFiles: 2, findings: [finding] } }, 1);
  const scored = fixture.run('--case', selectedCase.id);
  assert.equal(scored.status, 0, scored.stderr);
  const report = JSON.parse(scored.stdout);
  assert.equal(report.total, 1);
  assert.equal(report.hits, 1);

  fixture.setChecker({ performance: { scannedFiles: 2, findings: [] } }, 0);
  const miss = fixture.run('--case', selectedCase.id);
  assert.equal(miss.status, 1, miss.stderr);
  assert.equal(JSON.parse(miss.stdout).missed, 1);
});

test('recall checks rule coverage for all selected cases sharing one scan', (context) => {
  const first = { ...selectedCase, pillar: 'maint' as const };
  const second = { ...first, id: 'other-case', ruleId: 'unused-export' };
  const fixture = recallFixture(context, [first, second]);
  const findings = [first, second].map(({ ruleId, file, line }) => ({ ruleId, file, line, message: '' }));
  for (const field of ['skippedRules', 'partialRules']) {
    fixture.setChecker({ maintainability: { scannedFiles: 2, findings, [field]: [second.ruleId] } }, 1);
    const incomplete = fixture.run();
    assert.equal(incomplete.status, 2);
    assert.match(incomplete.stderr, /incomplete scan.*maint.*unused-export/i);
    const selected = fixture.run('--case', first.id);
    assert.equal(selected.status, 0, selected.stderr);
  }
});

test('recall checks incomplete coverage only for the requested checker even with a matching finding', (context) => {
  const fixture = recallFixture(context, [selectedCase]);
  const finding = { ruleId: selectedCase.ruleId, line: selectedCase.line, file: selectedCase.file, message: '' };
  const performance = { findings: [finding] };
  const incomplete = { status: 'incomplete', reason: 'no-source-config' };
  fixture.setChecker({ performance, _coverage: { performance: incomplete } }, 0);
  const result = fixture.run();
  assert.equal(result.status, 2);
  assert.match(result.stderr, /incomplete scan.*perf.*coverage/i);
  fixture.setChecker({ performance, _coverage: { reliability: incomplete } }, 0);
  assert.equal(fixture.run().status, 0);
});

test('recall rejects skipped files even without a paired control or source count', (context) => {
  const fixture = recallFixture(context, [selectedCase]);
  const finding = { ruleId: selectedCase.ruleId, line: selectedCase.line, file: selectedCase.file, message: '' };
  for (const skippedFiles of [1, [{ file: 'other.ts' }]]) {
    fixture.setChecker({ performance: { skippedFiles, findings: [finding] } }, 1);
    const result = fixture.run();
    assert.equal(result.status, 2);
    assert.match(result.stderr, /checker reported skipped project files/);
  }
  fixture.setChecker({ performance: { skippedFiles: 0, findings: [finding] } }, 1);
  assert.equal(fixture.run().status, 0);
});

test('polyglot recall requires scan coverage for an explicitly paired clean control', (context) => {
  const entry: ManifestCase = {
    ...selectedCase,
    mode: 'polyglot',
    file: 'server.go',
    controlFile: 'server-fixed.go',
  };
  const fixture = recallFixture(context, [entry]);
  const finding = { ruleId: entry.ruleId, line: entry.line, file: entry.file, message: '' };
  fixture.setChecker({ scannedFiles: 1, skippedFiles: 0, findings: [finding] }, 1);
  const incomplete = fixture.run('--case', entry.id);
  assert.equal(incomplete.status, 2, incomplete.stderr || incomplete.stdout);
  assert.match(incomplete.stderr, /incomplete scan.*expected 2 polyglot source files; scanned 1/i);

  fixture.setChecker({ scannedFiles: 2, skippedFiles: 0, findings: [finding] }, 1);
  const complete = fixture.run('--case', entry.id);
  assert.equal(complete.status, 0, complete.stderr);
  const report = JSON.parse(complete.stdout);
  assert.equal(report.hits, 1);
  assert.equal(report.controlFailures, 0);
});

test('security polyglot recall scores standalone reports against the paired fixture files', (context) => {
  const entry = manifest.cases.find(({ mode, pillar }) => mode === 'polyglot' && pillar === 'sec');
  assert.ok(entry?.controlFile);
  const fixture = recallFixture(context, [entry]);
  const finding = { ruleId: entry.ruleId, line: entry.line, file: entry.file, message: '' };
  fixture.setChecker({ scannedFiles: 2, findings: [finding] }, 1);
  const result = fixture.run('--case', entry.id);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(result.stdout).hits, 1);
});

test('project recall rejects a missed inventory file or a skipped control despite a positive hit', (context) => {
  const entry = { ...selectedCase, controlFile: 'server-fixed.ts' };
  const fixture = recallFixture(context, [entry]);
  const finding = { ruleId: entry.ruleId, line: entry.line, file: entry.file, message: '' };
  fixture.setChecker({ performance: { scannedFiles: 1, findings: [finding] } }, 1);
  const incomplete = fixture.run('--case', entry.id);
  assert.equal(incomplete.status, 2, incomplete.stderr || incomplete.stdout);
  assert.match(incomplete.stderr, /incomplete scan.*expected 2 project source files; scanned 1/i);

  fixture.setChecker(
    { performance: { scannedFiles: 2, skippedFiles: [{ file: entry.controlFile }], findings: [finding] } },
    1,
  );
  const skipped = fixture.run('--case', entry.id);
  assert.equal(skipped.status, 2, skipped.stderr || skipped.stdout);
  assert.match(skipped.stderr, /incomplete scan.*skipped project files/i);
});

test('security project recall verifies the source count separately from the aggregate file count', (context) => {
  const entry = { ...selectedCase, pillar: 'sec' as const, controlFile: 'server-fixed.ts' };
  const fixture = recallFixture(context, [entry]);
  const finding = { ruleId: entry.ruleId, line: entry.line, file: entry.file, message: '' };
  fixture.setChecker({ security: { scannedFiles: 5, sourceScannedFiles: 2, findings: [finding] } }, 1);
  const complete = fixture.run('--case', entry.id);
  assert.equal(complete.status, 0, complete.stderr);
  assert.equal(JSON.parse(complete.stdout).controlFailures, 0);

  fixture.setChecker({ security: { scannedFiles: 2, sourceScannedFiles: 1, findings: [finding] } }, 1);
  const incomplete = fixture.run('--case', entry.id);
  assert.equal(incomplete.status, 2, incomplete.stderr || incomplete.stdout);
  assert.match(incomplete.stderr, /incomplete scan.*expected 2 project source files; scanned 1/i);
});

test('project recall rejects a fixture with sources outside the declared inventory', (context) => {
  const entry = { ...selectedCase, controlFile: 'server-fixed.ts' };
  const fixture = recallFixture(context, [entry], { 'bench/recall/cases/app/extra.ts': '' });
  const finding = { ruleId: entry.ruleId, line: entry.line, file: entry.file, message: '' };
  fixture.setChecker({ performance: { scannedFiles: 2, findings: [finding] } }, 1);
  const result = fixture.run('--case', entry.id);
  assert.equal(result.status, 2, result.stderr || result.stdout);
  assert.match(result.stderr, /Unexpected project recall input app\/extra\.ts/);
});

test('recall fails a corrected control independently of a positive finding', (context) => {
  const controlFile = 'server-fixed.ts';
  const fixture = recallFixture(context, [{ ...selectedCase, controlFile }]);
  const finding = { ruleId: selectedCase.ruleId, line: selectedCase.line, file: selectedCase.file, message: '' };
  const unrelated = { ...finding, ruleId: 'other-rule', file: controlFile };
  const target = { ...finding, file: controlFile, line: 4 };
  fixture.setChecker({ performance: { scannedFiles: 2, findings: [finding, unrelated, target] } }, 1);

  const regressed = fixture.run('--case', selectedCase.id);
  assert.equal(regressed.status, 1, regressed.stderr);
  const report = JSON.parse(regressed.stdout);
  assert.equal(report.recall, 1);
  assert.equal(report.missed, 0);
  assert.equal(report.controlFailures, 1);
  assert.deepEqual(report.controls, [
    { id: selectedCase.id, pillar: selectedCase.pillar, ruleId: selectedCase.ruleId, file: controlFile, lines: [4] },
  ]);

  fixture.setChecker({ performance: { scannedFiles: 2, findings: [finding, unrelated] } }, 1);
  const clean = fixture.run('--case', selectedCase.id);
  assert.equal(clean.status, 0, clean.stderr);
  assert.equal(JSON.parse(clean.stdout).controlFailures, 0);
});
