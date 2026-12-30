import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import {
  checkRecord,
  evaluate,
  median,
  parseGcTrace,
  parseWork,
  runGate,
  summarizeRun,
  updatedBudget,
} from './cpu-gate.mjs';

const pinned = JSON.parse(
  fs.readFileSync(path.join(import.meta.dirname, '../../bench/corpus/manifest.json'), 'utf8'),
).repos.find(({ name }) => name === 'rallly').commit;

const gcLine = (cycle, cpu) =>
  `gc ${cycle} @0.5s 3%: 0.010+2.0+0.020 ms clock, ${cpu} ms cpu, 40->42->20 MB, 44 MB goal, 0 MB stacks, 0 MB globals, 4 P`;

function record({ args = ['check', '--json'], status = 0, user = 2, system = 0.5, gcTrace = [] } = {}) {
  return { args, status, userSeconds: user, systemSeconds: system, gcTrace };
}

function summary(engineCpuSeconds, { parses = 100, fileLoads = 120 } = {}) {
  return {
    engineCpuSeconds,
    userSeconds: engineCpuSeconds * 0.9,
    systemSeconds: engineCpuSeconds * 0.1,
    gcCpuSeconds: engineCpuSeconds * 0.2,
    gcIdleSeconds: engineCpuSeconds * 0.05,
    gcCycles: 10,
    parses,
    fileLoads,
    phasesMs: { configMs: 10, buildMs: 200, bindMs: 50, rulesMs: 700 },
  };
}

function budgetFixture(context, budget) {
  const folder = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-cpu-budget-'));
  context.after(() => fs.rmSync(folder, { recursive: true, force: true }));
  const file = path.join(folder, 'cpu-budget.json');
  fs.writeFileSync(file, JSON.stringify(budget, null, 2) + '\n');
  return file;
}

function gate(argv, measurements, platform = 'linux-x64') {
  const queue = [...measurements];
  const lines = [];
  const code = runGate(argv, {
    measure: () => {
      const next = queue.shift();
      if (next instanceof Error) throw next;
      return next;
    },
    platform,
    log: (line) => lines.push(line),
    now: new Date('2026-12-20T12:00:00Z'),
  });
  return { code, output: lines.join('\n'), unused: queue.length };
}

const baseBudget = (platforms) => ({ tolerance: 0.25, counterTolerance: 0.02, projectCommit: pinned, platforms });

test('gc trace lines give the cycles and the collector CPU of every class, idle marking included', () => {
  const trace = parseGcTrace([
    gcLine(1, '0.10+1.0/4.0/2.0+0.40'),
    'not a gc line',
    `${gcLine(2, '1+2/3/4+5')} (forced)`,
  ]);
  assert.equal(trace.cycles, 2);
  assert.ok(Math.abs(trace.cpuSeconds - (7.5 + 15) / 1000) < 1e-9);
  assert.ok(Math.abs(trace.idleSeconds - (2 + 4) / 1000) < 1e-9);
});

test('a run takes CPU and GC from the engine process and counters and phases from its work line', () => {
  const work = parseWork(
    'scans 1s (maint 1ms), finish 2ms\n{"configMs":1,"buildMs":30,"rulesMs":100,"parses":42,"fileLoads":48}\n',
  );
  const run = summarizeRun(record({ user: 4, system: 1.5, gcTrace: [gcLine(1, '0+500/500/0+0')] }), work);
  assert.equal(run.engineCpuSeconds, 5.5);
  assert.equal(run.gcCpuSeconds, 1);
  assert.equal(run.gcCycles, 1);
  assert.equal(run.parses, 42);
  assert.equal(run.fileLoads, 48);
  assert.deepEqual(run.phasesMs, { configMs: 1, buildMs: 30, bindMs: 0, rulesMs: 100 });
  assert.throws(() => parseWork(''), /reported no work/);
});

test('a whole check may report findings, and every other exit or engine form fails', () => {
  checkRecord(record({ status: 0 }));
  checkRecord(record({ status: 1 }));
  for (const status of [2, 3, -1])
    assert.throws(() => checkRecord(record({ status })), new RegExp(`exited with ${status}`));
  assert.throws(() => checkRecord(record({ args: ['serve'] })), /did not run the whole check/);
});

test('the probe rejects invalid CPU or work counters but accepts omitted zero counters', () => {
  for (const user of [-1, '1', NaN, Infinity]) assert.throws(() => checkRecord(record({ user })), /userSeconds/);
  assert.throws(() => checkRecord(record({ user: 0, system: 0 })), /no CPU/);
  checkRecord(record({ system: 0 }));
  assert.equal(summarizeRun(record(), { parses: 1 }).fileLoads, 0);
  for (const parses of [-1, null, 1.5, '1']) assert.throws(() => summarizeRun(record(), { parses }), /parses/);
});

test('malformed budgets cannot silently disable the CPU or counter gates', () => {
  const run = (entry, overrides = {}) =>
    evaluate({ ...baseBudget({ 'linux-x64': entry }), ...overrides }, 'linux-x64', [summary(10)], pinned);
  for (const engineCpuSeconds of [undefined, null, 0, -1, '10', Infinity]) {
    assert.throws(() => run({ engineCpuSeconds }), /engineCpuSeconds/);
  }
  const cpu = { engineCpuSeconds: 10 };
  assert.throws(() => run(cpu, { platforms: [] }), /platforms/);
  assert.throws(() => run({ ...cpu, tolerance: '0.25' }), /tolerance/);
  assert.throws(() => run(cpu, { tolerance: -1 }), /tolerance/);
  assert.throws(() => run({ ...cpu, parses: '100' }), /parses/);
  assert.throws(() => run({ ...cpu, parses: 100 }, { counterTolerance: undefined }), /counterTolerance/);
  assert.equal(run({ ...cpu, tolerance: 0 }, { counterTolerance: undefined }).status, 'pass');
  assert.equal(run({ ...cpu, parses: 0 }).status, 'fail');
});

test('validation errors describe the field without repeating input values', () => {
  const invalid = 'untrusted-input';
  const evaluateEntry = (entry) => evaluate(baseBudget({ [invalid]: entry }), invalid, [summary(10)], pinned);
  assert.throws(() => summarizeRun(record(), { parses: invalid }), {
    message: 'Invalid parses count. Expected a non-negative safe integer.',
  });
  assert.throws(() => evaluateEntry({ engineCpuSeconds: 10, tolerance: invalid }), {
    message: 'Invalid CPU budget tolerance. Expected a non-negative finite number that yields a finite limit.',
  });
  assert.throws(() => evaluateEntry({ engineCpuSeconds: invalid }), {
    message: 'Invalid engineCpuSeconds budget. Expected a positive finite number.',
  });
});

test('the median ignores an outlier run', () => {
  assert.equal(median([10, 50, 11]), 11);
  assert.equal(median([10, 12, 11, 13]), 11.5);
});

test('the engine CPU fails only above budget plus tolerance', () => {
  const budget = baseBudget({ 'linux-x64': { engineCpuSeconds: 10 } });
  assert.equal(evaluate(budget, 'linux-x64', [summary(12), summary(12.4), summary(30)], pinned).status, 'pass');
  const over = evaluate(budget, 'linux-x64', [summary(12.6), summary(13), summary(9)], pinned);
  assert.equal(over.status, 'fail');
  assert.match(over.problems[0], /engine CPU 12\.60s is over the budget of 10s \+ 25% = 12\.50s/);
  const tighter = baseBudget({ 'linux-x64': { engineCpuSeconds: 10, tolerance: 0.1 } });
  assert.equal(evaluate(tighter, 'linux-x64', [summary(11.5)], pinned).status, 'fail');
});

test('extra parses or file loads fail even within the CPU budget', () => {
  const budget = baseBudget({ 'linux-x64': { engineCpuSeconds: 10, parses: 100, fileLoads: 120 } });
  assert.equal(evaluate(budget, 'linux-x64', [summary(10, { fileLoads: 122 })], pinned).status, 'pass');
  const doubled = evaluate(budget, 'linux-x64', [summary(10, { fileLoads: 240 })], pinned);
  assert.equal(doubled.status, 'fail');
  assert.match(doubled.problems[0], /fileLoads 240 is over the baseline of 120/);
});

test('a platform without a budget and a budget for another pin are told apart', () => {
  assert.equal(evaluate(baseBudget({}), 'linux-x64', [summary(10)], pinned).status, 'unbaselined');
  const stale = { ...baseBudget({ 'linux-x64': { engineCpuSeconds: 10 } }), projectCommit: '0'.repeat(40) };
  assert.equal(evaluate(stale, 'linux-x64', [summary(10)], pinned).status, 'stale');
});

test('the human report identifies the runner CPU when available', (context) => {
  const file = budgetFixture(context, baseBudget({ 'linux-x64': { engineCpuSeconds: 10 } }));
  const report = () => gate(['--budget', file, '--warmup', '0'], [summary(10), summary(10), summary(10)]).output;
  const processors = context.mock.method(os, 'cpus', () => [{ model: 'Sample CPU' }, { model: 'Sample CPU' }]);
  assert.match(report(), /Runner CPU: Sample CPU \(2 logical processors\)/);
  processors.mock.mockImplementation(() => []);
  assert.doesNotMatch(report(), /Runner CPU:/);
});

test('the gate passes within budget and fails over it, after the warm-up run', (context) => {
  const file = budgetFixture(
    context,
    baseBudget({ 'linux-x64': { engineCpuSeconds: 10, parses: 100, fileLoads: 120 } }),
  );
  const before = fs.readFileSync(file, 'utf8');
  const within = gate(['--budget', file], [summary(99), summary(10), summary(11), summary(12)]);
  assert.equal(within.code, 0);
  assert.equal(within.unused, 0);
  assert.match(within.output, /3 runs/);
  assert.match(within.output, /median engine CPU 11\.00s/);
  assert.match(within.output, /PASS \(\+10\.0%\)/);
  assert.match(within.output, /build 200 ms, bind 50 ms, rules 700 ms/);
  const over = gate(['--budget', file, '--warmup', '0'], [summary(13), summary(14), summary(15)]);
  assert.equal(over.code, 1);
  assert.match(over.output, /FAIL \(\+40\.0%\)/);
  assert.equal(fs.readFileSync(file, 'utf8'), before);
});

test('an unbaselined platform passes with a note and writes the proposed entry', (context) => {
  const file = budgetFixture(context, baseBudget({}));
  const out = path.join(path.dirname(file), 'measurement.json');
  const result = gate(['--budget', file, '--measurement-out', out], [summary(1), summary(8), summary(9), summary(10)]);
  assert.equal(result.code, 0);
  assert.match(result.output, /No CPU budget for linux-x64 yet/);
  const measurement = JSON.parse(fs.readFileSync(out, 'utf8'));
  assert.equal(measurement.evaluation.status, 'unbaselined');
  assert.equal(measurement.proposedEntry.engineCpuSeconds, 9);
  assert.equal(measurement.runs.length, 3);
});

test('a stale budget fails until it is re-baselined', (context) => {
  const file = budgetFixture(context, {
    ...baseBudget({ 'linux-x64': { engineCpuSeconds: 10 } }),
    projectCommit: '0'.repeat(40),
  });
  const result = gate(['--budget', file, '--warmup', '0'], [summary(10), summary(10), summary(10)]);
  assert.equal(result.code, 1);
  assert.match(result.output, /re-baseline every platform/);
});

test('update records the median of five runs for the platform and keeps the others and its tolerance', (context) => {
  const file = budgetFixture(
    context,
    baseBudget({
      'linux-x64': { engineCpuSeconds: 10, tolerance: 0.3 },
      'win32-x64': { engineCpuSeconds: 7 },
    }),
  );
  assert.throws(() => gate(['--budget', file, '--update', '--runs', '3'], []), /at least 5 runs/);
  const runs = [
    summary(50),
    summary(20),
    summary(21),
    summary(19, { parses: 90, fileLoads: 95 }),
    summary(22),
    summary(18),
  ];
  const result = gate(['--budget', file, '--update'], runs);
  assert.equal(result.code, 0);
  assert.equal(result.unused, 0);
  assert.match(result.output, /Updated .*cpu-budget\.json for linux-x64: 20s\./);
  const updated = JSON.parse(fs.readFileSync(file, 'utf8'));
  assert.equal(updated.platforms['win32-x64'].engineCpuSeconds, 7);
  const entry = updated.platforms['linux-x64'];
  assert.equal(entry.engineCpuSeconds, 20);
  assert.equal(entry.gcCpuSeconds, 4);
  assert.equal(entry.runs, 5);
  assert.equal(entry.tolerance, 0.3);
  assert.equal(entry.measuredOn, '2026-12-20');
  assert.equal(entry.parses, 100);
  assert.equal(gate(['--budget', file, '--warmup', '0'], [summary(24), summary(25), summary(26)]).code, 0);
  assert.equal(gate(['--budget', file, '--warmup', '0'], [summary(27), summary(27), summary(27)]).code, 1);
});

test('update fills in a platform without a budget and says nothing about the missing one', (context) => {
  const file = budgetFixture(context, baseBudget({}));
  const result = gate(
    ['--budget', file, '--update', '--warmup', '0'],
    [10, 11, 12, 13, 14].map((cpu) => summary(cpu)),
  );
  assert.equal(result.code, 0);
  assert.doesNotMatch(result.output, /No CPU budget/);
  assert.equal(JSON.parse(fs.readFileSync(file, 'utf8')).platforms['linux-x64'].engineCpuSeconds, 12);
});

test('a failed measurement run is retried once, and a second failure stops the gate', (context) => {
  const file = budgetFixture(context, baseBudget({ 'linux-x64': { engineCpuSeconds: 10 } }));
  const lost = new Error('the check was lost');
  const retried = gate(['--budget', file, '--warmup', '0'], [summary(10), lost, summary(10), summary(10)]);
  assert.equal(retried.code, 0);
  assert.equal(retried.unused, 0);
  assert.match(retried.output, /A measurement run failed and is retried once: the check was lost/);
  assert.throws(() => gate(['--budget', file, '--warmup', '0'], [lost, lost]), /the check was lost/);
});

test('a re-baseline on a new pin drops the other platforms, which no longer apply', () => {
  const budget = { ...baseBudget({ 'linux-x64': { engineCpuSeconds: 10 }, 'win32-x64': { engineCpuSeconds: 7 } }) };
  const moved = updatedBudget(budget, 'linux-x64', { engineCpuSeconds: 12 }, 'f'.repeat(40));
  assert.deepEqual(Object.keys(moved.platforms), ['linux-x64']);
  assert.equal(moved.projectCommit, 'f'.repeat(40));
});

test('invalid run counts are rejected', () => {
  assert.throws(() => gate(['--runs', '0'], []), /--runs must be a whole number >= 1/);
  assert.throws(() => gate(['--warmup', 'x'], []), /--warmup must be a whole number >= 0/);
  const unexpected = new Error('an invalid run count must not start measuring');
  for (const flag of ['--runs', '--warmup']) {
    assert.throws(() => gate([flag, '9'.repeat(400)], [unexpected, unexpected]), /must be a whole number/);
  }
});
