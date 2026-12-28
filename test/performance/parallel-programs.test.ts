import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import { createRequire, syncBuiltinESMExports } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import v8 from 'node:v8';
import { tempDirectory } from '../shared/temp-project.js';
import { parseConcurrency, workerCount } from '../../lib/performance/parallel/concurrency.js';
import { mergeOutcome, type MergeTargets } from '../../lib/performance/parallel/program-merge.js';
import {
  describePolicy,
  performanceRuleFilter,
  policyRecipeOf,
  portablePolicy,
  rebuildPolicy,
} from '../../lib/performance/parallel/worker-policy.js';
import { schemaToolingTracker } from '../../lib/performance/analysis/schema-tooling.js';
import { loadSourceSettings } from '../../lib/shared/config.js';
import { attachPlans, detachPlans } from '../../lib/performance/parallel/finding-plans.js';
import { errorCausePlan, type CauseFinding } from '../../lib/reliability/error-cause-plan.js';
import { throwStringPlan, type ThrowStringFinding } from '../../lib/reliability/throw-string-plan.js';
import type { ProgramJob, ProgramOutcome } from '../../lib/performance/parallel/program-job.js';
import type { Finding, SkippedFile } from '../../lib/shared/types.js';
import type * as WorkerThreads from 'node:worker_threads';
import type { FileMap } from '../types/project-files.js';

type PlannedFinding = CauseFinding & ThrowStringFinding;

function finding(ruleId: string): Finding {
  return { ruleId, message: ruleId };
}

function job(index: number, sourceBytes = 0): ProgramJob {
  return {
    index,
    roots: [],
    inputs: [],
    settings: {},
    virtualScripts: [],
    sharesLibs: false,
    recordsSchemaToolingFiles: false,
    enablesSchemaTooling: false,
    recordsEmails: false,
    sourceBytes,
  };
}

const megabyte = 1024 * 1024;
const roomyMachine = { cpus: 16, freeMemoryBytes: 64 * 1024 * megabyte };

test('--concurrency accepts off, auto and a positive whole number', () => {
  assert.equal(parseConcurrency(undefined), undefined);
  assert.equal(parseConcurrency(''), undefined);
  assert.equal(parseConcurrency('off'), 'off');
  assert.equal(parseConcurrency('auto'), 'auto');
  assert.equal(parseConcurrency('4'), 4);
  for (const invalid of ['0', '-1', '1.5', 'many', 'missing']) {
    assert.throws(() => parseConcurrency(invalid), /--concurrency must be off, auto or a positive whole number/);
  }
});

test('off, one program or one worker keep the serial scan', () => {
  assert.equal(workerCount('off', [50 * megabyte, 50 * megabyte], roomyMachine), 0);
  assert.equal(workerCount('auto', [50 * megabyte], roomyMachine), 0);
  assert.equal(workerCount(8, [50 * megabyte], roomyMachine), 0);
  assert.equal(workerCount(1, [50 * megabyte, 50 * megabyte], roomyMachine), 0);
});

test('an explicit count is capped by the number of programs only', () => {
  assert.equal(workerCount(3, [1, 1, 1, 1, 1], roomyMachine), 3);
  assert.equal(workerCount(12, [1, 1, 1], { cpus: 2, freeMemoryBytes: megabyte }), 3);
});

test('auto uses half the cores, never more workers than programs, and only for enough parallel work', () => {
  const programs = Array.from({ length: 20 }, () => 4 * megabyte);
  assert.equal(workerCount('auto', programs, roomyMachine), 8);
  assert.equal(workerCount('auto', programs.slice(0, 3), roomyMachine), 3);
  assert.equal(workerCount('auto', [40 * megabyte, 100_000, 100_000], roomyMachine), 0, 'the others are too small');
  assert.equal(workerCount('auto', programs, { ...roomyMachine, cpus: 3 }), 0, 'one worker is no parallelism');
});

test('auto keeps the workers within free memory, sized by the largest program', () => {
  const programs = [30 * megabyte, 10 * megabyte, 10 * megabyte, 10 * megabyte];
  const tight = { cpus: 16, freeMemoryBytes: 4 * 1024 * megabyte };
  assert.equal(workerCount('auto', programs, tight), 0);
  const fewer = workerCount('auto', programs, { cpus: 16, freeMemoryBytes: 24 * 1024 * megabyte });
  assert.ok(fewer >= 2 && fewer < programs.length, `expected a memory cap below ${programs.length}, got ${fewer}`);
});

test('a policy crosses to workers only with a recipe for every function it holds', () => {
  const recipe = { settingsDirectory: '/repo' };
  const policy = { ignoredRules: ['a'], ruleOptions: () => undefined, isRuleEnabled: () => true };
  assert.deepEqual(portablePolicy(policy, recipe), {
    data: { ignoredRules: ['a'] },
    functions: ['ruleOptions', 'isRuleEnabled'],
    recipe,
  });
  assert.equal(portablePolicy({ ...policy, decide: () => true }, recipe), undefined, 'an unknown function');
  assert.equal(
    portablePolicy({ performanceRuleEnabled: () => true }, recipe),
    undefined,
    'a performance filter without its scope',
  );
  assert.equal(portablePolicy({ marker: Symbol('x') }, recipe), undefined, 'data that cannot be cloned');
  assert.equal(policyRecipeOf(policy), undefined);
  assert.equal(describePolicy(policy, recipe), policy);
  assert.equal(policyRecipeOf(policy), recipe);
  assert.equal(policyRecipeOf({ ...policy }), undefined, 'a copy is not the described policy');
});

test('a rebuilt policy has the functions the original had, from the same settings', (context) => {
  const directory = tempDirectory(context, 'loadwise-worker-policy-');
  fs.writeFileSync(
    path.join(directory, 'loadwise.config.json'),
    JSON.stringify({ rules: { 'json-stringify-in-loop': 'off' } }),
  );
  const settings = loadSourceSettings({ ignore: [] }, directory);
  const scope = { runsPerformance: true, ignore: ['node-sync-fs-in-async'], directory };
  const original = describePolicy(
    {
      minImpact: 'low' as const,
      isRuleEnabled: settings.isRuleEnabled,
      performanceRuleEnabled: performanceRuleFilter(settings, scope),
    },
    { settingsDirectory: directory, performanceRules: scope },
  );
  const recipe = policyRecipeOf(original);
  assert.ok(recipe);
  const portable = portablePolicy(original, recipe);
  assert.ok(portable);
  const rebuilt = rebuildPolicy(structuredClone(portable));
  assert.equal(rebuilt.minImpact, 'low');
  assert.equal(rebuilt.ruleOptions, undefined, 'the original had no ruleOptions');
  const file = path.join(directory, 'src', 'a.ts');
  for (const ruleId of ['json-stringify-in-loop', 'node-sync-fs-in-async', 'array-repeated-find']) {
    assert.equal(rebuilt.isRuleEnabled?.(ruleId, file), original.isRuleEnabled?.(ruleId, file), ruleId);
    assert.equal(
      rebuilt.performanceRuleEnabled?.(ruleId, file),
      original.performanceRuleEnabled?.(ruleId, file),
      ruleId,
    );
  }
  assert.equal(rebuilt.performanceRuleEnabled?.('array-repeated-find', file), true);
  assert.equal(rebuilt.performanceRuleEnabled?.('node-sync-fs-in-async', file), false, 'ignored');
  assert.equal(rebuilt.performanceRuleEnabled?.('json-stringify-in-loop', file), false, 'turned off in the config');
});

test('schema tooling plans each program as the serial record would', () => {
  const tracker = schemaToolingTracker(true, (file) => file);
  assert.deepEqual(tracker.plan(true), { recordsFiles: false, enables: false }, 'references before any program');
  assert.deepEqual(tracker.plan(false), { recordsFiles: true, enables: true });
  assert.deepEqual(tracker.plan(true), { recordsFiles: true, enables: false }, 'references after an enabled program');
  assert.deepEqual(schemaToolingTracker(false, (file) => file).plan(false), { recordsFiles: false, enables: false });
});

function outcome(overrides: Partial<ProgramOutcome>): ProgramOutcome {
  return {
    index: 0,
    findings: [],
    scanned: [],
    unresolvedPackages: [],
    skippedFiles: [],
    flowSkips: 0,
    analyzerSkips: {},
    schemaUses: [],
    emailRoutes: [],
    toolingFunctions: [],
    modelUsage: [],
    ...overrides,
  };
}

function targets(skippedFiles: SkippedFile[], added: Array<[string, boolean]>): MergeTargets {
  return {
    scanned: new Set(),
    unresolvedPackages: new Set(),
    skippedFiles,
    analyzerSkips: {},
    schemaTooling: { addUses() {} },
    emails: { addRoutes() {} },
    addFinding: (finding, merges) => added.push([finding.ruleId, merges]),
  };
}

test('a merged outcome lands where the serial scan would have put it', () => {
  const planned = { file: 'planned.vue', reason: 'no script' };
  const later = { file: 'later.vue', reason: 'no script' };
  // The main thread recorded `planned` before the first program and `later` between the two programs.
  const skippedFiles = [planned, later];
  const added: Array<[string, boolean]> = [];
  const merge = targets(skippedFiles, added);
  const first = mergeOutcome(
    outcome({
      skippedFiles: [{ file: 'a.ts', reason: 'syntax' }, planned],
      scanned: ['a.ts'],
      unresolvedPackages: ['left-pad'],
      analyzerSkips: { security: [{ file: 'b.ts', reason: 'crash' }] },
      findings: [finding('one')],
    }),
    { job: job(0), merges: false, skipOffset: 1 },
    merge,
    0,
  );
  const second = mergeOutcome(
    outcome({
      skippedFiles: [{ file: 'c.ts', reason: 'syntax' }],
      analyzerSkips: { security: [{ file: 'b.ts', reason: 'crash' }] },
      findings: [finding('two')],
    }),
    { job: job(1), merges: true, skipOffset: 2 },
    merge,
    first,
  );
  assert.equal(first, 1, 'the already recorded skip is not repeated');
  assert.equal(second, 1);
  assert.deepEqual(
    skippedFiles.map(({ file }) => file),
    ['planned.vue', 'a.ts', 'later.vue', 'c.ts'],
  );
  assert.deepEqual(merge.analyzerSkips, { security: [{ file: 'b.ts', reason: 'crash' }] });
  assert.deepEqual([...merge.scanned], ['a.ts']);
  assert.deepEqual([...merge.unresolvedPackages], ['left-pad']);
  assert.deepEqual(added, [
    ['one', false],
    ['two', true],
  ]);
});

function write(directory: string, files: FileMap) {
  for (const [name, contents] of Object.entries(files)) {
    fs.mkdirSync(path.dirname(path.join(directory, name)), { recursive: true });
    fs.writeFileSync(path.join(directory, name), contents);
  }
}

const packageSource = `import fs from 'node:fs';
export async function load(ids: string[]) {
  const out: unknown[] = [];
  for (const id of ids) {
    const response = await fetch('https://example.com/' + id);
    out.push(JSON.parse(await response.text()));
    fs.readFileSync('/tmp/' + id);
  }
  try { JSON.parse('x'); } catch {}
  return out;
}
export async function save(id: string) {
  try {
    await fetch('https://example.com/' + id);
  } catch (error) {
    throw new Error('save failed');
  }
}
export function fail() {
  throw 'failed';
}
`;

function monorepo(directory: string, packages: number) {
  const files: FileMap = { 'package.json': '{"private":true}' };
  const options = '"compilerOptions":{"target":"ES2022","module":"NodeNext","strict":true}';
  for (let index = 0; index < packages; index++) {
    files[`p${index}/package.json`] = `{"name":"p${index}"}`;
    files[`p${index}/tsconfig.json`] = `{${options},"include":["src","../shared"]}`;
    files[`p${index}/src/index.ts`] = packageSource.replace('load', `load${index}`);
  }
  // Every package also includes this file, so its findings merge across programs.
  files['shared/util.ts'] = packageSource;
  write(directory, files);
  return Array.from({ length: packages }, (_, index) => path.join(directory, `p${index}`, 'tsconfig.json'));
}

function traceWorkers(): { started: string[]; restore(): void } {
  const threads: typeof WorkerThreads = createRequire(import.meta.url)('node:worker_threads');
  const Original = threads.Worker;
  const started: string[] = [];
  threads.Worker = class TracedWorker extends Original {
    constructor(url: string | URL, options?: WorkerThreads.WorkerOptions) {
      started.push(path.basename(String(url)));
      super(url, options);
    }
  };
  syncBuiltinESMExports();
  return {
    started,
    restore() {
      threads.Worker = Original;
      syncBuiltinESMExports();
    },
  };
}

async function scanWith(concurrency: string, configs: string[], directory: string) {
  const { analyzeSources, reliabilityAnalyzers } = await import('../../lib/performance/projects.js');
  const settings = loadSourceSettings({ ignore: [] }, directory);
  const policy = describePolicy(
    { ruleOptions: settings.ruleOptions, isRuleEnabled: settings.isRuleEnabled },
    { settingsDirectory: directory },
  );
  const previous = process.env.LOADWISE_CONCURRENCY;
  process.env.LOADWISE_CONCURRENCY = concurrency;
  try {
    return analyzeSources({ project: configs, files: [], policy, analyzers: reliabilityAnalyzers, analyzerSkips: {} });
  } finally {
    if (previous === undefined) delete process.env.LOADWISE_CONCURRENCY;
    else process.env.LOADWISE_CONCURRENCY = previous;
  }
}

test('programs scanned on worker threads report exactly what the serial scan reports', async (context) => {
  const directory = tempDirectory(context, 'loadwise-parallel-');
  const configs = monorepo(directory, 4);
  const serial = await scanWith('off', configs, directory);
  const trace = traceWorkers();
  const printed: string[] = [];
  const print = console.error;
  console.error = (...parts: unknown[]) => printed.push(parts.join(' '));
  let parallel;
  try {
    parallel = await scanWith('3', configs, directory);
  } finally {
    console.error = print;
    trace.restore();
  }
  assert.deepEqual(trace.started, ['program-supervisor.js']);
  assert.deepEqual(
    printed.filter((line) => line.includes('main thread')),
    [],
    'every program ran on a worker',
  );
  assert.ok(serial.findings.length > 4, `expected findings, got ${serial.findings.length}`);
  assert.equal(JSON.stringify(parallel), JSON.stringify(serial));
  // Fix plans ride under symbol keys, which JSON does not show.
  const plansOf = (findings: readonly PlannedFinding[]) =>
    findings.map(({ [errorCausePlan]: errorCause, [throwStringPlan]: throwString }) => ({
      errorCause,
      throwString: throwString && { ...throwString, source: [throwString.source.text, throwString.source.fileName] },
    }));
  const serialPlans = plansOf(serial.findings);
  assert.ok(
    serialPlans.some(({ errorCause }) => errorCause),
    'the fixture has an error-cause plan',
  );
  assert.deepEqual(plansOf(parallel.findings), serialPlans);
});

test('symbol-keyed fix plans survive a copy to another thread', () => {
  const edit = { start: 1, end: 2, text: 'x' };
  const source = { text: 'throw "x";', fileName: '/repo/a.ts', statements: [] };
  const findings: PlannedFinding[] = [
    finding('plain'),
    { ...finding('error-rethrown-without-cause'), [errorCausePlan]: { source: 'text', edit } },
    { ...finding('throw-non-error'), [throwStringPlan]: { source, snapshot: { hash: 'h', files: [] }, edit } },
  ];
  const plans = detachPlans(findings);
  const copies: PlannedFinding[] = structuredClone(findings);
  assert.equal(Object.getOwnPropertySymbols(copies[1]).length, 0, 'a clone drops symbol keys');
  attachPlans(copies, structuredClone(plans));
  assert.deepEqual(copies[1][errorCausePlan], { source: 'text', edit });
  assert.deepEqual(copies[2][throwStringPlan], {
    source: { text: source.text, fileName: source.fileName },
    snapshot: { hash: 'h', files: [] },
    edit,
  });
  const unknownKey: Finding & Record<symbol, number> = { ...finding('other'), [Symbol('private')]: 1 };
  assert.throws(() => detachPlans([unknownKey]), /holds data a worker thread cannot return/);
});

test('fix plans of one file carry its source text across threads once', () => {
  const text = `throw "x";\n${'// padding\n'.repeat(10_000)}`;
  const source = { text, fileName: '/repo/a.ts', statements: [] };
  const planned = (start: number): PlannedFinding => ({
    ...finding('throw-non-error'),
    [throwStringPlan]: { source, snapshot: { hash: 'h', files: [] }, edit: { start, end: start + 1, text: 'x' } },
  });
  const plans = detachPlans(Array.from({ length: 100 }, (_, index) => planned(index)));
  assert.ok(v8.serialize(plans).length < 2 * text.length, 'the text is serialized once, not once per plan');
  const copies: PlannedFinding[] = Array.from({ length: 100 }, () => finding('throw-non-error'));
  attachPlans(copies, structuredClone(plans));
  assert.equal(copies[99][throwStringPlan]?.source.text, text);
});

test('a program error on a worker thread fails the scan as the serial scan does', async (context) => {
  const directory = tempDirectory(context, 'loadwise-parallel-error-');
  const configs = monorepo(directory, 3);
  fs.writeFileSync(
    configs[1],
    '{"compilerOptions":{"target":"ES2022","jsx":"preserve","jsxFactory":"h","reactNamespace":"R"},"include":["src"]}',
  );
  const failure = (concurrency: string) =>
    scanWith(concurrency, configs, directory).then(
      () => assert.fail('the scan should fail'),
      (error: unknown) => (error instanceof Error ? error.message : String(error)),
    );
  const serial = await failure('off');
  assert.match(serial, /jsxFactory|reactNamespace/);
  assert.equal(await failure('3'), serial);
});

test('jobs whose worker cannot start come back to the main thread instead of waiting forever', async () => {
  const { runInWorkers } = await import('../../lib/performance/parallel/program-pool.js');
  const results = runInWorkers([job(0, 0), job(1, 1), job(2, 2)], 2, {
    pillars: ['maintainability'],
    reviewFixes: false,
    separatesAnalyzerSkips: false,
    sqlParser: false,
    watchesReads: false,
  });
  assert.deepEqual([...results.keys()].sort(), [0, 1, 2]);
  for (const result of results.values()) {
    assert.equal(result.kind, 'lost');
    assert.match(result.kind === 'lost' ? result.reason : '', /could not start .*No maintainability analyzer/);
  }
});

const poolModule = new URL('../../lib/performance/parallel/program-pool.js', import.meta.url).href;
const unknownPillarSettings = JSON.stringify({
  pillars: ['maintainability'],
  reviewFixes: false,
  separatesAnalyzerSkips: false,
  sqlParser: false,
  watchesReads: false,
});

/** Runs two jobs through the pool in a fresh Node process started with `nodeOptions`, and returns their results. */
function poolInChildProcess(nodeOptions: string[], script: string): Array<{ kind: string; reason?: string }> {
  const child = spawnSync(process.execPath, [...nodeOptions, script], { encoding: 'utf8', timeout: 60_000 });
  assert.equal(child.signal, null, `the pool must not hang (stderr: ${child.stderr})`);
  assert.equal(child.status, 0, child.stderr);
  return JSON.parse(child.stdout);
}

function poolScript(silenceLimitMilliseconds: number): string {
  return [
    `const { runInWorkers } = await import(${JSON.stringify(poolModule)});`,
    `const job = (index) => ({ index, roots: [], inputs: [], settings: {}, virtualScripts: [], sharesLibs: false,`,
    `  recordsSchemaToolingFiles: false, enablesSchemaTooling: false, recordsEmails: false, sourceBytes: index });`,
    `const results = runInWorkers([job(0), job(1)], 2, ${unknownPillarSettings}, ${silenceLimitMilliseconds});`,
    `console.log(JSON.stringify([...results.values()]));`,
  ].join('\n');
}

test('worker threads leave out the main script options of a scan started from --eval', async () => {
  const { workerExecArgv } = await import('../../lib/performance/parallel/program-pool.js');
  assert.equal(workerExecArgv(['--max-old-space-size=4096']), undefined, 'nothing to drop: workers inherit');
  assert.deepEqual(workerExecArgv(['--input-type=module', '-e', 'code', '--enable-source-maps']), [
    '--enable-source-maps',
  ]);
  assert.deepEqual(workerExecArgv(['--input-type', 'module', '--eval=code', '-p', 'code']), []);
  const results = poolInChildProcess(['--input-type=module', '-e'], poolScript(30_000));
  assert.equal(results.length, 2);
  for (const result of results) assert.match(result.reason ?? '', /could not start .*No maintainability analyzer/);
});

test('worker threads start under --eval with a per-process option such as --max-old-space-size', () => {
  const results = poolInChildProcess(['--max-old-space-size=4096', '--input-type=module', '-e'], poolScript(30_000));
  assert.equal(results.length, 2);
  for (const result of results) assert.match(result.reason ?? '', /could not start .*No maintainability analyzer/);
});

test('jobs come back to the main thread when the worker supervisor never starts', (context) => {
  const directory = tempDirectory(context, 'loadwise-parallel-supervisor-');
  const preload = path.join(directory, 'fail-in-workers.cjs');
  fs.writeFileSync(preload, "if (!require('node:worker_threads').isMainThread) throw new Error('no workers here');\n");
  const results = poolInChildProcess(['--require', preload, '--input-type=module', '-e'], poolScript(500));
  assert.deepEqual(
    results.map((result) => [result.kind, result.reason]),
    [
      ['lost', 'the worker supervisor stopped responding'],
      ['lost', 'the worker supervisor stopped responding'],
    ],
  );
});

test('security model warnings are the same whether programs run on worker threads or not', async (context) => {
  const directory = tempDirectory(context, 'loadwise-parallel-models-');
  const configs = monorepo(directory, 2);
  write(directory, {
    'p0/src/urls.ts': 'export function toTenantPath(target: string) { return target.trim(); }\n',
    'p0/src/use.ts': "import { toTenantPath } from './urls';\nexport const path = toTenantPath(' /a ');\n",
    'p1/src/unused.ts': 'export function cleanPath(target: string) { return target.trim(); }\n',
    'loadwise.config.json': JSON.stringify({
      security: {
        models: {
          sanitizers: [
            { module: './p0/src/urls', export: 'toTenantPath', kinds: ['redirect'] },
            { module: './p1/src/unused', export: 'cleanPath', kinds: ['redirect'] },
            { module: './p1/src/missing', export: 'toTenantPath', kinds: ['redirect'] },
          ],
        },
      },
    }),
  });
  const { analyzeSources } = await import('../../lib/performance/projects.js');
  const { analyzeFile } = await import('../../lib/security/analyze.js');
  const { flushModelWarnings } = await import('../../lib/security/project-model-warnings.js');
  const settings = loadSourceSettings({ ignore: [] }, directory);
  const warnings = (concurrency: string) => {
    const policy = describePolicy(
      {
        ruleOptions: settings.ruleOptions,
        isRuleEnabled: settings.isRuleEnabled,
        projectDirectory: directory,
        completeScan: true,
        security: settings.security,
      },
      { settingsDirectory: directory },
    );
    const previous = process.env.LOADWISE_CONCURRENCY;
    process.env.LOADWISE_CONCURRENCY = concurrency;
    try {
      analyzeSources({ project: configs, files: [], policy, analyzers: [{ pillar: 'security', analyzeFile }] });
    } finally {
      if (previous === undefined) delete process.env.LOADWISE_CONCURRENCY;
      else process.env.LOADWISE_CONCURRENCY = previous;
    }
    const lines: string[] = [];
    flushModelWarnings((line) => lines.push(line));
    return lines;
  };
  const serial = warnings('off');
  assert.deepEqual(
    serial.map((line) => line.split(' ')[0]),
    ['security.models.sanitizers[1]', 'security.models.sanitizers[2]'],
    'the declaration one program uses is not warned about; the unused and the missing ones are',
  );
  assert.deepEqual(warnings('2'), serial);
});

test('check gives each checker that builds programs an equal share of cores and memory', async () => {
  const { budgetVariable, childBudget, machineResources, withChildBudget, childBudgetEnvironment } =
    await import('../../lib/performance/parallel/concurrency.js');
  const machine = { cpus: 16, freeMemoryBytes: 32 * 1024 * megabyte };
  assert.deepEqual(JSON.parse(childBudget(2, machine)), { cores: 8, memoryBytes: 16 * 1024 * megabyte });
  assert.deepEqual(JSON.parse(childBudget(0, machine)), { cores: 16, memoryBytes: 32 * 1024 * megabyte });
  const inherited = machineResources({ [budgetVariable]: JSON.stringify({ cores: 2, memoryBytes: megabyte }) });
  assert.equal(inherited.cpus, 2);
  assert.equal(inherited.freeMemoryBytes, megabyte);
  const ignored = machineResources({ [budgetVariable]: 'not json' });
  assert.ok(
    ignored.cpus >= 1 && Number.isFinite(ignored.freeMemoryBytes) && ignored.freeMemoryBytes >= 0,
    'a malformed budget is ignored',
  );
  assert.deepEqual(childBudgetEnvironment(), {}, 'no budget outside check');
  const environment = withChildBudget(4, () => childBudgetEnvironment());
  assert.ok(environment[budgetVariable], 'children spawned inside get a budget');
  const programs = Array.from({ length: 8 }, () => 4 * megabyte);
  const share = machineResources({ [budgetVariable]: JSON.stringify({ cores: 4, memoryBytes: 64 * 1024 * megabyte }) });
  const expectedCores = Math.min(os.availableParallelism(), 4);
  assert.equal(share.cpus, expectedCores);
  assert.equal(
    workerCount('auto', programs, { cpus: share.cpus, freeMemoryBytes: 64 * 1024 * megabyte }),
    expectedCores >= 4 ? 2 : 0,
    'auto halves the cores it was given when at least two workers fit',
  );
  assert.equal(workerCount(6, programs, share), 6, 'an explicit count is unchanged');
  assert.equal(workerCount('off', programs, share), 0);
});
