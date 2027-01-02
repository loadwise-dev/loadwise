import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { reviewFirstOptInConfig, showReviewFirst } from './show-review-first.js';
import { escapeData, escapeProperty, formatGithub } from '../../lib/shared/formats/github.js';
import { formatSarif } from '../../lib/shared/formats/sarif.js';
import { coverageNotes } from '../../lib/shared/formats/report-rows.js';
import { actionSummary } from '../../lib/shared/reporting/action-summary.js';
import { resolveFormat, renderReports } from '../../lib/shared/formats/index.js';
import * as performanceRules from '../../lib/shared/rules/performance/rule-ids.js';
import * as reliabilityRules from '../../lib/shared/rules/reliability/rule-ids.js';
import * as maintainabilityRules from '../../lib/shared/rules/maintainability/rule-ids.js';
import type { Finding } from '../../lib/shared/types.js';
import type { FormatReport, ReportEntry } from '../../lib/shared/types/report-formats.js';
import type { SarifLog, SarifResult, SarifRule, SarifRun } from '../types/sarif.js';
import type { TestContext } from 'node:test';
import type { FileMap } from '../types/project-files.js';
import {
  impactByRule as securityImpactByRule,
  securityRules,
  polyglotRules as securityPolyglotRules,
} from '../../lib/shared/rules/security/rule-ids.js';
import { securityCwe } from '../../lib/shared/formats/security-cwe.js';
import { descriptionByRule as securityDescriptions } from '../../lib/shared/rules/security/rule-descriptions.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { tempProject } from './temp-project.js';
import { showUnprovenRulesInChildren } from './show-review-first.js';

showUnprovenRulesInChildren();

const { descriptionByRule } = performanceRules;
const performanceDescriptions: Record<string, string> = descriptionByRule;

const cli = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const slowSource = fs.readFileSync(packagePath('examples/slow.ts'), 'utf8');
const tsconfig = JSON.stringify({ compilerOptions: { strict: true }, include: ['*.ts'] });
const root = path.resolve('/repo/app');

test('numeric skip counts retain coverage without inventing file locations', () => {
  const entry: ReportEntry = { pillar: 'performance', root, report: { findings: [], skippedFiles: 2 } };
  assert.deepEqual(coverageNotes(entry), [{ pillar: 'performance', reason: 'Skipped 2 files.' }]);
  assert.equal(formatGithub([entry]), '::warning title=skipped-file::Skipped 2 files.');
  assert.match(actionSummary([entry]), /performance \| 0 \| 2 \|/);
  const [invocation] = JSON.parse(formatSarif([entry])).runs[0].invocations;
  assert.equal(invocation.executionSuccessful, false);
  assert.deepEqual(invocation.toolExecutionNotifications, [{ level: 'error', message: { text: 'Skipped 2 files.' } }]);
  entry.report = { findings: [], skippedFiles: 0 };
  assert.deepEqual(coverageNotes(entry), []);
  assert.equal(formatGithub([entry]), '');
  assert.equal(JSON.parse(formatSarif([entry])).runs[0].invocations, undefined);
});

const performanceReport: FormatReport = {
  findings: [
    { file: 'a.ts', line: 3, column: 5, ruleId: 'pg-query-in-loop', message: 'Slow. Detail.', id: 'aaa111' },
    {
      file: 'c.ts',
      line: 2,
      column: 2,
      ruleId: 'pg-query-in-loop',
      message: 'Test.',
      id: 'ccc333',
      contextualReason: 'test file',
    },
  ],
};
const reliabilityReport: FormatReport = {
  findings: [
    { file: 'b.ts', line: 1, column: 1, ruleId: 'pg-transaction-on-pool', message: 'Contract broken.', id: 'bbb222' },
  ],
};
const maintainabilityReport: FormatReport = {
  findings: [
    {
      file: 'src/x.ts',
      line: 9,
      column: 1,
      ruleId: 'folder-boundary',
      message: 'Boundary.',
      id: 'ddd444',
      contextualReason: 'x',
    },
  ],
};
const entries: ReportEntry[] = [
  { pillar: 'performance', root, report: performanceReport },
  { pillar: 'reliability', root, report: reliabilityReport },
  { pillar: 'maintainability', root, report: maintainabilityReport },
  { pillar: 'security', root, report: null },
];

const optedIn = { 'loadwise.config.json': reviewFirstOptInConfig };

function project(context: TestContext, files: FileMap) {
  return tempProject(context, files, { isolate: false, prefix: 'loadwise-formats-' });
}

function loadwise(directory: string, ...args: string[]) {
  const run = spawnSync(process.execPath, [cli, ...showReviewFirst(args)], {
    cwd: directory,
    encoding: 'utf8',
    windowsHide: true,
  });
  return { code: run.status, stdout: run.stdout, stderr: run.stderr };
}

test('every rule with an impact level has a one-line description', () => {
  for (const { impactByRule, descriptionByRule: descriptions } of [
    performanceRules,
    reliabilityRules,
    maintainabilityRules,
  ]) {
    assert.deepEqual(Object.keys(descriptions).sort(), Object.keys(impactByRule).sort());
    for (const text of Object.values(descriptions)) assert.match(text, /^[^\n]{10,140}\.$/);
  }
});

test('a rule without a registered description is summarized by the first sentence of its message', () => {
  const report = {
    findings: [{ file: 'a.ts', line: 1, column: 1, ruleId: 'unregistered-rule', message: 'One. Two.' }],
  };
  const sarif = JSON.parse(formatSarif([{ pillar: 'performance', root, report }]));
  assert.equal(sarif.runs[0].tool.driver.rules[0].shortDescription.text, 'One.');
});

test('SARIF registers every security rule and formats security findings at warning or note level', () => {
  const describedRules = [...securityRules, ...securityPolyglotRules];
  assert.deepEqual(Object.keys(securityDescriptions).sort(), [...describedRules].sort());
  const findings = describedRules.map((ruleId): Finding => ({
    file: 'a.ts',
    ruleId,
    message: 'Finding details.',
  }));
  findings.push({ ...findings[0], contextualReason: 'reviewed' });
  const [run]: SarifRun[] = JSON.parse(formatSarif([{ pillar: 'security', root, report: { findings } }])).runs;
  const descriptionBySecurityRule: Record<string, string> = securityDescriptions;
  for (const { id, shortDescription, helpUri } of run.tool.driver.rules) {
    assert.match(shortDescription.text, /^[^\n]{10,140}\.$/);
    assert.equal(shortDescription.text, descriptionBySecurityRule[id]);
    assert.equal(helpUri, `https://loadwise.mintlify.app/rules/security/${id}`);
  }
  assert.deepEqual(
    run.tool.driver.rules.map(({ id }: SarifRule) => id),
    describedRules,
  );
  assert.ok(run.results.slice(0, -1).every(({ level }) => level === 'warning'));
  assert.equal(run.results.at(-1)?.level, 'note');
});

test('github escaping follows the workflow command rules', () => {
  assert.equal(escapeData('100%\r\nnext: a,b'), '100%25%0D%0Anext: a,b');
  assert.equal(escapeProperty('a:b,c%\n'), 'a%3Ab%2Cc%25%0A');
});

test('github annotations use warning, error for contract findings and notice for contextual ones', () => {
  assert.deepEqual(formatGithub(entries).split('\n'), [
    '::warning file=a.ts,line=3,col=5,title=pg-query-in-loop::Slow. Detail.',
    '::notice file=c.ts,line=2,col=2,title=pg-query-in-loop::Test.',
    '::error file=b.ts,line=1,col=1,title=pg-transaction-on-pool::Contract broken.',
    '::error file=src/x.ts,line=9,col=1,title=folder-boundary::Boundary.',
  ]);
});

test('configured levels override the default and contextual levels in both CI formats', () => {
  // A contextual finding raised to error, and a contract finding lowered to a warning.
  const configured: ReportEntry[] = [
    { pillar: 'performance', root, report: { findings: [{ ...performanceReport.findings[1], level: 'error' }] } },
    { pillar: 'reliability', root, report: { findings: [{ ...reliabilityReport.findings[0], level: 'warn' }] } },
  ];
  assert.deepEqual(
    JSON.parse(formatSarif(configured)).runs.map(({ results }: SarifRun) => results[0].level),
    ['error', 'warning'],
  );
  assert.match(formatGithub(configured), /^::error .*\n::warning /);
});

test('github annotations escape paths and messages', () => {
  const report = { findings: [{ file: 'we:ird,name.ts', line: 1, column: 1, ruleId: 'r', message: 'a\nb%' }] };
  assert.equal(
    formatGithub([{ pillar: 'performance', root, report }]),
    '::warning file=we%3Aird%2Cname.ts,line=1,col=1,title=r::a%0Ab%25',
  );
});

test('SARIF leaves unknown rules and syntax errors without a rule help link', () => {
  const findings = ['unknown-rule', 'syntax-error', 'constructor'].map((ruleId) => ({
    ruleId,
    file: 'fixture.ts',
    line: 1,
    column: 1,
    message: 'Fixture message.',
  }));
  const sarif: SarifLog = JSON.parse(formatSarif([{ pillar: 'performance', root, report: { findings } }]));
  const rules = sarif.runs[0].tool.driver.rules;
  assert.deepEqual(
    rules.map(({ id }) => id),
    ['unknown-rule', 'syntax-error', 'constructor'],
  );
  assert.ok(rules.every((rule) => !Object.hasOwn(rule, 'helpUri')));
  assert.equal(rules[2].shortDescription.text, 'Fixture message.');
  assert.ok(sarif.runs[0].results.every((result) => !Object.hasOwn(result, 'partialFingerprints')));
});

test('sarif has one run per reported pillar with rules, levels, locations and fingerprints', () => {
  const sarif: SarifLog = JSON.parse(formatSarif(entries));
  assert.equal(sarif.version, '2.1.0');
  assert.match(sarif.$schema, /sarif-2\.1\.0/);
  assert.equal(sarif.runs.length, 3);
  const [performance, reliability, maintainability] = sarif.runs;
  assert.equal(performance.tool.driver.name, 'loadwise');
  assert.deepEqual(
    performance.tool.driver.rules.map(({ id }: SarifRule) => id),
    ['pg-query-in-loop'],
  );
  assert.equal(
    performance.tool.driver.rules[0].helpUri,
    'https://loadwise.mintlify.app/rules/performance/pg-query-in-loop',
  );
  assert.equal(performance.tool.driver.rules[0].shortDescription.text, descriptionByRule['pg-query-in-loop']);
  assert.deepEqual(
    performance.results.map(({ level }: SarifResult) => level),
    ['warning', 'note'],
  );
  assert.equal(reliability.automationDetails.id, 'loadwise/reliability/');
  assert.deepEqual(
    reliability.tool.driver.rules.map(({ id }: SarifRule) => id),
    ['pg-transaction-on-pool'],
  );
  assert.equal(
    reliability.tool.driver.rules[0].shortDescription.text,
    reliabilityRules.descriptionByRule['pg-transaction-on-pool'],
  );
  assert.equal(
    reliability.tool.driver.rules[0].helpUri,
    'https://loadwise.mintlify.app/rules/reliability/pg-transaction-on-pool',
  );
  assert.equal(reliability.results[0].level, 'error');
  assert.deepEqual(performance.results[0].partialFingerprints, { 'loadwise/findingId/v1': 'aaa111' });
  assert.deepEqual(performance.results[0].locations[0].physicalLocation.region, { startLine: 3, startColumn: 5 });
  assert.equal(performance.results[0].locations[0].physicalLocation.artifactLocation.uri, 'a.ts');
  const { uriBaseId } = performance.results[0].locations[0].physicalLocation.artifactLocation;
  assert.ok(uriBaseId);
  assert.ok(performance.originalUriBaseIds[uriBaseId].description.text);
  assert.equal(maintainability.results[0].level, 'error');
});

test('SARIF attaches external CWE tags to every security rule descriptor and no other pillar', () => {
  const securityRuleIds = Object.keys(securityImpactByRule);
  const findings = securityRuleIds.map((ruleId) => ({ file: 'app.ts', ruleId, message: 'Finding.', line: 2 }));
  const log: SarifLog = JSON.parse(
    formatSarif([
      { pillar: 'security', root, report: { findings } },
      { pillar: 'performance', root, report: { findings: [findings[0]] } },
    ]),
  );
  assert.equal(log.version, '2.1.0');
  const [security, performance] = log.runs;
  type TaggedRule = SarifRule & { properties?: { tags?: string[] } };
  const untagged = security.tool.driver.rules
    .filter(({ properties }: TaggedRule) => !properties?.tags?.some((tag) => /^external\/cwe\/cwe-\d{3,}$/.test(tag)))
    .map(({ id }: TaggedRule) => id);
  assert.deepEqual(untagged, [], 'every security rule needs a CWE id in lib/shared/formats/security-cwe.ts');
  assert.deepEqual(Object.keys(securityCwe).sort(), [...securityRuleIds].sort());
  const ruleOf = (ruleId: string): TaggedRule | undefined =>
    security.tool.driver.rules.find(({ id }: TaggedRule) => id === ruleId);
  assert.deepEqual(ruleOf('command-injection')?.properties?.tags, ['security', 'external/cwe/cwe-078']);
  assert.deepEqual(ruleOf('cookie-missing-security-flags')?.properties?.tags, [
    'security',
    'external/cwe/cwe-1004',
    'external/cwe/cwe-614',
  ]);
  assert.deepEqual(
    security.results.map(({ ruleId }) => ruleId),
    findings.map(({ ruleId }) => ruleId),
  );
  const [performanceRule]: TaggedRule[] = performance.tool.driver.rules;
  assert.equal(performanceRule.properties?.tags, undefined);
});

test('sarif locations are relative to the repository root, not the scanned folder', (context) => {
  const repository = project(context, {});
  fs.mkdirSync(path.join(repository, '.git'));
  fs.mkdirSync(path.join(repository, 'services', 'api'), { recursive: true });
  const sarif = JSON.parse(
    formatSarif([{ pillar: 'performance', root: path.join(repository, 'services', 'api'), report: performanceReport }]),
  );
  assert.equal(sarif.runs[0].results[0].locations[0].physicalLocation.artifactLocation.uri, 'services/api/a.ts');
});

test('SARIF and github omit the location of a file-less or outside finding when no fallback file exists', (context) => {
  const repository = project(context, {});
  fs.mkdirSync(path.join(repository, '.git'));
  const scanned = path.join(repository, 'packages', 'app');
  fs.mkdirSync(scanned, { recursive: true });
  const report: FormatReport = {
    findings: [
      { ruleId: 'pg-query-in-loop', message: 'No file.', id: 'nofile', target: 'db' },
      { file: '', line: 2, ruleId: 'pg-query-in-loop', message: 'Empty file.', id: 'empty' },
      { file: '../../../sibling/a.ts', line: 3, ruleId: 'pg-query-in-loop', message: 'Outside.', id: 'outside' },
      { file: path.join('src', 'a.ts'), line: 4, column: 2, ruleId: 'pg-query-in-loop', message: 'Inside.', id: 'in' },
    ],
    skippedFiles: [
      { file: '../../../sibling/b.ts', reason: 'outside' },
      { file: path.join('src', 'b.ts'), reason: 'unreadable' },
    ],
  };
  const reportEntries: ReportEntry[] = [{ pillar: 'performance', root: scanned, report }];
  const run = JSON.parse(formatSarif(reportEntries)).runs[0];
  assert.deepEqual(
    run.results.map((result: SarifResult) => result.locations),
    [
      [],
      [],
      [],
      [
        {
          physicalLocation: {
            artifactLocation: { uri: 'packages/app/src/a.ts', uriBaseId: '%SRCROOT%' },
            region: { startLine: 4, startColumn: 2 },
          },
        },
      ],
    ],
  );
  const notifications = run.invocations[0].toolExecutionNotifications;
  assert.deepEqual(
    notifications.map(({ message }: { message: { text: string } }) => message.text),
    ['Skipped ../../../sibling/b.ts: outside', 'Skipped packages/app/src/b.ts: unreadable'],
  );
  assert.equal(notifications[0].locations, undefined);
  assert.deepEqual(notifications[1].locations, [
    { physicalLocation: { artifactLocation: { uri: 'packages/app/src/b.ts', uriBaseId: '%SRCROOT%' } } },
  ]);
  assert.deepEqual(formatGithub(reportEntries).split('\n'), [
    '::warning title=pg-query-in-loop::No file.',
    '::warning title=pg-query-in-loop::Empty file.',
    '::warning title=pg-query-in-loop::Outside.',
    '::warning file=packages/app/src/a.ts,line=4,col=2,title=pg-query-in-loop::Inside.',
    '::warning title=skipped-file::outside',
    '::warning file=packages/app/src/b.ts,title=skipped-file::unreadable',
  ]);
});

test('SARIF and github attach a file-less or outside finding to line 1 of the project manifest', (context) => {
  const repository = project(context, { 'package.json': '{}', 'packages/app/package.json': '{}' });
  fs.mkdirSync(path.join(repository, '.git'));
  const scanned = path.join(repository, 'packages', 'app');
  const report: FormatReport = {
    findings: [
      { ruleId: 'pg-query-in-loop', message: 'No file.', id: 'nofile', impactLevel: 'high' },
      { file: '../../../sibling/a.ts', line: 3, ruleId: 'pg-query-in-loop', message: 'Outside.', id: 'outside' },
      { file: path.join('src', 'a.ts'), line: 4, column: 2, ruleId: 'pg-query-in-loop', message: 'Inside.', id: 'in' },
    ],
  };
  const reportEntries: ReportEntry[] = [{ pillar: 'performance', root: scanned, report }];
  const fallback = {
    physicalLocation: {
      artifactLocation: { uri: 'packages/app/package.json', uriBaseId: '%SRCROOT%' },
      region: { startLine: 1 },
    },
  };
  const results: SarifResult[] = JSON.parse(formatSarif(reportEntries)).runs[0].results;
  assert.deepEqual(
    results.map(({ locations, properties }) => ({ locations, properties })),
    [
      { locations: [fallback], properties: { impact: 'high', loadwiseLocation: 'fallback' } },
      { locations: [fallback], properties: { loadwiseLocation: 'fallback' } },
      {
        locations: [
          {
            physicalLocation: {
              artifactLocation: { uri: 'packages/app/src/a.ts', uriBaseId: '%SRCROOT%' },
              region: { startLine: 4, startColumn: 2 },
            },
          },
        ],
        properties: undefined,
      },
    ],
  );
  assert.deepEqual(formatGithub(reportEntries).split('\n'), [
    '::warning file=packages/app/package.json,line=1,title=pg-query-in-loop::No file.',
    '::warning file=packages/app/package.json,line=1,title=pg-query-in-loop::Outside.',
    '::warning file=packages/app/src/a.ts,line=4,col=2,title=pg-query-in-loop::Inside.',
  ]);
});

test('file-less findings in a polyglot project use a real manifest', (context) => {
  const directory = project(context, { 'go.mod': 'module example.org/service' });
  const findings = [{ ruleId: 'test-rule', message: 'No file.' }];
  const runs: ReportEntry[] = [{ pillar: 'performance', root: directory, report: { findings } }];
  const sarif: SarifLog = JSON.parse(formatSarif(runs));
  assert.equal(sarif.runs[0].results[0].locations[0].physicalLocation.artifactLocation.uri, 'go.mod');
});

test('SARIF falls back to the Loadwise config, then the repository package.json', (context) => {
  const repository = project(context, { 'package.json': '{}', 'packages/app/loadwise.config.json': '{}' });
  fs.mkdirSync(path.join(repository, '.git'));
  const uriFor = (scanned: string) =>
    JSON.parse(
      formatSarif([
        {
          pillar: 'performance',
          root: path.join(repository, scanned),
          report: { findings: [{ ruleId: 'pg-query-in-loop', message: 'No file.', id: 'nofile' }] },
        },
      ]),
    ).runs[0].results[0].locations[0].physicalLocation.artifactLocation.uri;
  fs.mkdirSync(path.join(repository, 'packages', 'other'));
  assert.equal(uriFor(path.join('packages', 'app')), 'packages/app/loadwise.config.json');
  assert.equal(uriFor(path.join('packages', 'other')), 'package.json');
});

test('a fallback candidate that cannot be inspected is skipped for the next one', (context) => {
  const repository = project(context, {
    'package.json': '{}',
    'packages/app/Gemfile': '',
    'packages/app/loadwise.config.json': '{}',
  });
  fs.mkdirSync(path.join(repository, '.git'));
  const loopingGemfile = path.join(repository, 'packages', 'app', 'Gemfile');
  const stat = fs.statSync;
  // throwIfNoEntry does not suppress ELOOP, which a symlink loop raises.
  context.mock.method(fs, 'statSync', (file: fs.PathLike, options?: fs.StatSyncOptions) => {
    if (file === loopingGemfile) {
      throw Object.assign(new Error('ELOOP: too many symbolic links encountered'), { code: 'ELOOP' });
    }
    return stat(file, options);
  });
  const entries: ReportEntry[] = [
    {
      pillar: 'performance',
      root: path.join(repository, 'packages', 'app'),
      report: { findings: [{ ruleId: 'pg-query-in-loop', message: 'No file.', id: 'nofile' }] },
    },
  ];
  const sarifUri = JSON.parse(formatSarif(entries)).runs[0].results[0].locations[0].physicalLocation.artifactLocation
    .uri;
  assert.equal(sarifUri, 'packages/app/loadwise.config.json');
  assert.equal(
    formatGithub(entries),
    '::warning file=packages/app/loadwise.config.json,line=1,title=pg-query-in-loop::No file.',
  );
});

test('SARIF preserves ordered evidence, sourced rule metadata and exact multi-file replacements', (context) => {
  const source = "const label = '😀old';";
  const helper = 'export const old = 1;';
  const repository = project(context, {
    'packages/app/source.ts': source + '\r\n',
    'packages/app/help #.ts': helper + '\n',
  });
  fs.mkdirSync(path.join(repository, '.git'));
  const report: FormatReport = {
    findings: [
      {
        file: 'packages/app/source.ts',
        line: 1,
        column: 4,
        endLine: 1,
        endColumn: 8,
        ruleId: 'dom-xss-sink',
        message: 'Test finding.',
        trace: [
          { file: 'packages/app/help #.ts', line: 1, text: 'Value starts here.' },
          { file: 'packages/app/source.ts', line: 1, text: 'Value reaches the reported site.' },
        ],
        related: [
          { file: 'packages/app/help #.ts', line: 1, message: 'Definition.' },
          { file: 'packages/app/source.ts', column: 10 },
        ],
        fix: {
          note: 'Update both files.',
          changes: [
            { file: 'packages/app/source.ts', line: 1, before: source, after: source.replace('old', 'new') },
            { file: 'packages/app/help #.ts', line: 1, before: helper, after: helper.replace('old', 'new') },
          ],
        },
      },
    ],
  };
  const sarif = formatSarif([
    { pillar: 'security', root: repository, repositoryDirectory: path.join(repository, 'packages/app'), report },
  ]);
  const [run] = JSON.parse(sarif).runs;
  assert.equal(run.columnKind, 'utf16CodeUnits');
  assert.equal(run.tool.driver.rules[0].defaultConfiguration.level, 'warning');
  assert.equal(run.tool.driver.rules[0].properties.impact, 'high');
  assert.deepEqual(run.tool.driver.rules[0].properties.tags, ['security', 'external/cwe/cwe-079']);
  assert.equal(run.tool.driver.rules[0].properties.precision, undefined);
  assert.equal(run.tool.driver.rules[0].properties['security-severity'], '8.0');
  const [result] = run.results;
  assert.deepEqual(result.locations[0].physicalLocation.region, {
    startLine: 1,
    startColumn: 4,
    endLine: 1,
    endColumn: 8,
  });
  const locations = result.codeFlows[0].threadFlows[0].locations;
  assert.deepEqual(
    locations.map(({ executionOrder }: { executionOrder: number }) => executionOrder),
    [0, 1],
  );
  assert.ok(!sarif.includes('Value starts here.'));
  assert.ok(!sarif.includes('Value reaches the reported site.'));
  assert.deepEqual(locations[0].location.physicalLocation.region, { startLine: 1 });
  assert.equal(result.relatedLocations[0].id, 1);
  assert.equal(result.relatedLocations[0].message.text, 'Definition.');
  assert.equal(result.relatedLocations[0].physicalLocation.artifactLocation.uri, 'packages/app/help%20%23.ts');
  assert.equal(result.relatedLocations[1].physicalLocation.region, undefined);
  assert.equal(result.fixes[0].description.text, 'Update both files.');
  const [first, second] = result.fixes[0].artifactChanges;
  assert.equal(first.artifactLocation.uri, 'packages/app/source.ts');
  assert.equal(second.artifactLocation.uri, 'packages/app/help%20%23.ts');
  assert.equal(run.artifacts[0].encoding, 'UTF-8');
  assert.equal(
    run.artifacts[0].hashes['sha-256'],
    createHash('sha256')
      .update(source + '\r\n')
      .digest('hex'),
  );
  assert.deepEqual(first.replacements, [
    {
      deletedRegion: {
        startLine: 1,
        startColumn: source.indexOf('old') + 1,
        endColumn: source.indexOf('old') + 'old'.length + 1,
      },
      insertedContent: { text: 'new' },
    },
  ]);
  assert.equal(fs.readFileSync(path.join(repository, 'packages/app/source.ts'), 'utf8'), source + '\r\n');
});

test('reports survive unreadable finding, fallback and skipped file paths', (context) => {
  const directory = project(context, { 'package.json': '{}', 'unreadable.ts': '' });
  const native = fs.realpathSync.native;
  context.mock.method(fs.realpathSync, 'native', (filename: fs.PathLike) => {
    if (filename === path.join(directory, 'unreadable.ts'))
      throw Object.assign(new Error('Mock link loop'), { code: 'ELOOP' });
    if (filename === path.join(directory, 'package.json'))
      throw Object.assign(new Error('Mock manifest permission failure'), { code: 'EACCES' });
    return native(filename);
  });
  const entry: ReportEntry = {
    pillar: 'performance',
    root: directory,
    report: {
      findings: [{ file: 'unreadable.ts', line: 1, ruleId: 'pg-query-in-loop', message: 'Still reported.' }],
      skippedFiles: [{ file: 'unreadable.ts', reason: 'Link loop.' }],
    },
  };
  const sarif = JSON.parse(formatSarif([entry]));
  assert.equal(sarif.runs[0].results[0].message.text, 'Still reported.');
  assert.deepEqual(sarif.runs[0].results[0].locations, []);
  assert.equal(sarif.runs[0].invocations[0].executionSuccessful, false);
  assert.equal(coverageNotes(entry)[0].file, undefined);
  assert.equal(coverageNotes(entry)[0].reason, 'Link loop.');
  for (const format of ['github', 'gitlab', 'checkstyle', 'junit', 'markdown', 'html'] as const)
    assert.doesNotThrow(() => renderReports(format, [entry]));
});

test('SARIF keeps findings and readable evidence when an optional path cannot be resolved', (context) => {
  const directory = project(context, {
    'source.ts': 'export const source = 1;\n',
    'evidence.ts': 'export const evidence = 2;\n',
    'unreadable.ts': 'export const unreadable = 3;\n',
  });
  const unreadable = path.join(directory, 'unreadable.ts');
  const native = fs.realpathSync.native;
  context.mock.method(fs.realpathSync, 'native', (filename: fs.PathLike) => {
    if (filename === unreadable)
      throw Object.assign(new Error('Mock evidence path permission failure'), { code: 'EACCES' });
    return native(filename);
  });
  const reports: ReportEntry[] = [
    {
      pillar: 'performance',
      root: directory,
      report: {
        findings: [
          {
            file: 'source.ts',
            ruleId: 'array-repeated-membership',
            message: 'First finding.',
            trace: [
              { file: 'unreadable.ts', line: 1, text: 'Unavailable location.' },
              { file: 'evidence.ts', line: 1, text: 'Available location.' },
            ],
            related: [
              { file: 'unreadable.ts', line: 1 },
              { file: 'evidence.ts', line: 1 },
            ],
          },
        ],
      },
    },
    {
      pillar: 'security',
      root: directory,
      report: { findings: [{ file: 'source.ts', ruleId: 'dom-xss-sink', message: 'Second finding.' }] },
    },
  ];
  const sarif = formatSarif(reports);
  const [first, second] = JSON.parse(sarif).runs;
  const [finding] = first.results;
  assert.equal(finding.locations[0].physicalLocation.artifactLocation.uri, 'source.ts');
  const locations = finding.codeFlows[0].threadFlows[0].locations;
  assert.equal(locations.length, 1);
  assert.equal(locations[0].executionOrder, 0);
  assert.equal(locations[0].location.physicalLocation.artifactLocation.uri, 'evidence.ts');
  assert.equal(finding.relatedLocations.length, 1);
  assert.equal(finding.relatedLocations[0].id, 1);
  assert.equal(finding.relatedLocations[0].physicalLocation.artifactLocation.uri, 'evidence.ts');
  assert.equal(second.results[0].message.text, 'Second finding.');
  assert.ok(!sarif.includes('unreadable.ts'));
});

test('SARIF accepts separate columns in one fix but rejects overlapping edits', (context) => {
  const directory = project(context, { 'first.ts': 'a + a;\n' });
  const first = { file: 'first.ts', line: 1, before: 'a + a;', after: 'b + a;' };
  function fixes(after: string) {
    const findings = [{ ruleId: 'test-rule', message: 'Test.', fix: { changes: [first, { ...first, after }] } }];
    return JSON.parse(formatSarif([{ pillar: 'performance', root: directory, report: { findings } }])).runs[0]
      .results[0].fixes;
  }
  const replacements = fixes('a + b;')[0].artifactChanges[0].replacements;
  assert.deepEqual(
    replacements.map(({ deletedRegion }: { deletedRegion: { startColumn: number } }) => deletedRegion.startColumn),
    [5, 1],
  );
  assert.equal(fixes('c + a;'), undefined);
  assert.equal(fixes('z;'), undefined);
});

test('SARIF omits unsafe, stale and conflicting replacement proposals without losing findings', (context) => {
  const directory = project(context, {
    'first.ts': 'a + a;\n',
    'second.ts': 'header;\nb;\ntail;\n',
    'third.ts': 'c;\n',
    'fourth.ts': 'd;\n',
    'unsafe.ts': 'old;\n',
  });
  const outside = project(context, { 'other.ts': 'd;\n' });
  fs.symlinkSync(outside, path.join(directory, 'linked'), 'junction');
  const first = { file: 'first.ts', line: 1, before: 'a + a;', after: 'b + a;' };
  const second = { file: 'second.ts', line: 2, before: 'b;', after: 'x;' };
  const third = { file: 'third.ts', line: 1, before: 'c;', after: 'y;' };
  const fourth = { file: 'fourth.ts', line: 1, before: 'd;', after: 'z;' };
  const fixes: NonNullable<Finding['fix']>[] = [
    { changes: [{ ...first, before: 'a', after: 'b' }] },
    { changes: [first], requiresReview: true },
    { changes: [{ file: 'unsafe.ts', line: 1, before: 'old;', after: 'new;' }], safety: 'unsafe' },
    { changes: [{ ...first, after: 'b;\nb;' }] },
    { changes: [{ file: 'new.ts', line: 1, before: '', after: 'x;', create: true }] },
    { changes: [{ file: 'linked/other.ts', line: 1, before: 'd;', after: 'x;' }] },
    { changes: [{ file: path.join(outside, 'other.ts'), line: 1, before: 'd;', after: 'x;' }] },
    { changes: [{ ...first, before: 'stale;', after: 'x;' }, third] },
    { changes: [{ ...second, line: 1, before: 'header;\nb;', after: 'header;\ny;' }], requiresReview: true },
    { changes: [second] },
    { changes: [first] },
    { changes: [{ ...first, after: 'c + a;' }] },
    { changes: [third] },
    { changes: [{ ...second, line: 3, before: 'tail;', after: 'done;' }] },
    { changes: [fourth] },
  ];
  const findings: Finding[] = fixes.map((fix, index) => ({
    file: 'first.ts',
    line: 1,
    column: 1,
    message: 'Test finding.',
    ruleId: 'test-rule',
    id: String(index),
    fix,
  }));
  const opened = context.mock.method(fs, 'openSync');
  const [run] = JSON.parse(formatSarif([{ pillar: 'performance', root: directory, report: { findings } }])).runs;
  assert.ok(opened.mock.calls.every(({ arguments: [file] }) => file !== path.join(outside, 'other.ts')));
  assert.equal(run.results.length, fixes.length);
  for (const result of run.results.slice(0, -2)) assert.equal(result.fixes, undefined);
  for (const result of run.results.slice(-2)) assert.equal(result.fixes.length, 1);
});

test('SARIF shares the fix verification read budget across runs and preserves findings', (context) => {
  const before = 'const limit = 1;';
  const after = 'const limit = 2;';
  const size = (1 << 20) - 1;
  const source = before + '\n' + ' '.repeat(size - before.length - 1);
  const files = Array.from({ length: 9 }, (_, index) => `source-${index}.ts`);
  const directory = project(context, Object.fromEntries(files.map((file) => [file, source])));
  const findings = files.map((file, index) => ({
    file,
    line: 1,
    ruleId: 'test-rule',
    message: 'Test finding.',
    id: String(index),
    fix: { changes: [{ file, line: 1, before, after }] },
  }));
  const firstRun = { pillar: 'performance' as const, root: directory, report: { findings: findings.slice(0, 4) } };
  const secondRun = { pillar: 'maintainability' as const, root: directory, report: { findings: findings.slice(4) } };
  const [withinBudget] = JSON.parse(formatSarif([firstRun])).runs;
  assert.equal(withinBudget.results[0].fixes.length, 1);
  const { runs }: { runs: { results: { fixes?: unknown }[] }[] } = JSON.parse(formatSarif([firstRun, secondRun]));
  assert.deepEqual(
    runs.map(({ results }) => results.length),
    [4, 5],
  );
  for (const run of runs) for (const result of run.results) assert.equal(result.fixes, undefined);
});

test('SARIF verifies proposals from different runs using a shared source snapshot', (context) => {
  const directory = project(context, { 'source.ts': 'first;\nsecond;\n' });
  const source = fs.realpathSync.native(path.join(directory, 'source.ts'));
  const opened = context.mock.method(fs, 'openSync');
  const first: Finding = {
    file: 'source.ts',
    ruleId: 'test-rule',
    message: 'First proposal.',
    fix: { changes: [{ file: 'source.ts', line: 1, before: 'first;', after: 'updateFirst;' }] },
  };
  const second: Finding = {
    file: source,
    ruleId: 'test-rule',
    message: 'Second proposal.',
    fix: { changes: [{ file: source, line: 2, before: 'second;', after: 'updateSecond;' }] },
  };
  const { runs } = JSON.parse(
    formatSarif([
      { pillar: 'performance', root: directory, report: { findings: [first] } },
      { pillar: 'maintainability', root: directory, report: { findings: [second] } },
    ]),
  );
  assert.equal(opened.mock.calls.filter(({ arguments: [file] }) => file === source).length, 1);
  assert.equal(runs[0].results[0].fixes.length, 1);
  assert.equal(runs[1].results[0].fixes.length, 1);
});

test('SARIF caps verification path lookups even when proposals name missing files', (context) => {
  const directory = project(context, { 'source.ts': 'first;\n' });
  const resolved = context.mock.method(fs.realpathSync, 'native');
  const finding: Finding = {
    file: 'source.ts',
    ruleId: 'test-rule',
    message: 'Test finding.',
    fix: { changes: [{ file: 'source.ts', line: 1, before: 'first;', after: 'updateFirst;' }] },
  };
  const missingFiles = Array.from({ length: 260 }, (_, index) => ({
    ...finding,
    fix: {
      changes: [{ file: `missing-${index}.ts`, line: 1, before: 'first;', after: 'missing;' }],
      requiresReview: true,
    },
  }));
  const [run] = JSON.parse(
    formatSarif([{ pillar: 'performance', root: directory, report: { findings: [finding, ...missingFiles] } }]),
  ).runs;
  assert.ok(
    resolved.mock.calls.filter(({ arguments: [file] }) => typeof file === 'string' && /missing-\d+\.ts$/.test(file))
      .length < missingFiles.length,
  );
  assert.equal(run.results.length, 261);
  assert.equal(run.results[0].fixes, undefined);
});

test('scanning another checkout locates source findings in the checked repository', (context) => {
  const caller = project(context, {});
  const repository = project(context, {});
  const directory = path.join(repository, 'example app');
  fs.mkdirSync(path.join(repository, '.git'));
  fs.mkdirSync(directory);
  fs.writeFileSync(path.join(directory, 'tsconfig.json'), tsconfig);
  fs.writeFileSync(path.join(directory, 'a.ts'), slowSource);
  fs.writeFileSync(path.join(directory, 'Dockerfile'), 'FROM node:22\n');
  const github = loadwise(caller, 'check', directory, '--only', 'perf,sec', '--format', 'github');
  assert.equal(github.code, 1, github.stderr);
  assert.match(github.stdout, /file=example app\/a\.ts,/);
  assert.match(github.stdout, /file=example app\/Dockerfile,/);
  for (const [command, file] of [
    ['perf', 'a.ts'],
    ['sec', 'Dockerfile'],
  ]) {
    const result = loadwise(caller, command, '-p', directory, '--format', 'sarif');
    assert.equal(result.code, 1, result.stderr);
    const locations = JSON.parse(result.stdout).runs[0].results.map(
      (result: SarifResult) => result.locations[0].physicalLocation.artifactLocation.uri,
    );
    assert.ok(locations.includes(`example%20app/${file}`), locations.join(', '));
  }
});

test('resolveFormat treats --json as --format json and rejects conflicts', () => {
  assert.equal(resolveFormat({}), 'text');
  assert.equal(resolveFormat({ json: true }), 'json');
  assert.equal(resolveFormat({ json: true, format: 'json' }), 'json');
  assert.equal(resolveFormat({ format: 'sarif' }), 'sarif');
  assert.throws(() => resolveFormat({ format: 'xml' }), /--format must be/);
  assert.throws(() => resolveFormat({ json: true, format: 'github' }), /cannot be combined/);
  assert.equal(typeof renderReports('github', []), 'string');
});

test('check --format sarif prints one run per checker and keeps the exit code', (context) => {
  const directory = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource });
  const run = loadwise(directory, 'check', '--format', 'sarif');
  assert.equal(run.code, 1, run.stderr);
  const sarif: SarifLog = JSON.parse(run.stdout);
  assert.deepEqual(
    sarif.runs.map((sarifRun: SarifRun) => sarifRun.automationDetails.id),
    ['loadwise/performance/', 'loadwise/reliability/', 'loadwise/maintainability/', 'loadwise/security/'],
  );
  assert.equal(sarif.runs[0].results.length, 3);
  for (const result of sarif.runs[0].results) {
    assert.ok(result.ruleId && result.message.text);
    assert.equal(result.locations[0].physicalLocation.artifactLocation.uri, 'a.ts');
    assert.match(result.partialFingerprints['loadwise/findingId/v1'], /^[0-9a-f]+$/);
    assert.equal(result.properties.impact, 'medium');
  }
  for (const rule of sarif.runs[0].tool.driver.rules)
    assert.equal(rule.shortDescription.text, performanceDescriptions[rule.id]);
});

test('check --format github prints annotations and check --format json matches --json', (context) => {
  const directory = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource, ...optedIn });
  const github = loadwise(directory, 'check', '--format', 'github');
  assert.equal(github.code, 1, github.stderr);
  assert.equal(github.stdout.trim().split('\n').length, 3);
  assert.match(github.stdout, /^::warning file=a\.ts,line=\d+,col=\d+,title=[a-z-]+::/);
  assert.deepEqual(loadwise(directory, 'check', '--format', 'json'), loadwise(directory, 'check', '--json'));
});

test('perf and maint accept --format and exit as before', (context) => {
  const directory = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource, ...optedIn });
  const perfGithub = loadwise(directory, 'perf', '--format', 'github');
  assert.equal(perfGithub.code, 1, perfGithub.stderr);
  assert.match(perfGithub.stdout, /^::warning file=a\.ts,/);
  const perfSarif = JSON.parse(loadwise(directory, 'perf', '--format', 'sarif').stdout);
  assert.equal(perfSarif.runs.length, 1);
  assert.equal(perfSarif.runs[0].results.length, 3);
  const maintSarif = loadwise(directory, 'maint', '--format', 'sarif');
  assert.equal(maintSarif.code, 0, maintSarif.stderr);
  assert.deepEqual(JSON.parse(maintSarif.stdout).runs[0].results, []);
  assert.equal(loadwise(directory, 'maint', '--format', 'github').stdout, '');
});

test('an unknown format or a conflict with --json exits 2', (context) => {
  const directory = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource });
  assert.equal(loadwise(directory, 'check', '--format', 'xml').code, 2);
  assert.equal(loadwise(directory, 'perf', '--json', '--format', 'sarif').code, 2);
  assert.equal(loadwise(directory, 'maint', '--json', '--format', 'github').code, 2);
});

test('sarif and github formats clamp zero, negative, or missing positions to positive integers', () => {
  const findings: Finding[] = [
    { id: 'f0', file: 'a.ts', line: 0, column: 0, ruleId: 'pg-query-in-loop', message: 'zero' },
    { id: 'fneg', file: 'a.ts', line: -3, column: -2, ruleId: 'pg-query-in-loop', message: 'neg' },
    { id: 'fmiss', file: 'a.ts', ruleId: 'pg-query-in-loop', message: 'missing' },
    { id: 'fpos', file: 'a.ts', line: 4, column: 7, ruleId: 'pg-query-in-loop', message: 'valid' },
  ];
  const report = {
    pillar: 'performance' as const,
    root: process.cwd(),
    report: { findings, summary: { total: 4 } },
  };
  const sarif = JSON.parse(renderReports('sarif', [report]));
  const regions = sarif.runs[0].results.map((result: SarifResult) => result.locations[0].physicalLocation.region);
  assert.deepEqual(regions, [
    { startLine: 1, startColumn: 1 },
    { startLine: 1, startColumn: 1 },
    { startLine: 1, startColumn: 1 },
    { startLine: 4, startColumn: 7 },
  ]);
  const githubLines = renderReports('github', [report]).split('\n');
  assert.match(githubLines[0], /line=1,col=1,/);
  assert.match(githubLines[1], /line=1,col=1,/);
  assert.match(githubLines[2], /line=1,col=1,/);
  assert.match(githubLines[3], /line=4,col=7,/);
});

test('combined CI consumer formats preserve scoped paths, fingerprint identity, and escaping', () => {
  const fixture: ReportEntry[] = [
    {
      pillar: 'security',
      root,
      report: {
        findings: [
          {
            file: 'src/a&b.ts',
            line: 3,
            column: 6,
            id: 'abcdef',
            ruleId: 'sample-rule',
            message: 'Review <node> & "string".\nSecond line.',
            impactLevel: 'high',
          },
        ],
        skippedFiles: [{ file: 'src/skipped.ts', reason: 'Unknown <syntax>' }],
      },
    },
    {
      pillar: 'maintainability',
      root,
      report: { findings: [{ file: 'src/m.ts', ruleId: 'second-rule', message: 'Other' }] },
    },
  ];
  const gitlab = JSON.parse(renderReports('gitlab', fixture));
  assert.deepEqual(gitlab[0], {
    description: 'Review <node> & "string".\nSecond line.',
    check_name: 'sample-rule',
    fingerprint: 'abcdef',
    severity: 'critical',
    location: { path: 'src/a&b.ts', lines: { begin: 3 } },
  });
  assert.match(gitlab[1].fingerprint, /^[a-f0-9]{64}$/);
  assert.deepEqual(JSON.parse(renderReports('gitlab', [])), []);

  const junit = renderReports('junit', fixture);
  assert.match(junit, /testsuites tests="3" failures="2"/);
  assert.match(junit, /name="security" tests="2" failures="1"/);
  assert.match(junit, /file="src\/a&amp;b.ts"/);
  assert.match(junit, /<skipped message="Unknown &lt;syntax&gt;"\/>/);
  assert.match(junit, /Review &lt;node&gt; &amp; &quot;string&quot;./);
  assert.match(renderReports('junit', []), /tests="0" failures="0"/);

  const checkstyle = renderReports('checkstyle', fixture);
  assert.match(checkstyle, /<file name="src\/a&amp;b.ts">/);
  assert.match(checkstyle, /line="3" column="6" severity="warning"/);
  assert.match(checkstyle, /source="loadwise.security.sample-rule"/);
  assert.match(checkstyle, /source="loadwise.coverage"/);
  assert.match(renderReports('checkstyle', []), /<checkstyle version="\d/);
});

test('combined shareable formats contain coverage and safely render markup, pipes and newlines', () => {
  const fixture: ReportEntry[] = [
    {
      pillar: 'performance',
      root,
      report: {
        findings: [
          {
            file: 'a|demo.ts',
            line: 2,
            ruleId: 'format-test',
            message: 'First | line\nSecond <img src="https://example.test">',
          },
        ],
      },
    },
    { pillar: 'security', root, report: null },
  ];
  const markdown = renderReports('markdown', fixture);
  assert.match(markdown, /1 finding/);
  assert.match(markdown, /security.*unavailable/i);
  assert.match(markdown, /a&#124;demo\.ts/);
  assert.match(markdown, /First &#124; line Second &lt;img/);

  const html = renderReports('html', fixture);
  assert.match(html, /^<!doctype html>/);
  assert.match(html, /1 finding/);
  assert.match(html, /security.*unavailable/i);
  assert.match(html, /Second &lt;img/);
  assert.doesNotMatch(html, /<img|<link|innerHTML/);
  assert.equal((html.match(/<script\b/g) ?? []).length, 2);
  assert.match(html, /<script id="loadwise-data" type="application\/json">/);
  assert.match(renderReports('html', []), /0 findings/);
  assert.match(renderReports('markdown', []), /0 findings/);
});

test('check exposes the new formats while keeping its scan exit policy', (context) => {
  const directory = project(context, { 'tsconfig.json': tsconfig, 'a.ts': slowSource });
  for (const format of ['gitlab', 'junit', 'checkstyle', 'markdown', 'html']) {
    const run = loadwise(directory, 'check', '--only', 'perf,a11y', '--format', format);
    assert.equal(run.code, 1, run.stderr);
    assert.match(run.stdout, /array-repeated-membership/);
  }
  assert.equal(loadwise(directory, 'perf', '--format', 'junit').code, 2);
});

test('CI and readable exporters keep an incomplete check visible', (context) => {
  const directory = project(context, { 'tsconfig.json': '{"compilerOptions":{"module":7}}', 'a.ts': 'export {};\n' });
  for (const format of ['gitlab', 'junit', 'checkstyle', 'markdown', 'html']) {
    const run = loadwise(directory, 'check', '--only', 'perf,a11y', '--format', format);
    assert.equal(run.code, 2, run.stderr);
    assert.match(run.stderr, /Performance checker produced no result \(exit code 2\)/);
    if (format === 'gitlab') assert.deepEqual(JSON.parse(run.stdout), []);
    if (format === 'checkstyle') assert.match(run.stdout, /<checkstyle/);
    if (format === 'junit' || format === 'markdown' || format === 'html') {
      assert.match(run.stdout, /Incomplete checker run \(exit 2\)/);
      assert.match(run.stdout, /Not applicable/);
    }
  }
});

test('a batched config is a note-level SARIF notification and the run stays successful', () => {
  const report: FormatReport = { findings: [], batchedConfigs: [{ config: 'tsconfig.json', batches: 3 }] };
  const run = JSON.parse(formatSarif([{ pillar: 'security', root: process.cwd(), report }])).runs[0];
  assert.equal(run.invocations[0].executionSuccessful, true);
  assert.deepEqual(run.invocations[0].toolExecutionNotifications, [
    {
      level: 'note',
      message: {
        text: 'tsconfig.json: analysed in 3 batches to fit memory; cross-file findings between batches may be missing.',
      },
    },
  ]);
});
