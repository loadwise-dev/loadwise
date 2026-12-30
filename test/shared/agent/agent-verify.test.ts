import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { runAgentVerify } from '../../../lib/shared/agent/agent-verify.js';
import { tempDirectory } from '../temp-project.js';
const cli = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');

function fixture(context: TestContext) {
  const scratch = tempDirectory(context, 'loadwise-review-coverage-');
  const directory = path.join(scratch, 'project');
  const state = path.join(scratch, 'state');
  fs.mkdirSync(directory);
  fs.mkdirSync(state, { mode: 0o700 });
  fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  const agent = (...args: string[]) =>
    spawnSync(process.execPath, [cli, 'agent', ...args], {
      cwd: directory,
      env: { ...process.env, LOCALAPPDATA: state, XDG_STATE_HOME: state, LOADWISE_AGENT: '0' },
      encoding: 'utf8',
    });
  return {
    agent,
    directory,
    write(file: string, object: object) {
      fs.writeFileSync(path.join(directory, file), JSON.stringify(object));
    },
    run(...reports: string[]) {
      return agent('verify', '--outcomes', 'outcomes.json', ...reports);
    },
  };
}

const lookup = { id: 'shared-id', checker: 'perf' };
const signature = { id: 'shared-id', checker: 'maint' };
const headers = { id: 'headers', checker: 'sec' };
const run = { applied: [lookup], manual: [signature], pendingReview: [headers] };
const decisions = [
  { ...lookup, status: 'verified', evidence: 'The empty-input test observes zero customer reads.' },
  {
    ...signature,
    status: 'intentional',
    evidence: 'The loader calls the six-position signature through Reflect.apply.',
  },
  { ...headers, status: 'deferred', evidence: 'Header ownership depends on the reverse proxy configuration.' },
];

test('reads UTF-16 BE and verifies mixed labelled checkers without inferring the first checker', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: decisions.slice(0, 2) });
  const report = { findings: [lookup, signature] };
  fs.writeFileSync(
    path.join(project.directory, 'mixed.json'),
    Buffer.from('\ufeff' + JSON.stringify(report), 'utf16le').swap16(),
  );
  const result = project.run('mixed.json');
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(result.stdout).expected, 2);
  project.write('foreign.json', { version: 1, command: 'check', directory: path.dirname(project.directory), report });
  const foreign = project.run('--save', 'foreign.json');
  assert.match(foreign.stderr, /different directory/);
});

test('verifies scan and write history once per checker and id and keeps deferred outcomes separate', (context) => {
  const project = fixture(context);
  project.write('scan.json', { maintainability: { findings: [{ id: 'shared-id' }] }, security: { findings: [] } });
  project.write('fix.json', run);
  project.write('history.json', {
    enabled: true,
    runs: [{ ...run, alreadyApplied: [lookup], failed: [{ ...headers, reason: 'file changed' }] }],
  });
  project.write('outcomes.json', { outcomes: decisions });
  const result = project.run('scan.json', 'fix.json', 'history.json');
  assert.equal(result.status, 0, result.stderr);
  const report = JSON.parse(result.stdout);
  assert.equal(report.expected, 3);
  assert.equal(report.reviewed, 3);
  assert.equal(report.counts.fixed, 0);
  assert.equal(report.counts.deferred, 1);
  assert.equal(report.failedApplications[0].reason, 'file changed');
});

test('rejects duplicated, missing, malformed, placeholder and out-of-scope outcomes', (context) => {
  const project = fixture(context);
  project.write('fix.json', run);
  project.write('outcomes.json', {
    outcomes: [
      decisions[0],
      { ...decisions[0], checker: 'performance' },
      { ...decisions[1], evidence: ' TODO ' },
      { ...decisions[2], id: 'unreported' },
      null,
    ],
  });
  const result = project.run('fix.json');
  assert.equal(result.status, 1, result.stderr);
  const report = JSON.parse(result.stdout);
  assert.equal(report.reviewed, 0);
  assert.deepEqual(report.missing, [headers]);
  assert.deepEqual(report.duplicates, [{ ...lookup, count: 2 }]);
  assert.equal(report.unexpected[0].id, 'unreported');
  assert.equal(report.invalid.length, 2);
  project.write('outcomes.json', { outcomes: decisions.map((item) => ({ ...item, status: 'unknown' })) });
  assert.equal(JSON.parse(project.run('fix.json').stdout).invalid.length, 3);
});

test('accounts for failed and previously applied IDs, clean scans, and unavailable coverage', (context) => {
  const project = fixture(context);
  project.write('history.json', {
    enabled: true,
    runs: [
      {
        applied: [],
        manual: [],
        pendingReview: [],
        alreadyApplied: [lookup],
        failed: [{ ...headers, reason: 'overlap' }],
      },
    ],
  });
  project.write('outcomes.json', { outcomes: [] });
  const withFailures = project.run('history.json');
  assert.equal(withFailures.status, 1);
  assert.deepEqual(JSON.parse(withFailures.stdout).missing, [lookup, headers]);
  project.write('scan.json', { performance: { findings: [] }, security: null });
  const skipped = project.run('scan.json');
  assert.equal(skipped.status, 1);
  assert.equal(JSON.parse(skipped.stdout).unavailable[0].checker, 'sec');
  project.write('scan.json', { performance: { findings: [] } });
  project.write('history.json', { enabled: false, runs: [] });
  assert.equal(project.run('scan.json', 'history.json').status, 1);
  project.write('history.json', { enabled: true, runs: [] });
  assert.equal(project.run('scan.json', 'history.json').status, 0);
});

test('a legacy null or a partially analyzed report remains incomplete even when every known finding is reviewed', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [decisions[0]] });
  const performance = { findings: [lookup] };
  for (const [scan, checker] of [
    [{ performance, accessibility: null }, 'a11y'],
    [{ performance, _coverage: { performance: { status: 'incomplete', exitCode: 2 } } }, 'perf'],
    [
      { performance, security: null, _coverage: { security: { status: 'incomplete', reason: 'no-source-config' } } },
      'sec',
    ],
    [{ performance, _coverage: { performance: { status: 'incomplete', reason: 'no-source-config' } } }, 'perf'],
    [{ performance: { ...performance, skippedFiles: [{ file: 'routes.ts', reason: 'unreadable' }] } }, 'perf'],
  ] as const) {
    project.write('scan.json', scan);
    const result = project.run('scan.json');
    assert.equal(result.status, 1, result.stderr);
    const report = JSON.parse(result.stdout);
    assert.equal(report.reviewed, 1);
    assert.deepEqual(report.unavailable, [{ source: 'scan.json', checker }]);
  }
});

test('standalone polyglot reports preserve numeric skipped file counts', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [] });
  for (const skippedFiles of [0, 2]) {
    project.write('scan.json', { checker: 'perf', findings: [], skippedFiles });
    assert.equal(project.run('scan.json').status, skippedFiles ? 1 : 0);
  }
});

test('saved review reports keep incomplete coverage and failed application details', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [decisions[0]] });
  const envelope = { version: 1, directory: path.resolve('fixture-project') };
  const source = 'saved.json';
  project.write(source, {
    ...envelope,
    command: 'check',
    report: { performance: { findings: [lookup] }, reliability: null },
  });
  const incomplete = project.run(source);
  assert.equal(incomplete.status, 1, incomplete.stderr);
  assert.deepEqual(JSON.parse(incomplete.stdout).unavailable, [{ source, checker: 'rel' }]);
  project.write(source, {
    ...envelope,
    command: 'fix',
    report: { applied: [], manual: [], pendingReview: [], failed: [{ ...lookup, reason: 'file changed' }] },
  });
  const fix = project.run(source);
  assert.equal(fix.status, 0, fix.stderr);
  assert.deepEqual(JSON.parse(fix.stdout).failedApplications, [{ ...lookup, source, reason: 'file changed' }]);
});

test('a failed saved scan cannot verify or save just because checker coverage was omitted', (context) => {
  const project = fixture(context);
  const source = 'scan.json';
  const report = { performance: { findings: [lookup] }, reliability: { findings: [] } };
  const event = { version: 1, command: 'check', directory: project.directory, report };
  project.write('outcomes.json', { outcomes: [decisions[0]] });
  project.write(source, { ...event, exitCode: 1 });
  assert.equal(project.run(source).status, 0);
  project.write(source, { ...event, exitCode: 2 });
  const failed = project.run('--save', source);
  assert.equal(failed.status, 1, failed.stderr);
  const result = JSON.parse(failed.stdout);
  assert.equal(result.saved, undefined);
  assert.deepEqual(result.unavailable, [
    { source, checker: 'perf' },
    { source, checker: 'rel' },
  ]);
  project.write(source, { ...event, exitCode: 2, report: { ...report, reliability: null } });
  assert.deepEqual(JSON.parse(project.run(source).stdout).unavailable, [{ source, checker: 'rel' }]);
  project.write(source, { ...event, exitCode: 2, report: report.performance });
  assert.equal(project.run('--checker', 'perf', source).status, 1);
});

test('bulk fix reports retain skipped coverage even when no edits are listed', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [] });
  const report = { applied: [], manual: [], pendingReview: [] };
  project.write('fix.json', { ...report, skippedFiles: 0 });
  assert.equal(project.run('fix.json').status, 0);
  project.write('fix.json', { ...report, skippedFiles: 2 });
  assert.equal(project.run('fix.json').status, 1);
  const scoped = project.run('--checker', 'perf', 'fix.json');
  assert.deepEqual(JSON.parse(scoped.stdout).unavailable, [{ source: 'fix.json', checker: 'perf' }]);
});

test('a checker ID cannot represent conflicting locations within one scan but can move between scans', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [decisions[0]] });
  const first = { ...lookup, file: 'first.ts', line: 3 };
  const moved = { ...first, line: 10 };
  project.write('before.json', { performance: { findings: [first] } });
  project.write('after.json', { performance: { findings: [moved] } });
  assert.equal(project.run('before.json', 'after.json').status, 0);
  for (const report of [
    { performance: { findings: [first, moved] } },
    { applied: [], manual: [first, { ...first, file: 'other.ts' }], pendingReview: [] },
    { applied: [first], manual: [], pendingReview: [moved] },
    { findings: [first, { ...first, file: 'other.ts' }] },
    { checkers: ['perf'], incompleteCheckers: [], findings: [first, moved] },
  ]) {
    project.write('conflict.json', report);
    const conflict = project.run('conflict.json');
    assert.equal(conflict.status, 2);
    assert.match(conflict.stderr, /conflicting locations/);
  }
});

test('malformed and unsupported saved review envelopes fail validation', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [] });
  const envelope = {
    version: 1,
    command: 'check',
    directory: path.resolve('fixture-project'),
    report: { performance: { findings: [] } },
  };
  for (const invalid of [
    { ...envelope, version: undefined },
    { ...envelope, version: 2 },
    { ...envelope, command: undefined },
    { ...envelope, command: 'test' },
    { ...envelope, command: 'fix' },
    { ...envelope, directory: 'relative' },
    { ...envelope, cwd: 'relative' },
    { ...envelope, report: undefined },
    { ...envelope, report: [] },
    { ...envelope, report: envelope },
  ]) {
    project.write('saved.json', invalid);
    const result = project.run('saved.json');
    assert.equal(result.status, 2);
    assert.match(result.stderr, /saved\.json.*review (?:event|report)/);
  }
});

test('unsupported skip reasons and coverage for missing or mismatched checkers fail validation', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [] });
  const backend = { status: 'not-applicable', reason: 'no-frontend-sources' };
  for (const report of [
    { performance: { findings: [] }, _coverage: { accessibility: backend } },
    { security: null, _coverage: { security: backend } },
    { accessibility: null, _coverage: { accessibility: { ...backend, reason: 'failed' } } },
    { accessibility: { findings: [] }, _coverage: { accessibility: backend } },
    { accessibility: null, _coverage: null },
    { accessibility: null, _coverage: { accessibility: { ...backend, exitCode: 2 } } },
    { security: null, _coverage: { security: { status: 'incomplete', reason: 'failed' } } },
    { security: null, _coverage: { security: { status: 'incomplete', reason: 'no-source-config', exitCode: 2 } } },
  ]) {
    project.write('scan.json', report);
    assert.equal(project.run('scan.json').status, 2);
  }
});

test('maintainability without supported sources is accepted only as that exact pair', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [] });
  const unsupported = { status: 'not-applicable', reason: 'no-supported-sources' };
  project.write('scan.json', { maintainability: null, _coverage: { maintainability: unsupported } });
  const accepted = project.run('scan.json');
  assert.equal(accepted.status, 0);
  assert.deepEqual(JSON.parse(accepted.stdout).notApplicable, [
    { source: 'scan.json', checker: 'maint', reason: 'no-supported-sources' },
  ]);
  for (const report of [
    {
      maintainability: null,
      _coverage: { maintainability: { ...unsupported, reason: 'no-frontend-sources' } },
    },
    { accessibility: null, _coverage: { accessibility: unsupported } },
    { security: null, _coverage: { security: unsupported } },
    { maintainability: { findings: [] }, _coverage: { maintainability: unsupported } },
    { maintainability: null, _coverage: { maintainability: { ...unsupported, exitCode: 2 } } },
  ]) {
    project.write('scan.json', report);
    assert.equal(project.run('scan.json').status, 2);
  }
});

test('unreadable inputs, wrong document shapes and ambiguous finding identifiers fail as input errors', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [] });
  assert.equal(project.run('missing.json').status, 2);
  for (const malformed of [
    {},
    { applied: [] },
    { ...run, security: null },
    { security: {} },
    { security: { findings: [lookup] } },
    { enabled: true, runs: [null] },
    { unrelated: [] },
  ]) {
    project.write('scan.json', malformed);
    const result = project.run('scan.json');
    assert.equal(result.status, 2);
    assert.equal(result.stdout, '');
  }
  project.write('outcomes.json', { outcomes: {} });
  project.write('scan.json', { security: { findings: [] } });
  assert.equal(project.run('scan.json').status, 2);
});

test('current locations override historical coordinates and hashes in either report order', (context) => {
  const project = fixture(context);
  const current = { ...lookup, ruleId: 'example', file: 'view.vue', line: 3, column: 4 };
  const previous = { ...current, line: 2, column: 5, lineHash: 'old', contextHash: 'old' };
  project.write('outcomes.json', { outcomes: [] });
  project.write('current.json', { performance: { findings: [current] } });
  project.write('history.json', { enabled: true, runs: [], reviews: [previous] });
  let output = '';
  context.mock.method(console, 'log', (text: string) => {
    output = text;
  });
  for (const order of [
    ['history.json', 'current.json'],
    ['current.json', 'history.json'],
  ]) {
    const inputs = ['outcomes.json', ...order].map((file) => path.join(project.directory, file));
    assert.equal(runAgentVerify(['--outcomes', ...inputs]), 1);
    assert.deepEqual(JSON.parse(output).missing, [current]);
  }
});

test('saving a parent-launched handoff resolves each checker against its original path base', (context) => {
  const project = fixture(context);
  const file = 'view.vue';
  const envelope = { version: 1, directory: project.directory, cwd: path.dirname(project.directory) };
  const location = { file, line: 1, ruleId: 'example' };
  const source = { ...lookup, ...location, file: path.relative(envelope.cwd, path.join(project.directory, file)) };
  const manual = { ...lookup, ...location, id: 'manual-fix' };
  fs.writeFileSync(path.join(project.directory, file), '<template>Example</template>');
  project.write('saved-check.json', {
    ...envelope,
    command: 'check',
    report: { performance: { findings: [source] }, maintainability: { findings: [{ ...signature, ...location }] } },
  });
  project.write('saved-fix.json', {
    ...envelope,
    command: 'fix',
    report: { applied: [], manual: [manual], pendingReview: [] },
  });
  project.write('outcomes.json', { outcomes: [...decisions.slice(0, 2), { ...decisions[0], id: manual.id }] });
  assert.equal(project.agent('init').status, 0);
  const result = project.run('--save', 'saved-check.json', 'saved-fix.json');
  assert.equal(result.status, 0, result.stderr);
  const { reviews } = JSON.parse(project.agent('history').stdout);
  assert.equal(reviews.length, 3);
  for (const review of reviews) {
    assert.equal(review.file, file);
    assert.equal(review.rootFile, file);
    assert.ok(review.lineHash);
  }
});

test('explicit save remembers manually judged findings across sessions and requires a fresh scoped decision', (context) => {
  const project = fixture(context);
  const manual = {
    ...signature,
    file: 'compat.js',
    line: 12,
    column: 2,
    ruleId: 'long-parameter-list',
    message: 'Original diagnostic',
    fix: { changes: [{ before: 'source-hunk' }] },
  };
  const clean = { maintainability: { findings: [] } };
  project.write('before.json', { maintainability: { findings: [manual] }, performance: { findings: [lookup] } });
  project.write('outcomes.json', { outcomes: decisions.slice(0, 2) });
  assert.equal(project.run('--save', 'before.json').status, 2);
  assert.equal(project.agent('init').status, 0);
  function history(...checkers: string[]) {
    const result = project.agent('history', ...checkers);
    assert.equal(result.status, 0, result.stderr);
    return JSON.parse(result.stdout);
  }
  assert.equal(project.run('before.json').status, 0);
  assert.deepEqual(history().reviews, []);
  const initial = project.run('--save', 'before.json');
  assert.equal(initial.status, 0, initial.stderr);
  assert.equal(JSON.parse(initial.stdout).saved, 2);
  assert.equal(JSON.parse(project.run('--save', 'before.json').stdout).saved, 0);
  const scoped = history('maintainability');
  assert.equal(scoped.reviews.length, 1);
  const [saved] = scoped.reviews;
  assert.deepEqual(saved, {
    ...decisions[1],
    file: manual.file,
    line: manual.line,
    column: manual.column,
    ruleId: manual.ruleId,
  });
  assert.deepEqual(history('security').reviews, []);
  project.write('history.json', scoped);
  project.write('clean.json', clean);
  project.write('outcomes.json', { outcomes: [] });
  const missing = project.run('--save', 'history.json', 'clean.json');
  assert.equal(missing.status, 1, missing.stderr);
  assert.equal(JSON.parse(missing.stdout).missing[0].id, manual.id);
  assert.deepEqual(history('maint').reviews, [saved]);
  const current = {
    ...decisions[1],
    status: 'fixed',
    evidence: 'The compatibility adapter and its contract tests now cover both call signatures.',
  };
  project.write('outcomes.json', { outcomes: [current] });
  const rechecked = project.run('--save', 'history.json', 'clean.json');
  assert.equal(rechecked.status, 0, rechecked.stderr);
  assert.equal(history('maint').reviews[0].status, 'fixed');
  assert.equal(history('perf').reviews.length, 1);
});

test('reconciles standalone scans, migrations and database reports without filtering other report types', (context) => {
  const project = fixture(context);
  project.write('migrations.json', { scannedFiles: 1, findings: [{ id: lookup.id }] });
  project.write('db.json', { engine: 'postgres', findings: [{ id: 'db-index', target: 'orders' }], notes: [] });
  project.write('combined.json', { security: { findings: [headers] } });
  project.write('history.json', { enabled: true, runs: [], reviews: [signature] });
  const dbOutcome = { ...decisions[0], id: 'db-index', evidence: 'The orders schema has an index on customer_id.' };
  project.write('outcomes.json', { outcomes: [...decisions, dbOutcome] });
  const result = project.run('--checker', 'performance', 'migrations.json', 'db.json', 'combined.json', 'history.json');
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(result.stdout).reviewed, 4);
  project.write('outcomes.json', { outcomes: [decisions[1]] });
  project.write('maint.json', { mode: 'source', checker: 'maintainability', findings: [{ id: signature.id }] });
  assert.equal(project.run('maint.json').status, 0);
  project.write('sec.json', { findings: [headers] });
  project.write('outcomes.json', { outcomes: [decisions[2]] });
  assert.equal(project.run('sec.json').status, 0);
  project.write('outcomes.json', { outcomes: [] });
  project.write('empty.json', { scannedFiles: 1, findings: [] });
  assert.equal(project.run('--checker', 'sec', 'empty.json').status, 0);
  const missing = project.run('--checker', 'sec', 'sec.json');
  assert.equal(missing.status, 1);
  assert.deepEqual(JSON.parse(missing.stdout).missing, [headers]);
});

test('verifies direct checker fix IDs alongside scans and preserves failed and skipped details', (context) => {
  const project = fixture(context);
  const fixes = {
    applied: [lookup.id],
    alreadyApplied: [{ id: 'shared-change', status: 'already applied' }],
    failed: [{ id: 'stale', reason: 'file changed' }],
  };
  project.write('direct.json', fixes);
  project.write('scan.json', { performance: { findings: [lookup] }, security: { findings: [headers] } });
  project.write('outcomes.json', {
    outcomes: [decisions[0], decisions[2], { ...decisions[0], id: 'shared-change' }, { ...decisions[0], id: 'stale' }],
  });
  const result = project.run('--checker', 'performance', 'direct.json', 'scan.json');
  assert.equal(result.status, 0, result.stderr);
  const report = JSON.parse(result.stdout);
  assert.equal(report.reviewed, 4);
  assert.deepEqual(report.failedApplications, [{ checker: 'perf', ...fixes.failed[0], source: 'direct.json' }]);

  project.write('skipped.json', { applied: [], alreadyApplied: [], failed: [], skippedFiles: [{ file: 'broken.ts' }] });
  project.write('outcomes.json', { outcomes: [] });
  const skipped = project.run('--checker', 'sec', 'skipped.json');
  assert.equal(skipped.status, 1, skipped.stderr);
  assert.deepEqual(JSON.parse(skipped.stdout).unavailable, [{ source: 'skipped.json', checker: 'sec' }]);
});

test('verifies direct maintainability fixes with bare already-applied IDs', (context) => {
  const project = fixture(context);
  project.write('direct.json', { applied: [], alreadyApplied: [signature.id], failed: [] });
  project.write('outcomes.json', { outcomes: [decisions[1]] });
  const result = project.run('--checker', 'maint', 'direct.json');
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(result.stdout).reviewed, 1);
});

test('direct fix reports require a checker and cannot stand in for a partial bulk fix report', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [] });
  const empty = { applied: [], alreadyApplied: [], failed: [] };
  project.write('direct.json', empty);
  assert.equal(project.run('--checker', 'perf', 'direct.json').status, 0);
  assert.match(project.run('direct.json').stderr, /needs --checker/);
  for (const report of [
    { applied: [], failed: [] },
    { ...empty, applied: [lookup] },
    { ...empty, alreadyApplied: [{ id: lookup.id }] },
    { ...empty, failed: [{ ...headers, reason: 'file changed' }] },
    { ...empty, pendingReview: [] },
    { ...empty, notApplied: [headers] },
    { version: 1, command: 'fix', directory: project.directory, report: empty },
  ]) {
    project.write('direct.json', report);
    assert.equal(project.run('--checker', 'perf', 'direct.json').status, 2);
  }
});

test('rejects ambiguous standalone inputs, missing ids and conflicting checker declarations', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [] });
  for (const findings of [[], [{ id: 'untagged' }], [headers, { id: 'untagged' }]]) {
    project.write('raw.json', { findings });
    const result = project.run('raw.json');
    assert.equal(result.status, 2);
    assert.match(result.stderr, /needs --checker/);
  }
  for (const report of [
    { findings: [lookup] },
    { findings: [{}] },
    { checker: 'unknown', findings: [] },
    { checker: 'maint', findings: [] },
    { findings: [{ ...headers, checker: null }] },
    { findings: [], security: { findings: [] } },
  ]) {
    project.write('raw.json', report);
    assert.equal(project.run('--checker', 'sec', 'raw.json').status, 2);
  }
  project.write('raw.json', { findings: [] });
  assert.equal(project.run('--checker', 'sec,perf', 'raw.json').status, 2);
  assert.equal(project.run('--checker', 'perf', '--checker', 'sec', 'raw.json').status, 2);
});

test('triage reports verify by their checker selection, empty or incomplete', (context) => {
  const project = fixture(context);
  const triage = (findings: object[], incompleteCheckers: string[] = []) => ({
    version: 1,
    checkers: ['perf', 'sec'],
    findings,
    remembered: 0,
    modelSuggestions: [],
    incompleteCheckers,
  });
  project.write('outcomes.json', { outcomes: [] });
  project.write('triage.json', triage([]));
  const empty = project.run('triage.json');
  assert.equal(empty.status, 0, empty.stdout + empty.stderr);
  assert.equal(JSON.parse(empty.stdout).complete, true);

  project.write('triage.json', triage([{ ...headers, ruleId: 'open-redirect', file: 'a.ts', line: 1 }], ['perf']));
  project.write('outcomes.json', {
    outcomes: [{ ...headers, status: 'deferred', evidence: 'Proxy owns the header.' }],
  });
  const incomplete = project.run('triage.json');
  assert.equal(incomplete.status, 1);
  assert.deepEqual(JSON.parse(incomplete.stdout).unavailable, [{ source: 'triage.json', checker: 'perf' }]);

  project.write('triage.json', triage([{ ...signature }]));
  assert.notEqual(project.run('triage.json').status, 0);
});

test('attributed skipped files affect only their checkers while old counts remain conservative', (context) => {
  const project = fixture(context);
  const triage = {
    checkers: ['perf', 'rel', 'maint'],
    findings: [],
    incompleteCheckers: ['perf', 'rel'],
    skippedFiles: 3,
  };
  project.write('outcomes.json', { outcomes: [] });
  let output = '';
  context.mock.method(console, 'log', (text: string) => {
    output = text;
  });
  const unavailable = (skippedFilesByChecker?: object) => {
    project.write('triage.json', { ...triage, skippedFilesByChecker });
    const inputs = ['outcomes.json', 'triage.json'].map((file) => path.join(project.directory, file));
    assert.equal(runAgentVerify(['--outcomes', ...inputs]), 1);
    return JSON.parse(output).unavailable.map(({ checker }: { checker: string }) => checker);
  };
  assert.deepEqual(unavailable({ perf: 2, rel: 1 }), triage.incompleteCheckers);
  assert.deepEqual(unavailable(), triage.checkers);
  assert.throws(() => unavailable({ perf: 2 }), /inconsistent skipped file counts/);
  assert.throws(() => unavailable({ maint: 3 }), /invalid skipped file counts/);
});

test('malformed triage metadata cannot be ignored by treating labelled findings as a standalone scan', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [decisions[0]] });
  for (const selection of [
    { checkers: ['perf'] },
    { incompleteCheckers: ['perf'] },
    { skippedFilesByChecker: { perf: 2 } },
    { checkers: ['perf'], incompleteCheckers: 'perf' },
    { version: 2, checkers: ['perf'], incompleteCheckers: [] },
  ]) {
    project.write('triage.json', { ...selection, findings: [lookup] });
    const verify = () =>
      runAgentVerify([
        '--outcomes',
        path.join(project.directory, 'outcomes.json'),
        path.join(project.directory, 'triage.json'),
      ]);
    assert.throws(verify, /must be an array|unsupported triage report version/);
  }
});

test('a check report with unused dismissals verifies like the same report without them', (context) => {
  const project = fixture(context);
  project.write('outcomes.json', { outcomes: [] });
  project.write('scan.json', { performance: { findings: [] }, unusedDismissals: [] });
  const run = project.run('scan.json');
  assert.equal(run.status, 0, run.stdout + run.stderr);
  project.write('scan.json', { performance: { findings: [] }, unusedDismissals: {} });
  assert.notEqual(project.run('scan.json').status, 0);
});
