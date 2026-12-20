import assert from 'node:assert/strict';
import childProcess, { type SpawnSyncOptions } from 'node:child_process';
import { syncBuiltinESMExports } from 'node:module';
import { test, type TestContext } from 'node:test';
import { checkStandaloneInGoEngine, runInGoEngine, runScanKind } from '../../lib/performance/engine/go-engine.js';
import { planGoPrograms, runGoPrograms } from '../../lib/performance/engine/go-programs.js';
import { goWorkerCount } from '../../lib/performance/parallel/concurrency.js';
import type { ProgramJob } from '../../lib/performance/parallel/program-job.js';
import type { ProgramWorkerSettings } from '../../lib/performance/parallel/program-messages.js';
import { resetCoverageNotes } from '../../lib/shared/reporting/coverage-notes.js';
import { selectSkippedRules } from '../../lib/shared/reporting/skipped-rules.js';

function mockEngine(context: TestContext, reply: (input: string) => string): void {
  const spawn = context.mock.method(
    childProcess,
    'spawnSync',
    (_binary: string, _args: string[], options: SpawnSyncOptions) => {
      assert.equal(typeof options.input, 'string');
      return { status: 0, stdout: reply(String(options.input)), stderr: '' };
    },
  );
  const previous = process.env.LOADWISE_ENGINE_BINARY;
  const previousSession = process.env.LOADWISE_INTERNAL_ENGINE_SESSION;
  process.env.LOADWISE_ENGINE_BINARY = process.execPath;
  // Each request is then one spawnSync call, which this mock answers.
  process.env.LOADWISE_INTERNAL_ENGINE_SESSION = '0';
  syncBuiltinESMExports();
  context.after(() => {
    spawn.mock.restore();
    syncBuiltinESMExports();
    if (previous === undefined) delete process.env.LOADWISE_ENGINE_BINARY;
    else process.env.LOADWISE_ENGINE_BINARY = previous;
    if (previousSession === undefined) delete process.env.LOADWISE_INTERNAL_ENGINE_SESSION;
    else process.env.LOADWISE_INTERNAL_ENGINE_SESSION = previousSession;
  });
}

const hello = { kind: 'hello', version: 4 };
function scanReplies(...replies: unknown[]): string {
  return [hello, ...replies].map((reply) => JSON.stringify(reply)).join('\n');
}

const settings: ProgramWorkerSettings = {
  pillars: ['performance'],
  reviewFixes: false,
  separatesAnalyzerSkips: false,
  sqlParser: false,
  watchesReads: false,
};

const ampleResources = { cpus: 10, freeMemoryBytes: 16 * 1024 ** 3 };

function job(sourceBytes: number, index: number) {
  return {
    index,
    sourceBytes,
    roots: [],
    inputs: [],
    settings: {},
    virtualScripts: [],
    sharesLibs: false,
    recordsSchemaToolingFiles: false,
    enablesSchemaTooling: false,
    recordsEmails: false,
  };
}

test('program, standalone and scan replies require one matching protocol greeting', (context) => {
  let greeting: unknown[] = [];
  mockEngine(context, (input) => {
    const request = JSON.parse(input);
    const answer = request.standalone
      ? { kind: 'standalone', standalone: [{ file: 'single.ts' }] }
      : request.scans
        ? { kind: 'scan', scan: 'maint', result: { findings: [] } }
        : { kind: 'error', index: 0, message: 'unexpected program result' };
    return [...greeting, answer, { kind: 'done' }].map((reply) => JSON.stringify(reply)).join('\n');
  });
  for (greeting of [
    [],
    [hello, hello],
    [{ kind: 'hello' }],
    [{ ...hello, version: '4' }],
    [{ ...hello, version: 3 }],
    [{ ...hello, version: 5 }],
  ]) {
    const program = runInGoEngine([job(1, 0)], 1, settings).get(0);
    assert.equal(program?.kind, 'error');
    assert.match(program.message, /protocol/i);
    assert.throws(() => checkStandaloneInGoEngine(['single.ts']), /protocol/i);
    assert.throws(() => runScanKind('maint', {}), /protocol/i);
  }
});

test('program and standalone requests name the rules to leave unrun only when the run skips some', (context) => {
  const requests: Record<string, unknown>[] = [];
  mockEngine(context, (input) => {
    const request = JSON.parse(input);
    requests.push(request);
    if (request.standalone)
      return scanReplies({ kind: 'standalone', standalone: [{ file: 'single.ts' }] }, { kind: 'done' });
    if (request.scans) return scanReplies({ kind: 'scan', scan: 'maint', result: { findings: [] } }, { kind: 'done' });
    return scanReplies({ kind: 'done' });
  });
  context.after(() => selectSkippedRules(false, { mayShowHiddenRule: () => false }));
  const run = () => {
    runInGoEngine([job(1, 0)], 1, settings);
    checkStandaloneInGoEngine(['single.ts']);
    runScanKind('maint', {});
  };
  run();
  assert.deepEqual(
    requests.map((request) => request.skipRules),
    [undefined, undefined, undefined],
  );
  requests.length = 0;
  selectSkippedRules(true, { mayShowHiddenRule: (ruleId) => ruleId !== 'array-repeated-find' });
  run();
  assert.deepEqual(
    requests.map((request) => request.skipRules),
    [['array-repeated-find'], ['array-repeated-find'], undefined],
  );
  selectSkippedRules(true, { mayShowHiddenRule: () => true });
  requests.length = 0;
  run();
  assert.equal(requests[0].skipRules, undefined);
});

test('Go program requests preserve explicit worker caps and the planner’s low-memory serial fallback', (context) => {
  const megabyte = 1024 * 1024;
  const sourceSizes = [3 * megabyte, 3 * megabyte, 3 * megabyte];
  const jobs = sourceSizes.map(job);
  const requested: number[] = [];
  mockEngine(context, (input) => {
    requested.push(JSON.parse(input).concurrency);
    return scanReplies({ kind: 'done' });
  });
  const lowMemory = { cpus: 16, freeMemoryBytes: megabyte };
  for (const setting of [1, 2, 'auto'] as const) runGoPrograms(jobs, setting, settings, ampleResources);
  for (const setting of [2, 'auto'] as const) runGoPrograms(jobs, setting, settings, lowMemory);
  assert.deepEqual(requested, [1, 2, 3, 1, 1]);
});

function largeProgram(): ProgramJob {
  const inputs = Array.from({ length: 1024 }, (_, index) => `/project/input-${index}.ts`);
  return {
    ...job(4 * 1024 * 1024, 7),
    config: '/project/tsconfig.json',
    inputs,
    roots: [...inputs, '/project/env.d.ts'],
    recordsEmails: true,
    recordsSchemaToolingFiles: true,
  };
}

test('Go workers use every core and budget the largest simultaneous programs', () => {
  const megabyte = 1024 * 1024;
  const many = Array<number>(12).fill(megabyte);
  assert.equal(goWorkerCount('auto', many, ampleResources), 10, 'auto uses every core');
  assert.equal(goWorkerCount('auto', many.slice(0, 3), ampleResources), 3, 'never more workers than programs');
  assert.equal(goWorkerCount(3, many, ampleResources), 3, 'an explicit count is kept');
  assert.equal(goWorkerCount(16, many, ampleResources), 12, 'up to one worker per program');
  assert.equal(goWorkerCount('off', many, ampleResources), 1);
  // 25 + 4 × 6 + 12 × 1 MB is 61 MB: three workers run everything else beside the 25 MB program.
  const lopsided = [25, 6, 6, 6, 6, ...Array<number>(12).fill(1)].map((size) => size * megabyte);
  assert.equal(goWorkerCount('auto', lopsided, ampleResources), 3, 'auto stops where the largest job sets the pace');
  assert.equal(goWorkerCount(8, lopsided, ampleResources), 8, 'an explicit count is kept past that point');
  // 600 MB of budget holds two 25 MB programs at 264 MB each, and nothing holds a program that does not fit.
  const tight = { cpus: 10, freeMemoryBytes: 1000 * megabyte };
  assert.equal(goWorkerCount('auto', Array<number>(4).fill(25 * megabyte), tight), 2);
  assert.equal(goWorkerCount(8, Array<number>(4).fill(25 * megabyte), tight), 2);
  assert.equal(goWorkerCount('auto', [200 * megabyte], tight), 1);
});

test('Go program plans split a large program per worker and keep the original roots per checker', () => {
  const source = largeProgram();
  // Two 4 MB programs fit in 240 MB of budget, so the program is split for two workers.
  assert.equal(planGoPrograms([source], 4, settings, { cpus: 10, freeMemoryBytes: 400 * 1024 * 1024 }).jobs.length, 2);
  const plan = planGoPrograms([source], 4, settings, ampleResources);
  assert.equal(plan.workers, 4);
  assert.equal(plan.jobs.length, 4);
  assert.deepEqual(
    plan.jobs.flatMap((part) => part.inputs),
    source.inputs,
  );
  for (const [position, part] of plan.jobs.entries()) {
    assert.deepEqual(part.roots, source.roots);
    assert.equal(part.sourceBytes, source.sourceBytes);
    assert.equal(part.recordsEmails, position === 0);
    assert.equal(part.recordsSchemaToolingFiles, position === 0);
  }
});

test('standalone, duplicate, virtual and serial Go inputs keep a single checker', () => {
  const source = largeProgram();
  const standalone = { ...source };
  delete standalone.config;
  const duplicate = { ...source, inputs: [...source.inputs, source.inputs[0]] };
  const virtual: ProgramJob = { ...source, virtualScripts: [['view.ts', 'const value = 1']] };
  for (const original of [standalone, duplicate, virtual]) {
    assert.deepEqual(planGoPrograms([original], 4, settings).jobs, [original]);
  }
  const shared: ProgramWorkerSettings = {
    ...settings,
    pillars: ['performance', 'reliability', 'accessibility'],
    watchesReads: true,
  };
  assert.equal(planGoPrograms([source], 4, shared, ampleResources).jobs.length, 4);
  assert.deepEqual(planGoPrograms([source], 4, { ...settings, pillars: ['accessibility'] }).jobs, [source]);
  assert.deepEqual(planGoPrograms([source], 1, settings).jobs, [source]);
});

test('Go partitions rejoin in input order with a single keyed note and all skips attached', (context) => {
  context.after(resetCoverageNotes);
  const source = largeProgram();
  mockEngine(context, (input) => {
    const request: { jobs: ProgramJob[] } = JSON.parse(input);
    assert.equal(request.jobs.length, 2);
    const replies = request.jobs.map(({ index, inputs }, position) => ({
      kind: 'outcome',
      notes: [
        ['missing-config', 'base missing'],
        ['', `part ${position}`],
      ],
      plans: [],
      outcome: {
        index,
        groups: [],
        scanned: inputs,
        skippedFiles: [{ file: inputs[0], reason: `skip ${position}` }],
        analyzerSkips: { performance: [{ file: inputs[1], reason: `failure ${position}` }] },
        unresolvedPackages: ['library', `package${position}`],
        schemaUses: [],
        toolingFunctions: [],
        modelUsage: [],
        emailRoutes: position ? [] : [['message.ts', '/send']],
      },
    }));
    return scanReplies(...replies.reverse(), { kind: 'done' });
  });
  const results = runGoPrograms([source], 2, settings, ampleResources);
  assert.deepEqual([...results.keys()], [source.index]);
  const reply = results.get(source.index);
  assert.equal(reply?.kind, 'outcome');
  assert.equal(reply.outcome.index, source.index);
  assert.equal(reply.outcome.scanned.length, source.inputs.length);
  assert.deepEqual(reply.stderr, ['base missing', 'part 0', 'part 1']);
  assert.deepEqual(reply.outcome.unresolvedPackages, ['library', 'package0', 'package1']);
  assert.deepEqual(
    reply.outcome.skippedFiles.map((file) => file.reason),
    ['skip 0', 'skip 1'],
  );
  assert.deepEqual(
    reply.outcome.analyzerSkips.performance?.map((file) => file.reason),
    ['failure 0', 'failure 1'],
  );
  assert.deepEqual(reply.outcome.emailRoutes, [['message.ts', '/send']]);
});

test('watched scans request one set of paths across programs without per-program hashes', (context) => {
  const requests: boolean[] = [];
  mockEngine(context, (input) => {
    const request = JSON.parse(input);
    assert.equal(request.omitInputs, true);
    requests.push(Boolean(request.watchInputs));
    return scanReplies({ kind: 'done' });
  });
  for (const watchesReads of [false, true]) runInGoEngine([job(1, 0)], 1, { ...settings, watchesReads });
  assert.deepEqual(requests, [false, true]);
});

test('a later program finishing first cannot consume the earlier program’s keyed warning', (context) => {
  context.after(resetCoverageNotes);
  const warning = ['missing-types', 'missing library'];
  const replies = [
    { kind: 'error', index: 9, notes: [warning, ['', 'last']] },
    { kind: 'error', index: 3, notes: [warning, ['', 'first']] },
    { kind: 'done' },
  ];
  mockEngine(context, () => scanReplies(...replies));
  const results = runInGoEngine([job(1, 3), job(2, 9)], 2, settings);
  const earlier = results.get(3);
  const later = results.get(9);
  assert.equal(earlier?.kind, 'error');
  assert.equal(later?.kind, 'error');
  assert.deepEqual(earlier.stderr, ['missing library', 'first']);
  assert.deepEqual(later.stderr, ['last']);
});

test('a completed scan kind needs its own result, including when it has no findings', (context) => {
  let result: unknown = { findings: [], scannedFiles: 0 };
  mockEngine(context, () => scanReplies({ kind: 'scan', scan: 'markup', result }, { kind: 'done' }));
  assert.deepEqual(runScanKind('markup', {}).result, result);
  for (result of [undefined, null]) {
    assert.throws(() => runScanKind('markup', {}), /no result for the markup scan/);
  }
});

test('standalone scans accept Go path separators and skip empty requests', (context) => {
  const files = ['C:\\project\\first.ts', '/project/second.ts', '/project/broken.ts'];
  const finding = { ruleId: 'swallowed-error', message: 'Empty catch.' };
  const unparsed = { failures: [{ code: 1005, line: 0 }], reasons: ['Expression expected.'] };
  const standalone = [
    { file: 'C:/project/first.ts', findings: [finding] },
    { file: files[1], deferred: true },
    { file: files[2], unparsed },
  ];
  mockEngine(context, (input) => {
    assert.deepEqual(JSON.parse(input).standalone, files);
    return scanReplies({ kind: 'standalone', standalone }, { kind: 'done' });
  });
  assert.deepEqual(checkStandaloneInGoEngine([]), []);
  assert.deepEqual(checkStandaloneInGoEngine(files), [
    { deferred: false, findings: [finding], unparsed: undefined },
    { deferred: true, findings: [], unparsed: undefined },
    { deferred: false, findings: [], unparsed },
  ]);
});

test('standalone scans reject incomplete, duplicate, malformed and mismatched replies', (context) => {
  const files = ['/project/first.ts', '/project/second.ts'];
  const [first, second] = files.map((file) => ({ file }));
  const answer = (standalone: unknown) => ({ kind: 'standalone', standalone });
  const valid = answer([first, second]);
  const done = { kind: 'done' };
  let output = '';
  mockEngine(context, () => output);
  for (const replies of [
    [valid],
    [done, valid],
    [valid, valid, done],
    [valid, done, done],
    [{ kind: 'error' }, valid, done],
    [answer([first]), done],
    [answer([second, first]), done],
    [answer([first, first]), done],
    [answer([first, { file: '/project/other.ts' }]), done],
    [answer({ length: 2 }), done],
    [answer([first, null]), done],
    [answer([first, {}]), done],
    [answer([first, { ...second, deferred: 'false' }]), done],
    [answer([first, { ...second, stderr: 'bad' }]), done],
    [answer([first, { ...second, error: 42 }]), done],
    [answer([first, { ...second, findings: [null] }]), done],
    [answer([first, { ...second, unparsed: {} }]), done],
    [answer([first, { ...second, unparsed: { failures: [{ code: 1005, line: 0 }], reasons: [] } }]), done],
    [answer([first, { ...second, plans: [{ finding: 0, plans: {} }] }]), done],
  ]) {
    output = scanReplies(...replies);
    assert.throws(() => checkStandaloneInGoEngine(files), /Go engine/, output);
  }
});
