import { isolatedCliEnvironment } from './test-environment.js';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { spawnSync } from 'node:child_process';
import { formatGithub } from '../../lib/shared/formats/github.js';
import { renderReports } from '../../lib/shared/formats/index.js';
import { formatSarif } from '../../lib/shared/formats/sarif.js';
import { actionSummary } from '../../lib/shared/reporting/action-summary.js';
import { securityCwe } from '../../lib/shared/formats/security-cwe.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from './temp-project.js';
import type { Finding } from '../../lib/shared/types.js';
import type { ReportEntry } from '../../lib/shared/types/report-formats.js';
import { withReviewFirstOptIn } from './show-review-first.js';

// Fixtures opt in to the rules hidden by default, so these tests still see their findings.
function optedInProject(...[context, files, options]: Parameters<typeof tempProject>) {
  return tempProject(context, withReviewFirstOptIn(files ?? {}), options);
}

const action = packagePath('action.yml');
const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const root = path.resolve('/repo/app');

function entryOf(pillar: ReportEntry['pillar'], findings: Finding[], scanRoot = root): ReportEntry {
  return { pillar, root: scanRoot, report: { findings } };
}

test('GitLab preserves legacy fingerprints and distinguishes same-line positions regardless of sort', (context) => {
  const repository = tempProject(context, { 'ui/page.html': ' <img><img>' });
  fs.mkdirSync(path.join(repository, '.git'));
  const finding = { file: 'ui/page.html', line: 1, ruleId: 'missing-alt', message: 'Missing alt' };
  const left = { ...finding, column: 2 };
  const right = { ...finding, column: 6 };
  const supplied = { ...finding, column: 1, id: 'provided' };
  const hash = (parts: unknown[]) => createHash('sha256').update(JSON.stringify(parts)).digest('hex');
  const legacy = hash(['accessibility', 'ui/page.html', 'missing-alt', 1, 'Missing alt']);
  const sibling = hash([legacy, 6]);
  function fingerprints(findings: Finding[]) {
    const entries = [entryOf('accessibility', findings, repository)];
    const problems: { fingerprint: string }[] = JSON.parse(renderReports('gitlab', entries));
    return problems.map((problem) => problem.fingerprint);
  }
  assert.deepEqual(fingerprints([right]), [legacy]);
  assert.deepEqual(fingerprints([right, left, supplied]), [sibling, legacy, 'provided']);
  assert.deepEqual(fingerprints([supplied, left, right]), ['provided', legacy, sibling]);
  assert.deepEqual(fingerprints([right, finding]), [sibling, legacy]);
});

test('GitLab and Checkstyle keep a file-less finding on the project manifest', (context) => {
  const repository = optedInProject(context, { 'package.json': '{}' }, { isolate: false, prefix: 'loadwise-ci-' });
  fs.mkdirSync(path.join(repository, '.git'));
  const entries = [
    entryOf(
      'security',
      [{ ruleId: 'vulnerable-dependency', message: 'No file.', id: 'nofile', impactLevel: 'high' }],
      repository,
    ),
  ];
  const [problem] = JSON.parse(renderReports('gitlab', entries));
  assert.equal(problem.location.path, 'package.json');
  assert.equal(problem.location.lines.begin, 1);
  const checkstyle = renderReports('checkstyle', entries);
  assert.match(checkstyle, /<file name="package\.json">\n<error line="1" column="1" severity="warning"/);
});

test('GitLab and Checkstyle list an incomplete checker on the project manifest, but not a pillar that does not apply', (context) => {
  const repository = optedInProject(context, { 'package.json': '{}' }, { isolate: false, prefix: 'loadwise-ci-' });
  fs.mkdirSync(path.join(repository, '.git'));
  const entries: ReportEntry[] = [
    { pillar: 'security', root: repository, report: null, coverage: { status: 'incomplete', exitCode: 2 } },
    {
      pillar: 'accessibility',
      root: repository,
      report: null,
      coverage: { status: 'not-applicable', reason: 'No UI.' },
    },
  ];
  const gitlab = JSON.parse(renderReports('gitlab', entries));
  assert.equal(gitlab.length, 1);
  assert.deepEqual(
    { ...gitlab[0], fingerprint: undefined },
    {
      description: 'Incomplete checker run (exit 2).',
      check_name: 'loadwise.coverage',
      fingerprint: undefined,
      severity: 'info',
      location: { path: 'package.json', lines: { begin: 1 } },
    },
  );
  assert.match(gitlab[0].fingerprint, /^[a-f0-9]{64}$/);
  const checkstyle = renderReports('checkstyle', entries);
  assert.equal(checkstyle.match(/<error /g)?.length, 1);
  assert.match(
    checkstyle,
    /<file name="package\.json">\n<error line="1" severity="warning" message="Incomplete checker run \(exit 2\)\." source="loadwise\.coverage"\/>/,
  );
});

test('GitHub annotations keep the highest-impact findings within the per-level limit and count the rest', () => {
  const findings: Finding[] = [
    ...Array.from({ length: 12 }, (_, index) => ({
      ruleId: 'pg-query-in-loop',
      message: `low ${index}`,
      file: 'a.ts',
      line: index + 1,
      impactLevel: 'low' as const,
    })),
    { ruleId: 'pg-query-in-loop', message: 'critical one', file: 'a.ts', line: 99, impactLevel: 'critical' },
  ];
  const lines = formatGithub([entryOf('performance', findings)]).split('\n');
  assert.equal(lines.length, 11);
  assert.match(lines[0], /::critical one$/);
  assert.equal(lines.filter((line) => line.startsWith('::warning')).length, 10);
  assert.match(lines[10], /^::notice title=loadwise::3 more annotations are not shown/);
  assert.doesNotMatch(formatGithub([entryOf('performance', findings.slice(0, 3))]), /::notice/);
});

test('GitHub preserves ties across levels when later checkers take priority and a notice slot', () => {
  const findings: Finding[] = [];
  const tiesPerLevel = 12;
  for (let index = 0; index < tiesPerLevel; index++) {
    const common = { ruleId: 'sample', file: 'a.ts', line: index + 1, impactLevel: 'low' as const };
    findings.push(
      { ...common, message: `error ${index}`, level: 'error' },
      { ...common, message: `warning ${index}` },
      { ...common, message: `note ${index}`, contextualReason: 'Review.' },
    );
  }
  const critical: Finding = {
    ruleId: 'urgent',
    file: 'b.ts',
    message: 'critical',
    level: 'error',
    impactLevel: 'critical',
  };
  const output = formatGithub([
    entryOf('performance', findings),
    { ...entryOf('reliability', [critical]), coverage: { status: 'incomplete', exitCode: 2 } },
  ]);
  const lines = output.split('\n');
  assert.match(lines[0], /reliability: Incomplete checker run/);
  assert.match(lines[1], /::critical$/);
  const shownPerLevel = 9;
  assert.deepEqual(
    lines.slice(2, -1).map((line) => line.split('::').at(-1)),
    Array.from({ length: shownPerLevel }, (_, index) => [`error ${index}`, `warning ${index}`, `note ${index}`]).flat(),
  );
  assert.match(lines.at(-1) ?? '', /^::notice title=loadwise::9 more annotations are not shown/);
});

test('GitHub keeps the omitted-annotations summary inside the 10 notice limit', () => {
  const notes: Finding[] = Array.from({ length: 12 }, (_, index) => ({
    ruleId: 'prefer-lazy-loading',
    message: `note ${index}`,
    file: 'a.ts',
    line: index + 1,
    impactLevel: 'low',
    contextualReason: 'Reached only from a test.',
  }));
  const lines = formatGithub([entryOf('accessibility', notes)]).split('\n');
  const notices = lines.filter((line) => line.startsWith('::notice'));
  assert.equal(notices.length, 10);
  assert.match(lines.at(-1) ?? '', /^::notice title=loadwise::3 more annotations are not shown/);
});

test('every security rule carries the security tag, with or without a CWE entry', () => {
  const ruleId = 'hardcoded-secret';
  const cweEntry = securityCwe[ruleId];
  Reflect.deleteProperty(securityCwe, ruleId);
  try {
    const finding: Finding = { ruleId, message: 'm.', file: 'a.ts', line: 1 };
    const rule = JSON.parse(formatSarif([entryOf('security', [finding])])).runs[0].tool.driver.rules[0];
    assert.deepEqual(rule.properties.tags, ['security']);
    assert.ok(rule.properties['security-severity']);
  } finally {
    Reflect.set(securityCwe, ruleId, cweEntry);
  }
});

test('a coverage entry with a reason instead of an exit code is not reported as exit undefined', () => {
  const entries: ReportEntry[] = [
    { pillar: 'performance', root, report: null, coverage: { status: 'incomplete', reason: 'no-source-config' } },
  ];
  for (const format of ['markdown', 'html', 'junit'] as const) {
    const output = renderReports(format, entries);
    assert.doesNotMatch(output, /exit undefined/, format);
    assert.match(output, /Checker report unavailable: no source configuration/, format);
  }
  const invocation = JSON.parse(formatSarif(entries)).runs[0].invocations[0];
  assert.equal(invocation.executionSuccessful, false);
  assert.match(
    invocation.toolExecutionNotifications[0].message.text,
    /Checker report unavailable: no source configuration/,
  );
  assert.match(formatGithub(entries), /::warning .*performance: Checker report unavailable: no source configuration/);
});

test('a report that left source files out is not called unavailable', () => {
  const entries: ReportEntry[] = [
    {
      ...entryOf('performance', []),
      coverage: { status: 'incomplete', reason: 'no-source-config' },
    },
  ];
  const message = /Some JavaScript or TypeScript files were not checked: no source configuration/;
  for (const format of ['markdown', 'html', 'junit', 'sarif', 'github'] as const) {
    const output = renderReports(format, entries);
    assert.match(output, message, format);
    assert.doesNotMatch(output, /report unavailable/, format);
  }
});

test('the job summary lists findings by impact, escaped, and counts the rows it omits', () => {
  const findings: Finding[] = Array.from({ length: 105 }, (_, index) => ({
    ruleId: 'pg-query-in-loop',
    message: 'm',
    file: 'a.ts',
    line: index + 1,
    impactLevel: 'low' as const,
  }));
  findings.push({ ruleId: 'bad|rule', message: 'x', file: 'src/@org|team.ts', line: 7, impactLevel: 'critical' });
  const summary = actionSummary([entryOf('performance', findings)]);
  const rows = summary.split('\n').filter((line) => line.startsWith('| bad') || line.startsWith('| pg-query'));
  assert.equal(rows.length, 100);
  assert.equal(rows[0], '| bad&#124;rule | src/&#64;org&#124;team.ts:7 | critical |');
  assert.equal(rows[1], '| pg-query-in-loop | a.ts:1 | low |');
  assert.equal(rows.at(-1), '| pg-query-in-loop | a.ts:99 | low |');
  assert.match(summary, /\n6 more findings not listed\./);
  assert.ok(Buffer.byteLength(summary) < 1_000_000);
  assert.doesNotMatch(actionSummary([entryOf('performance', [])]), /### Findings/);
});

test('SARIF gives only security rules a security-severity inside GitHub bands', () => {
  const finding = (ruleId: string): Finding => ({ ruleId, message: 'm.', file: 'a.ts', line: 1 });
  const securityRules = JSON.parse(formatSarif([entryOf('security', [finding('hardcoded-secret')])])).runs[0].tool
    .driver.rules;
  const performanceRules = JSON.parse(formatSarif([entryOf('performance', [finding('pg-query-in-loop')])])).runs[0].tool
    .driver.rules;
  const score = Number(securityRules[0].properties?.['security-severity']);
  assert.ok(score >= 9 && score <= 10, `unexpected score ${score}`);
  assert.equal(performanceRules[0].properties?.['security-severity'], undefined);
});

test('Markdown cells neutralize mentions and issue references without changing how they read', () => {
  const markdown = renderReports('markdown', [
    entryOf('performance', [{ ruleId: 'pg-query-in-loop', message: 'Ping @org/team about #123.', file: 'a.ts' }]),
  ]);
  assert.match(markdown, /Ping &#64;org\/team about &#35;123\./);
  assert.doesNotMatch(markdown, /@org|#123/);
});

test('the composite uploads SARIF whenever a successful scan produces a file', () => {
  const metadata = fs.readFileSync(action, 'utf8');
  const stepFor = (name: string) => metadata.split('    - name: ').find((step) => step.startsWith(name)) ?? '';
  const upload = stepFor('Upload SARIF');
  assert.equal(
    upload
      .split('\n')
      .find((line) => line.trim().startsWith('if:'))
      ?.trim(),
    "if: ${{ !cancelled() && steps.loadwise.outcome == 'success' && steps.loadwise.outputs.sarif-file != '' }}",
  );
  assert.match(
    stepFor('Apply loadwise exit code'),
    /if: \$\{\{ !cancelled\(\) && steps\.loadwise\.outcome == 'success'/,
  );
});

test('the checker schema declares every property real findings carry', (context) => {
  const schema = JSON.parse(fs.readFileSync(packagePath('schema/loadwise.checker.schema.json'), 'utf8'));
  const declared = Object.keys(schema.definitions.finding.properties);
  for (const key of ['pillar', 'fixSelectionKey', 'related']) assert.ok(declared.includes(key), key);
  assert.equal(schema.definitions.finding.properties.line.minimum, 1);
  assert.equal(schema.definitions.finding.properties.column.minimum, 1);

  const directory = optedInProject(
    context,
    {
      'tsconfig.json': JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] }),
      'a.ts': fs.readFileSync(packagePath('examples/slow.ts'), 'utf8'),
    },
    { isolate: false, prefix: 'loadwise-schema-' },
  );
  const run = spawnSync(process.execPath, [cli, 'perf', '--json'], {
    cwd: directory,
    env: isolatedCliEnvironment(directory),
    encoding: 'utf8',
    windowsHide: true,
  });
  const report: { findings: Finding[] } = JSON.parse(run.stdout);
  assert.ok(report.findings.length > 0);
  for (const finding of report.findings) {
    if (finding.line !== undefined) assert.ok(finding.line >= 1);
    if (finding.column !== undefined) assert.ok(finding.column >= 1);
  }
});
