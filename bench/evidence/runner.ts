// After building, run npm run bench:evidence -- [--json].
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { inspectPlan } from '../../lib/performance/evidence/plans.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { requireProgram } from '../../scripts/find-program.js';

type Profile = 'migrations' | 'contracts' | 'plans';

interface EvidenceCase {
  profile: Profile;
  id: string;
  expected: string[];
  findings: { ruleId: string }[];
}

interface Summary {
  expectedFindings: number;
  matchedFindings: number;
  unexpectedFindings: number;
  cleanControls: number;
  passedControls: number;
}

interface CliReport {
  scannedFiles: number;
  findings: { file: string; ruleId: string }[];
}

function cliReport(args: string[], cwd: string): CliReport {
  const run = spawnSync(process.execPath, [packagePath('dist/bin/loadwise.js'), ...args, '--json'], {
    cwd,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_AGENT: '0' },
    timeout: 30_000,
  });
  if (run.error) throw run.error;
  if ((run.status !== 0 && run.status !== 1) || !run.stdout) throw new Error(run.stderr || `${args.join(' ')} failed`);
  const report: CliReport = JSON.parse(run.stdout);
  if (
    !Array.isArray(report?.findings) ||
    report.findings.some((finding) => typeof finding?.file !== 'string' || typeof finding.ruleId !== 'string')
  )
    throw new Error(`${args.join(' ')} did not print a findings report`);
  return report;
}

const migrationInputs: [string, string[]][] = [
  ['bench/evidence/fixtures/postgres-breaking.sql', ['migration-breaking-drop', 'migration-index-not-concurrent']],
  ['test/performance/fixtures/sql/prisma-migration.sql', []],
  ['test/performance/fixtures/sql/drizzle-migration.sql', []],
];

function migrationCases(): EvidenceCase[] {
  const files = migrationInputs.map(([file]) => file);
  const cwd = packagePath('bench', 'evidence');
  const report = cliReport(
    ['rel', 'migrations', ...files.map((file) => packagePath(file)), '--dialect', 'postgres'],
    cwd,
  );
  if (report.scannedFiles !== files.length) throw new Error('Migration report did not cover the requested fixtures');
  const findings = report.findings.map((finding) => ({
    ...finding,
    file: path.relative(packagePath(), path.resolve(cwd, finding.file)).replaceAll(path.sep, '/'),
  }));
  if (findings.some((finding) => !files.includes(finding.file)))
    throw new Error('Migration report did not cover the requested fixtures');
  return migrationInputs.map(([file, expected]) => ({
    profile: 'migrations',
    id: file,
    expected,
    findings: findings.filter((finding) => finding.file === file),
  }));
}

interface ContractParameter {
  in: string;
  name: string;
  schema: { type: string };
  required?: boolean;
}

function contractDocument(parameters: ContractParameter[] = []) {
  return JSON.stringify({
    openapi: '3.0.0',
    paths: { '/orders': { get: { parameters, responses: { 200: { description: 'Orders' } } } } },
  });
}

function git(cwd: string, ...args: string[]): void {
  const identity = ['-c', 'user.name=bench', '-c', 'user.email=bench@example.com', '-c', 'commit.gpgsign=false'];
  const run = spawnSync(requireProgram('git'), [...identity, '-c', 'core.hooksPath=.git/no-hooks', ...args], {
    cwd,
    encoding: 'utf8',
    timeout: 30_000,
  });
  if (run.status !== 0) throw run.error ?? new Error(run.stderr);
}

// `rel contracts` compares the working tree with a commit, so each revision is written over a committed original.
function contractCases(): EvidenceCase[] {
  const limit = { in: 'query', name: 'limit', schema: { type: 'integer' } };
  const revisions: [string, string, string[]][] = [
    ['remove-order-operation', JSON.stringify({ openapi: '3.0.0', paths: {} }), ['api-removed-operation']],
    ['require-order-limit', contractDocument([{ ...limit, required: true }]), ['api-required-input']],
    ['add-optional-order-limit', contractDocument([limit]), []],
  ];
  const repository = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-evidence-'));
  const document = path.join(repository, 'openapi.json');
  try {
    fs.writeFileSync(document, contractDocument());
    git(repository, 'init', '-q');
    git(repository, 'add', '-A');
    git(repository, 'commit', '-q', '-m', 'base');
    return revisions.map(([id, revision, expected]) => {
      fs.writeFileSync(document, revision);
      const { scannedFiles, findings } = cliReport(['rel', 'contracts'], repository);
      if (
        scannedFiles !== 1 ||
        findings.some(({ file }) => path.relative(document, path.resolve(repository, file)) !== '')
      )
        throw new Error(`Contract report did not cover the requested revision: ${id}`);
      return { profile: 'contracts', id, expected, findings };
    });
  } finally {
    fs.rmSync(repository, { recursive: true, force: true });
  }
}

function planCases(): EvidenceCase[] {
  const load = (file: string): unknown => JSON.parse(fs.readFileSync(packagePath('examples', file), 'utf8'));
  const plans: [string, unknown, string[]][] = [
    ['postgres-selective-sequential-scan', load('postgres-plan.json'), ['pg-sequential-scan']],
    ['postgres-index-scan', { Plan: { 'Node Type': 'Index Scan', 'Actual Rows': 1, 'Actual Loops': 1 } }, []],
    ['mongo-selective-collection-scan', load('mongo-plan.json'), ['mongo-collection-scan']],
    [
      'mongo-index-scan',
      {
        executionStats: {
          executionSuccess: true,
          nReturned: 1,
          totalDocsExamined: 1,
          executionStages: { stage: 'FETCH', nReturned: 1, docsExamined: 1, inputStage: { stage: 'IXSCAN' } },
        },
      },
      [],
    ],
  ];
  return plans.map(([id, document, expected]) => ({
    profile: 'plans',
    id,
    expected,
    findings: inspectPlan(document).findings,
  }));
}

const profiles: Partial<Record<Profile, Summary>> = {};
const cases = [...migrationCases(), ...contractCases(), ...planCases()].map(({ profile, id, expected, findings }) => {
  const summary = (profiles[profile] ??= {
    expectedFindings: 0,
    matchedFindings: 0,
    unexpectedFindings: 0,
    cleanControls: 0,
    passedControls: 0,
  });
  const unmatched = findings.map(({ ruleId }) => ruleId);
  const missing = expected.filter((ruleId) => {
    const index = unmatched.indexOf(ruleId);
    if (index === -1) return true;
    unmatched.splice(index, 1);
    return false;
  });
  const passed = missing.length === 0 && unmatched.length === 0;
  summary.expectedFindings += expected.length;
  summary.matchedFindings += expected.length - missing.length;
  summary.unexpectedFindings += unmatched.length;
  if (expected.length === 0) {
    summary.cleanControls++;
    if (passed) summary.passedControls++;
  }
  return { profile, id, expected, findings, missing, unexpected: unmatched, passed };
});

if (process.argv.includes('--json')) {
  console.log(JSON.stringify({ profiles, cases }, null, 2));
} else {
  for (const entry of cases) console.log(`${entry.passed ? 'PASS' : 'FAIL'} [${entry.profile}] ${entry.id}`);
  for (const [profile, summary] of Object.entries(profiles)) {
    console.log(
      `${profile}: ${summary.matchedFindings}/${summary.expectedFindings} expected findings, ` +
        `${summary.passedControls}/${summary.cleanControls} clean controls, ${summary.unexpectedFindings} unexpected findings`,
    );
  }
}
process.exitCode = cases.every(({ passed }) => passed) ? 0 : 1;
