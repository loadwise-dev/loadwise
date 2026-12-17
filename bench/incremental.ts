// Checks that cached and changed-line scans agree with a clean full scan after realistic edits.
// Each step edits a Git fixture, then compares, over the same scope:
// - a warm full scan (scan cache enabled, filled by the previous step) with a clean full scan (cache off);
// - `check --uncommitted` with the clean full scan's findings on the changed lines.
// Usage: npm run build && node dist/bench/incremental.js [--keep]
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { performance } from 'node:perf_hooks';
import { cleanupBenchmarkFixture } from './cleanup.js';

const bin = path.resolve(import.meta.dirname, '../bin/loadwise.js');
const reportKeys = ['performance', 'reliability', 'maintainability', 'security', 'accessibility'] as const;

interface ReportedFinding {
  file: string;
  line: number;
  ruleId: string;
  id?: string;
}

type CheckerReport =
  | { scannedFiles?: number; findings?: ReportedFinding[]; skippedRules?: string[]; partialRules?: string[] }
  | null
  | undefined;
type Report = Partial<Record<(typeof reportKeys)[number], CheckerReport>> & { _coverage?: unknown };

interface Step {
  name: string;
  apply(root: string): void;
  /** A finding (rule id and file) the clean full scan must report after the step, so a step cannot pass vacuously. */
  expect?: { ruleId: string; file: string; present: boolean };
}

const write = (root: string, name: string, text: string) => {
  fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
  fs.writeFileSync(path.join(root, name), text);
};

const membershipLoop = (name: string) =>
  [
    `export function ${name}(orders: { customerId: number }[], request: { body: { allowed: number[] } }) {`,
    '  const allowed = request.body.allowed;',
    '  return orders.filter((order) => allowed.includes(order.customerId));',
    '}',
    '',
  ].join('\n');

const steps: Step[] = [
  {
    name: 'edit adds a finding',
    apply: (root) => fs.appendFileSync(path.join(root, 'src/orders.ts'), '\n' + membershipLoop('visibleOrders')),
    expect: { ruleId: 'array-repeated-membership', file: 'src/orders.ts', present: true },
  },
  {
    name: 'edit in one file creates a cycle reported across files',
    apply: (root) =>
      fs.appendFileSync(path.join(root, 'src/b.ts'), "\nimport { a } from './a.js';\nexport const c = a;\n"),
    expect: { ruleId: 'dependency-cycle', file: 'src/a.ts', present: true },
  },
  {
    name: 'delete a file with a finding',
    apply: (root) => fs.rmSync(path.join(root, 'src/legacy.ts')),
    expect: { ruleId: 'array-repeated-membership', file: 'src/legacy.ts', present: false },
  },
  {
    name: 'rename a file with a finding',
    apply: (root) => fs.renameSync(path.join(root, 'src/report.ts'), path.join(root, 'src/summary.ts')),
    expect: { ruleId: 'array-repeated-membership', file: 'src/summary.ts', present: true },
  },
  {
    name: 'tsconfig change drops a folder',
    apply: (root) =>
      write(
        root,
        'tsconfig.json',
        JSON.stringify({
          ...JSON.parse(fs.readFileSync(path.join(root, 'tsconfig.json'), 'utf8')),
          exclude: ['src/generated'],
        }),
      ),
    expect: { ruleId: 'array-repeated-membership', file: 'src/generated/client.ts', present: false },
  },
  {
    name: 'loadwise config turns a rule off',
    apply: (root) =>
      write(root, 'loadwise.config.json', JSON.stringify({ rules: { 'dependency-cycle': 'off' } }) + '\n'),
    expect: { ruleId: 'dependency-cycle', file: 'src/a.ts', present: false },
  },
];

// A developer's signing key would prompt or fail on the fixture commits, and a global hooks path would run there.
const FIXTURE_COMMIT = ['-c', 'commit.gpgsign=false', '-c', 'core.hooksPath=.git/empty-hooks', 'commit', '-q', '-m'];

function git(root: string, ...args: string[]) {
  const run = spawnSync('git', ['-c', 'user.name=bench', '-c', 'user.email=bench@example.com', ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(run.status, 0, run.stderr);
  return run.stdout;
}

function makeFixture(root: string) {
  write(
    root,
    'tsconfig.json',
    JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'NodeNext', strict: true, types: [] },
      include: ['src'],
    }),
  );
  write(root, 'package.json', '{ "name": "incremental-fixture", "private": true, "type": "module" }\n');
  write(root, 'src/orders.ts', 'export const pageSize = 50;\n');
  write(root, 'src/a.ts', "import { b } from './b.js';\nexport const a = b + 1;\n");
  write(root, 'src/b.ts', 'export const b = 1;\n');
  write(root, 'src/legacy.ts', membershipLoop('legacyOrders'));
  write(root, 'src/report.ts', membershipLoop('reportOrders'));
  write(root, 'src/generated/client.ts', membershipLoop('generatedOrders'));
  for (let index = 0; index < 40; index++)
    write(root, `src/modules/module-${index}.ts`, `export const value${index} = ${index};\n`);
  git(root, 'init', '-q');
  git(root, 'add', '-A');
  git(root, ...FIXTURE_COMMIT, 'base');
}

function scan(root: string, cacheRoot: string | undefined, ...flags: string[]) {
  const started = performance.now();
  const run = spawnSync(process.execPath, [bin, 'check', '--json', ...flags], {
    cwd: root,
    encoding: 'utf8',
    maxBuffer: 1 << 28,
    windowsHide: true,
    env: {
      ...process.env,
      LOADWISE_AGENT: '0',
      // The cache behaviour under test needs the fixture's perf findings, which the strict default hides.
      LOADWISE_SHOW_UNPROVEN_RULES: '1',
      ...(cacheRoot
        ? { LOADWISE_SCAN_CACHE_ROOT: cacheRoot, LOADWISE_NO_CACHE: '0', LOADWISE_SCAN_CACHE_DEBUG: '1' }
        : { LOADWISE_NO_CACHE: '1' }),
    },
  });
  const milliseconds = performance.now() - started;
  assert.ok(run.status === 0 || run.status === 1, `check ${flags.join(' ')} exited ${run.status}\n${run.stderr}`);
  const report: Report = JSON.parse(run.stdout);
  return { report, stdout: run.stdout, stderr: run.stderr, exitCode: run.status, milliseconds };
}

function assertCacheState({ stderr, report }: ReturnType<typeof scan>, expected: 'miss' | 'hit', step: string) {
  // The backend fixture runs performance, reliability and security in one child and maintainability separately.
  for (const key of reportKeys) {
    if (key !== 'accessibility') assert.ok(report[key], `${step}: missing ${key} report`);
  }
  const events = [...stderr.matchAll(/Loadwise scan cache (hit|miss|bypass) for (\w+) at /g)].map(
    ([, action, command]) => `${command} ${action}`,
  );
  events.sort((left, right) => left.localeCompare(right));
  assert.deepEqual(events, [`maint ${expected}`, `perf ${expected}`], `${step}: incomplete cache ${expected}`);
}

function findingsOf(report: Report): ReportedFinding[] {
  return reportKeys.flatMap((key) => report[key]?.findings ?? []);
}

function scannedFiles(report: Report): string {
  return reportKeys.map((key) => `${key.slice(0, 5)}=${report[key]?.scannedFiles ?? '-'}`).join(' ');
}

// Changed line numbers per file, as `--uncommitted` sees them: tracked edits since HEAD plus whole untracked files.
function changedLines(root: string): Map<string, Set<number> | 'all'> {
  const changed = new Map<string, Set<number> | 'all'>();
  let lines: Set<number> | undefined;
  for (const line of git(root, 'diff', '-U0', '--no-renames', 'HEAD').split('\n')) {
    const file = /^\+\+\+ b\/(.+)$/.exec(line);
    if (file) {
      lines = new Set();
      changed.set(file[1], lines);
      continue;
    }
    const hunk = /^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@/.exec(line);
    if (hunk && lines) {
      for (let offset = 0; offset < Number(hunk[2] ?? 1); offset++) lines.add(Number(hunk[1]) + offset);
    }
  }
  for (const file of git(root, 'ls-files', '--others', '--exclude-standard').split('\n').filter(Boolean))
    changed.set(file, 'all');
  return changed;
}

const key = (finding: ReportedFinding) => `${finding.ruleId} ${finding.file}:${finding.line}`;

function main() {
  const keep = process.argv.includes('--keep');
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-incremental-'));
  const cacheRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-incremental-cache-'));
  const rows: Record<string, string | number>[] = [];
  try {
    makeFixture(root);
    // Fill the cache with the base state, as a developer's previous scan would.
    scan(root, cacheRoot);
    for (const step of steps) {
      step.apply(root);
      const clean = scan(root, undefined);
      const warm = scan(root, cacheRoot);
      assertCacheState(warm, 'miss', step.name);
      assert.equal(warm.exitCode, clean.exitCode, `${step.name}: the invalidated scan changed the exit code`);
      assert.equal(warm.stdout, clean.stdout, `${step.name}: the cached full scan differs from a clean scan`);
      // The edit made the warm scan a miss, so an unchanged rescan must replay every checker from the cache.
      const replay = scan(root, cacheRoot);
      assertCacheState(replay, 'hit', step.name);
      assert.equal(replay.exitCode, clean.exitCode, `${step.name}: the replayed scan changed the exit code`);
      assert.equal(replay.stdout, clean.stdout, `${step.name}: the replayed scan differs from a clean scan`);
      const cleanFindings = findingsOf(clean.report);
      if (step.expect) {
        const { ruleId, file, present } = step.expect;
        const found = cleanFindings.some((finding) => finding.ruleId === ruleId && finding.file === file);
        assert.equal(
          found,
          present,
          `${step.name}: expected ${ruleId} in ${file} to be ${present ? 'reported' : 'gone'}`,
        );
      }
      const changed = changedLines(root);
      const inScope = cleanFindings.filter((finding) => {
        const lines = changed.get(finding.file);
        return lines === 'all' || Boolean(lines?.has(finding.line));
      });
      const scoped = scan(root, undefined, '--uncommitted');
      // Rules the scoped scan says it skipped or ran only in part are left out of the comparison and listed instead.
      const uncovered = new Set(
        reportKeys.flatMap((name) => [
          ...(scoped.report[name]?.skippedRules ?? []),
          ...(scoped.report[name]?.partialRules ?? []),
        ]),
      );
      const comparable = inScope.filter((finding) => !uncovered.has(finding.ruleId));
      assert.deepEqual(
        findingsOf(scoped.report)
          .filter((finding) => !uncovered.has(finding.ruleId))
          .map(key)
          .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0)),
        comparable.map(key).sort((a, b) => (a < b ? -1 : a > b ? 1 : 0)),
        `${step.name}: --uncommitted differs from the clean scan's findings on the changed lines`,
      );
      rows.push({
        step: step.name,
        'clean ms': Math.round(clean.milliseconds),
        'invalidated ms': Math.round(warm.milliseconds),
        'unchanged hit ms': Math.round(replay.milliseconds),
        'changed-lines ms': Math.round(scoped.milliseconds),
        'full reports and exit codes': 'matched',
        findings: cleanFindings.length,
        'on changed lines': inScope.length,
        'not covered by changed-lines scan': inScope
          .filter((finding) => uncovered.has(finding.ruleId))
          .map(key)
          .join(', '),
        'changed-lines scanned files': scannedFiles(scoped.report),
      });
      git(root, 'add', '-A');
      git(root, ...FIXTURE_COMMIT, step.name);
    }
    console.table(rows);
    console.log(`All ${steps.length} steps matched a clean full scan over the same scope.`);
  } finally {
    if (keep) console.log(`Kept fixture at ${root}`);
    else cleanupBenchmarkFixture(root, () => fs.rmSync(root, { recursive: true, force: true }));
    cleanupBenchmarkFixture(cacheRoot, () => fs.rmSync(cacheRoot, { recursive: true, force: true }));
  }
}

main();
