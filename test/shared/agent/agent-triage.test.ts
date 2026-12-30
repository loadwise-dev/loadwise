import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { buildTriage, formatTriage, runAgentTriage } from '../../../lib/shared/agent/agent-triage.js';
import { hashLine, reasonPrefix } from '../../../lib/shared/agent/remembered-verdicts.js';
import { enableHistory, forgetReviewOutcomes, saveReviewOutcomes } from '../../../lib/shared/fix/fix-history.js';
import { loadSettings } from '../../../lib/shared/config.js';
import { hasRuleCriteria } from '../../../lib/shared/reporting/triage-criteria.js';
import { packagePath } from '../../../lib/shared/package-root.js';
import { reviewFirstRules, unprovenRuleReason } from '../../../lib/shared/review-first-rules.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { ReviewOutcome } from '../../../lib/shared/types/review-history.js';
import { isolateHistory } from '../history-test-state.js';
import { tempProject } from '../temp-project.js';
isolateHistory();

const bin = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');
const numberedLines = Array.from({ length: 30 }, (_, index) => `const value${index + 1} = ${index + 1};`).join('\n');

function finding(ruleId: string, line: number, extra: Partial<Finding> = {}): Finding {
  return { id: ruleId + '-' + line, ruleId, file: 'src/app.ts', line, message: 'Message for ' + ruleId, ...extra };
}

test('every review-first rule has its own decision criteria', () => {
  const missing = [...reviewFirstRules].filter((ruleId) => !hasRuleCriteria(ruleId));
  assert.deepEqual(missing, []);
});

test('triage reads one source snapshot per file for excerpts and fingerprints, refreshed on each report', (context) => {
  const file = 'src/app.vue';
  const directory = tempProject(context, { [file]: numberedLines });
  const source = fs.realpathSync.native(path.join(directory, file));
  const reads = context.mock.method(fs, 'readFileSync');
  const countReads = () => reads.mock.calls.filter((call) => call.arguments[0] === source).length;
  const report = {
    performance: { findings: [finding('array-repeated-find', 1, { file }), finding('orm-deep-offset', 2, { file })] },
    reliability: { findings: [finding('http-call-without-timeout', 3, { file })] },
  };
  const triage = () =>
    buildTriage(report, { checkers: ['perf', 'rel'], includeReviewFirst: false, fileBase: directory });
  const first = triage();
  assert.equal(first.findings.length, 3);
  assert.equal(countReads(), 1);
  for (const item of first.findings) {
    assert.equal(item.lineHash, hashLine(item.excerpt.lines[item.line - 1]));
  }
  const edited = 'const value1 = 100;';
  fs.writeFileSync(source, numberedLines.replace('const value1 = 1;', edited));
  const [second] = triage().findings;
  assert.equal(countReads(), 2);
  assert.equal(second.excerpt.lines[0], edited);
  assert.equal(second.lineHash, hashLine(edited));
});

test('triage items carry an excerpt of 8 lines either side and a three-part checklist', (context) => {
  const directory = tempProject(context, { 'src/app.ts': numberedLines });
  const report = {
    performance: {
      findings: [
        finding('array-repeated-find', 12, { contextualReason: unprovenRuleReason }),
        finding('orm-deep-offset', 3),
      ],
    },
    reliability: {
      findings: [
        finding('http-call-without-timeout', 20),
        finding('floating-promise', 21, { contextualReason: 'Analyzer reason' }),
        finding('swallowed-error', 22, { contextualReason: reasonPrefix + 'expected failure' }),
      ],
    },
  };
  const triage = buildTriage(report, { checkers: ['perf', 'rel'], includeReviewFirst: true, fileBase: directory });
  assert.deepEqual(
    triage.findings.map((item) => item.ruleId),
    ['array-repeated-find', 'orm-deep-offset', 'http-call-without-timeout'],
  );
  assert.equal(triage.remembered, 1);
  const [reviewFirst, nearStart] = triage.findings;
  assert.equal(reviewFirst.reviewFirst, true);
  assert.deepEqual(reviewFirst.excerpt, {
    startLine: 4,
    lines: numberedLines.split('\n').slice(3, 20),
  });
  assert.equal(nearStart.excerpt.startLine, 1);
  assert.equal(nearStart.excerpt.lines.length, 11);
  assert.equal(reviewFirst.checklist.length, 3);
  assert.match(reviewFirst.checklist[1], /^Act on it when: /);
  assert.match(reviewFirst.checklist[2], /^Not worth it when: /);
  assert.deepEqual(triage.outcome.statuses, ['fixed', 'verified', 'intentional', 'false-positive', 'deferred']);
  assert.match(
    formatTriage(triage),
    /\[perf\] array-repeated-find-12 array-repeated-find src\/app\.ts:12 \(review-first\)/,
  );

  const withoutReviewFirst = buildTriage(report, {
    checkers: ['perf', 'rel'],
    includeReviewFirst: false,
    fileBase: directory,
  });
  assert.deepEqual(
    withoutReviewFirst.findings.map((item) => item.ruleId),
    ['orm-deep-offset', 'http-call-without-timeout'],
  );
});

test('current security, maintainability and accessibility findings are judged like performance and reliability', (context) => {
  const directory = tempProject(context, { 'src/app.ts': numberedLines });
  const report = {
    security: { findings: [finding('open-redirect', 4)] },
    maintainability: {
      findings: [finding('unused-import', 5), finding('node-callback-api', 6, { contextualReason: 'Analyzer reason' })],
    },
    accessibility: { findings: [finding('a11y-img-missing-alt', 7)] },
  };
  const triage = buildTriage(report, {
    checkers: ['maint', 'sec', 'a11y'],
    includeReviewFirst: false,
    fileBase: directory,
  });
  assert.deepEqual(
    triage.findings.map(({ checker, ruleId }) => checker + ' ' + ruleId),
    ['maint unused-import', 'sec open-redirect', 'a11y a11y-img-missing-alt'],
  );
});

test('triage judges all five checkers by default and names them for an unknown --only checker', (context) => {
  const directory = tempProject(context, {
    'tsconfig.json': '{ "compilerOptions": { "strict": true }, "include": ["src"] }',
    'src/a.ts': 'export const value = 1;\n',
  });
  const run = (...args: string[]) =>
    spawnSync(process.execPath, [bin, 'agent', 'triage', ...args], {
      cwd: directory,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_NO_CACHE: '1' },
    });
  const all = run('--json');
  assert.equal(all.status, 0, all.stderr);
  assert.deepEqual(JSON.parse(all.stdout).checkers, ['perf', 'rel', 'maint', 'sec', 'a11y']);
  const unknown = run('--only', 'style');
  assert.notEqual(unknown.status, 0);
  assert.match(unknown.stderr, /Unknown checker in --only: style\. Use perf, rel, maint, sec or a11y\./);
});

test('confirmed findings come first in the triage list', (context) => {
  const directory = tempProject(context, { 'src/app.ts': numberedLines });
  const hidden = { contextualReason: unprovenRuleReason };
  const report = {
    performance: { findings: [finding('array-repeated-find', 3, hidden)] },
    reliability: {
      findings: [
        finding('http-call-without-timeout', 4, hidden),
        finding('unbounded-promise-all', 5, { ...hidden, confidence: 'confirmed', confidenceReason: 'request input' }),
      ],
    },
  };
  const triage = buildTriage(report, { checkers: ['perf', 'rel'], includeReviewFirst: true, fileBase: directory });
  assert.deepEqual(
    triage.findings.map((item) => item.ruleId),
    ['unbounded-promise-all', 'array-repeated-find', 'http-call-without-timeout'],
  );
});

test('a checker with nothing to scan is not incomplete', () => {
  const triage = buildTriage(
    {
      performance: { findings: [] },
      _coverage: { accessibility: { status: 'not-applicable', reason: 'no-frontend-sources' } },
    },
    { checkers: ['perf', 'a11y'], includeReviewFirst: false, fileBase: process.cwd() },
  );
  assert.deepEqual(triage.incompleteCheckers, []);
});

test('a checker missing from the report is listed as incomplete', () => {
  const triage = buildTriage(
    { performance: { findings: [] }, reliability: null, _coverage: { reliability: { status: 'incomplete' } } },
    { checkers: ['perf', 'rel'], includeReviewFirst: false, fileBase: process.cwd() },
  );
  assert.deepEqual(triage.incompleteCheckers, ['rel']);
});

test('an exemption must match the checker and cannot hide a partial report', (context) => {
  const directory = tempProject(context);
  const triage = buildTriage(
    {
      performance: { findings: [finding('array-repeated-find', 1)], skippedFiles: 5 },
      reliability: { findings: [] },
      maintainability: null,
      accessibility: null,
      _coverage: {
        performance: { status: 'not-applicable', reason: 'no-supported-sources' },
        maintainability: { status: 'not-applicable', reason: 'no-supported-sources' },
        accessibility: { status: 'not-applicable', reason: 'no-frontend-sources', exitCode: 2 },
      },
    },
    { checkers: ['perf', 'rel', 'maint', 'a11y'], includeReviewFirst: false, fileBase: directory },
  );
  assert.deepEqual(triage.incompleteCheckers, ['perf', 'a11y']);
  assert.deepEqual(triage.skippedFilesByChecker, { perf: 5 });
  assert.deepEqual(
    triage.findings.map((item) => item.ruleId),
    ['array-repeated-find'],
  );
});

test('malformed skip counts and coverage stay incomplete without inventing skipped files', () => {
  const options = { checkers: ['perf', 'rel'] as const, includeReviewFirst: false, fileBase: process.cwd() };
  const reliability = { findings: [] };
  for (const skippedFiles of [-1, 0.5, {}, null]) {
    const triage = buildTriage({ performance: { findings: [], skippedFiles }, reliability }, options);
    assert.deepEqual(triage.incompleteCheckers, ['perf']);
    assert.equal(triage.skippedFiles, undefined);
  }
  const invalid = buildTriage({ performance: { findings: [] }, reliability, _coverage: [] }, options);
  assert.deepEqual(invalid.incompleteCheckers, ['perf', 'rel']);
});

test('triage marks skipped files incomplete even without separate coverage metadata', (context) => {
  const directory = tempProject(context);
  const triage = buildTriage(
    {
      performance: { findings: [], skippedFiles: 2 },
      reliability: { findings: [], skippedFiles: ['src/broken.ts'] },
      maintainability: { findings: [], skippedFiles: [] },
    },
    { checkers: ['perf', 'rel', 'maint'], includeReviewFirst: false, fileBase: directory },
  );
  assert.equal(triage.skippedFiles, 3);
  assert.deepEqual(triage.skippedFilesByChecker, { perf: 2, rel: 1 });
  assert.deepEqual(triage.incompleteCheckers, ['perf', 'rel']);
});

test('triage rejects conflicting Git scopes before starting a scan', async (context) => {
  const directory = tempProject(context);
  for (const flags of [
    ['--staged', '--uncommitted'],
    ['--staged', '--changed-since', 'HEAD'],
    ['--uncommitted', '--changed-since', 'HEAD'],
  ]) {
    await assert.rejects(
      runAgentTriage([directory, ...flags]),
      /Choose one of --uncommitted, --staged, or --changed-since/,
    );
  }
});

function rememberedProject(context: TestContext) {
  const source = [
    'const rows = loadRows();',
    'const match = rows.find((row) => row.id === id);',
    'await fetch(url);',
    'res.redirect(req.query.next);',
    'export {};',
  ].join('\n');
  const directory = tempProject(context, { 'src/app.ts': source });
  fs.mkdirSync(path.join(directory, '.git'));
  enableHistory(directory);
  return directory;
}

function outcome(ruleId: string, checker: string, line: number, status: string): ReviewOutcome {
  return { id: ruleId + '-' + line, checker, ruleId, file: 'src/app.ts', line, status, evidence: ruleId + ' is fine' };
}

function applied(directory: string, findings: Finding[]): Finding[] {
  return loadSettings({ directory }).apply(findings, directory);
}

test('a remembered verdict holds a finding back across checkers until its line changes', (context) => {
  const directory = rememberedProject(context);
  saveReviewOutcomes(directory, [
    outcome('array-repeated-find', 'perf', 2, 'false-positive'),
    outcome('http-call-without-timeout', 'rel', 3, 'intentional'),
    outcome('open-redirect', 'sec', 4, 'false-positive'),
    outcome('json-parse-unguarded', 'rel', 1, 'verified'),
  ]);
  const scan = () => [
    finding('array-repeated-find', 2),
    finding('http-call-without-timeout', 3),
    finding('open-redirect', 4),
    finding('json-parse-unguarded', 1),
  ];
  const reasons = applied(directory, scan()).map((item) => item.contextualReason);
  assert.deepEqual(reasons, [
    reasonPrefix + 'array-repeated-find is fine',
    reasonPrefix + 'http-call-without-timeout is fine',
    reasonPrefix + 'open-redirect is fine',
    unprovenRuleReason,
  ]);

  // Moving or reindenting the line keeps the verdict; editing its text brings the finding back.
  const file = path.join(directory, 'src/app.ts');
  const lines = fs.readFileSync(file, 'utf8').split('\n');
  lines.splice(1, 0, '// a new comment line');
  lines[2] = '   ' + lines[2];
  lines[3] = 'await fetch(url, { signal });';
  fs.writeFileSync(file, lines.join('\n'));
  const moved = applied(directory, [
    finding('array-repeated-find', 3),
    finding('http-call-without-timeout', 4),
    finding('open-redirect', 5),
  ]);
  assert.deepEqual(
    moved.map((item) => item.contextualReason),
    [reasonPrefix + 'array-repeated-find is fine', unprovenRuleReason, reasonPrefix + 'open-redirect is fine'],
  );
});

test('a remembered verdict keeps an existing contextual reason and can be forgotten', (context) => {
  const directory = rememberedProject(context);
  saveReviewOutcomes(directory, [
    outcome('array-repeated-find', 'perf', 2, 'false-positive'),
    outcome('open-redirect', 'sec', 4, 'false-positive'),
  ]);
  const [kept] = applied(directory, [finding('array-repeated-find', 2, { contextualReason: 'Analyzer reason' })]);
  assert.equal(kept.contextualReason, 'Analyzer reason');

  assert.equal(forgetReviewOutcomes(directory, { rule: 'array-repeated-find' }), 1);
  const [returned, stillHeld] = applied(directory, [finding('array-repeated-find', 2), finding('open-redirect', 4)]);
  assert.equal(returned.contextualReason, unprovenRuleReason);
  assert.equal(stillHeld.contextualReason, reasonPrefix + 'open-redirect is fine');
  assert.equal(forgetReviewOutcomes(directory, { file: 'src/app.ts' }), 1);
  assert.equal(applied(directory, [finding('open-redirect', 4)])[0].contextualReason, unprovenRuleReason);
});

test('agent triage --json reports review-first findings with checklists on a project', (context) => {
  const directory = tempProject(context, {
    'tsconfig.json': '{ "compilerOptions": { "strict": true }, "include": ["src"] }',
    'src/a.ts': [
      'export function pick(ids: string[], rows: { id: string }[]) {',
      '  const found = [];',
      '  for (const id of ids) found.push(rows.find((row) => row.id === id));',
      '  return found;',
      '}',
      '',
    ].join('\n'),
  });
  const result = spawnSync(
    process.execPath,
    [bin, 'agent', 'triage', '--json', '--only', 'perf', '--include-review-first'],
    {
      cwd: directory,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_NO_CACHE: '1' },
    },
  );
  assert.equal(result.status, 0, result.stderr);
  const triage = JSON.parse(result.stdout);
  assert.deepEqual(triage.checkers, ['perf']);
  const item = triage.findings.find((entry: { ruleId: string }) => entry.ruleId === 'array-repeated-find');
  assert.ok(item, result.stdout);
  assert.equal(item.reviewFirst, true);
  assert.equal(item.file, 'src/a.ts');
  assert.equal(item.checklist.length, 3);
  assert.ok(item.excerpt.lines.some((line: string) => line.includes('rows.find')));
});

test('triage never copies credentials into excerpts', (context) => {
  const syntheticToken = 'ghp_' + 'A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8';
  const directory = tempProject(context, {
    '.env': `GITHUB_TOKEN=${syntheticToken}\nOTHER=1\n`,
    'src/app.ts': [
      'const before = 1;',
      `const client = connect('${syntheticToken}');`,
      "const apiKey = 'zq9-Synthetic-Value-77';",
      'const url = "https://admin:hunter2-synthetic@db.example.test/app";',
      'const flagged = load(before);',
      '',
    ].join('\n'),
  });
  const report = {
    security: {
      findings: [
        { id: 'secret', ruleId: 'committed-secret', file: '.env', line: 1, message: 'Tracked env file (redacted).' },
        { id: 'flagged', ruleId: 'open-redirect', file: 'src/app.ts', line: 5, message: 'm' },
      ],
    },
  };
  const triage = buildTriage(report, { checkers: ['sec'], includeReviewFirst: true, fileBase: directory });
  const serialized = JSON.stringify(triage);
  assert.doesNotMatch(serialized, /ghp_A1b2|zq9-Synthetic|hunter2-synthetic/);
  const [secret, flagged] = triage.findings;
  assert.deepEqual(secret.excerpt.lines, []);
  assert.match(secret.excerpt.withheld ?? '', /withheld/);
  assert.equal(secret.lineHash, undefined);
  assert.equal(flagged.excerpt.lines[0], 'const before = 1;');
  assert.equal(flagged.excerpt.lines[4], 'const flagged = load(before);');
  assert.equal(flagged.excerpt.lines.filter((line) => line.startsWith('<redacted')).length, 3);
  assert.ok(flagged.lineHash);
});

// Review fix: a credential the scan flagged in a shape the excerpt patterns miss reached the excerpt of a nearby
// finding.
test('triage hides lines flagged by a credential finding from nearby excerpts', (context) => {
  const directory = tempProject(context, {
    'src/app.ts': ['const before = 1;', "const conn = 'zq9-unusual';", 'const flagged = load(before);', ''].join('\n'),
  });
  const report = {
    security: {
      findings: [
        { id: 'secret', ruleId: 'hardcoded-secret', file: 'src/app.ts', line: 2, message: 'm', contextualReason: 'r' },
        { id: 'flagged', ruleId: 'open-redirect', file: 'src/app.ts', line: 3, message: 'm' },
      ],
    },
  };
  const triage = buildTriage(report, { checkers: ['sec'], includeReviewFirst: false, fileBase: directory });
  assert.doesNotMatch(JSON.stringify(triage), /zq9-unusual/);
  const flagged = triage.findings.find((item) => item.id === 'flagged');
  assert.deepEqual(flagged?.excerpt.lines.slice(0, 3), [
    'const before = 1;',
    '<redacted: possible credential>',
    'const flagged = load(before);',
  ]);
});

test('triage resolves each checker against its own finding root and reports paths from the file base', (context) => {
  const directory = tempProject(context, {
    'src/app.ts': 'const decoy = 1;\n',
    'packages/api/src/app.ts': 'const real = 1;\n',
  });
  const report = { maintainability: { findings: [finding('swallowed-error', 1)] } };
  const triage = buildTriage(report, {
    checkers: ['maint'],
    includeReviewFirst: true,
    fileBase: directory,
    findingRoots: { maint: path.join(directory, 'packages/api') },
  });
  assert.equal(triage.findings[0].file, 'packages/api/src/app.ts');
  assert.deepEqual(triage.findings[0].excerpt.lines, ['const real = 1;', '']);
});

test('triage text output replaces control characters quoted from scanned code', (context) => {
  const directory = tempProject(context, { 'src/app.ts': numberedLines });
  const message = 'Call \u001b[2J and \u202Etxt';
  const report = { performance: { findings: [finding('orm-deep-offset', 3, { message })] } };
  const triage = buildTriage(report, { checkers: ['perf'], includeReviewFirst: true, fileBase: directory });
  assert.ok(formatTriage(triage).includes('Call \uFFFD[2J and \uFFFDtxt'));
});

test('triage report keys match schema/loadwise.triage.schema.json', (context) => {
  const directory = tempProject(context, { 'src/app.ts': numberedLines });
  const schema = JSON.parse(fs.readFileSync(packagePath('schema/loadwise.triage.schema.json'), 'utf8'));
  const report = { performance: { findings: [finding('orm-deep-offset', 3)], skippedFiles: 1 } };
  const triage = buildTriage(report, { checkers: ['perf'], includeReviewFirst: false, fileBase: directory });
  for (const key of Object.keys(triage)) {
    assert.ok(Object.hasOwn(schema.properties, key), `unexpected triage key: ${key}`);
  }
  for (const key of schema.required) {
    assert.ok(Object.hasOwn(triage, key), `missing required triage key: ${key}`);
  }
  const itemProperties = schema.properties.findings.items.properties;
  for (const key of Object.keys(triage.findings[0])) {
    assert.ok(Object.hasOwn(itemProperties, key), `unexpected triage item key: ${key}`);
  }
  assert.equal(typeof itemProperties.excerpt.properties.withheld.type, 'string');
  assert.equal(itemProperties.lineHash.type, 'string');
  assert.equal(itemProperties.contextHash.type, 'string');
  assert.equal(schema.properties.modelSuggestions.type, 'array');
});
