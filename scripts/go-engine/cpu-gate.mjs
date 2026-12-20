// The Go engine's CPU budget: a cold `loadwise check --engine go` of a pinned medium repository (Rallly, pinned in
// bench/corpus/manifest.json) must stay within the CPU seconds recorded in cpu-budget.json for this platform. It catches
// regressions that add work without changing findings, such as an analysis that is no longer memoized, a slow regular
// expression on a hot path or a file read twice.
//
//   node scripts/go-engine/cpu-gate.mjs --project <rallly checkout>   measure and compare (3 runs, median)
//   node scripts/go-engine/cpu-gate.mjs --fetch <folder>              fetch the pinned commit into <folder> first
//   node scripts/go-engine/cpu-gate.mjs --project <dir> --update      record the median of 5 runs as the budget
//
// Options: --engine <binary> (default engine/bin), --runs <n>, --warmup <n> (unmeasured runs, default 1),
// --budget <file>, --measurement-out <file> (every run and the proposed budget entry, as JSON).
//
// Only the engine processes are measured: cpu-probe/main.go stands in for the engine binary, runs the real one and
// records its user and system CPU, its GC trace and the timings of its replies. The settings that would otherwise follow
// the runner's cores and memory (GC target, memory limit, parallelism) are fixed, so the number describes the engine's
// work rather than the machine. Needs `npm run build` (dist/bin/loadwise.js) and Go (LOADWISE_GO or `go` on PATH).
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { parseArgs } from 'node:util';
import { binaryPath, goCommand, repositoryRoot, run } from './common.mjs';

const defaultBudgetFile = path.join(import.meta.dirname, 'cpu-budget.json');
const manifestFile = path.join(repositoryRoot, 'bench', 'corpus', 'manifest.json');
const probeSource = path.join(import.meta.dirname, 'cpu-probe', 'main.go');
const cli = path.join(repositoryRoot, 'dist', 'bin', 'loadwise.js');
const projectName = 'rallly';
const checkRuns = 3;
const updateRuns = 5;
const runTimeoutMs = 20 * 60 * 1000;
const recordWaitMs = 60 * 1000;
// Fixed so the runner's memory (tuneGC in engine/cmd/loadwise-engine/gc.go) and core count do not move the measurement.
const measuredEnvironment = {
  LOADWISE_ENGINE: 'go',
  LOADWISE_NO_CACHE: '1',
  LOADWISE_CONCURRENCY: '4',
  LOADWISE_MAINT_WORKERS: '2',
  GOMAXPROCS: '4',
  GOGC: '100',
  GOMEMLIMIT: 'off',
};
const phaseNames = ['configMs', 'buildMs', 'bindMs', 'rulesMs'];
const gcCpuPattern = / ([\d.]+)\+([\d.]+)\/([\d.]+)\/([\d.]+)\+([\d.]+) ms cpu/;

/**
 * GC cycles and collector CPU seconds from gctrace lines, as runtime/metrics counts /cpu/classes/gc/total, and the part
 * of it idle Ps spent marking (/cpu/classes/gc/mark/idle), which only uses cores the program left free.
 */
function parseGcTrace(lines) {
  let cpuMs = 0;
  let idleMs = 0;
  let cycles = 0;
  for (const line of lines) {
    const match = gcCpuPattern.exec(line);
    if (!match) continue;
    cycles++;
    cpuMs += match.slice(1).reduce((sum, value) => sum + Number(value), 0);
    idleMs += Number(match[4]);
  }
  return { cycles, cpuSeconds: cpuMs / 1000, idleSeconds: idleMs / 1000 };
}

/** One check's engine processes, summed: CPU, GC, and the phases and counters of the engine's reply timings. */
function summarizeRun(records) {
  const summary = {
    engineCpuSeconds: 0,
    userSeconds: 0,
    systemSeconds: 0,
    gcCpuSeconds: 0,
    gcIdleSeconds: 0,
    gcCycles: 0,
    processes: records.length,
    requests: 0,
    parses: 0,
    fileLoads: 0,
    phasesMs: Object.fromEntries(phaseNames.map((name) => [name, 0])),
  };
  for (const record of records) {
    summary.userSeconds += record.userSeconds;
    summary.systemSeconds += record.systemSeconds;
    const gc = parseGcTrace(record.gcTrace);
    summary.gcCpuSeconds += gc.cpuSeconds;
    summary.gcIdleSeconds += gc.idleSeconds;
    summary.gcCycles += gc.cycles;
    for (const { kind, timings } of record.replies) {
      if (kind === 'done') {
        summary.requests++;
        summary.parses += timings.parses ?? 0;
        summary.fileLoads += timings.fileLoads ?? 0;
      } else {
        for (const name of phaseNames) summary.phasesMs[name] += timings[name] ?? 0;
      }
    }
  }
  summary.engineCpuSeconds = summary.userSeconds + summary.systemSeconds;
  return summary;
}

function median(values) {
  const sorted = [...values].sort((a, b) => a - b);
  const middle = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[middle] : (sorted[middle - 1] + sorted[middle]) / 2;
}

/** The run whose engine CPU is the median (the lower middle one for an even count), for its breakdown. */
function medianRun(runs) {
  const sorted = [...runs].sort((a, b) => a.engineCpuSeconds - b.engineCpuSeconds);
  return sorted[Math.floor((sorted.length - 1) / 2)];
}

const round = (value, digits = 3) => Number(value.toFixed(digits));

/**
 * Compares the median run with the platform's budget. `fail` when the engine CPU is over budget × (1 + tolerance), or a
 * deterministic counter (parses, file loads) is over its baseline × (1 + counterTolerance); `unbaselined` when the
 * platform has no budget yet; `stale` when the budget was measured on another pin of the project.
 */
function evaluate(budget, platform, runs, projectCommit) {
  const entry = budget.platforms?.[platform];
  const measured = medianRun(runs);
  const cpu = median(runs.map((runSummary) => runSummary.engineCpuSeconds));
  if (!entry) return { status: 'unbaselined', cpu, measured, problems: [] };
  if (budget.projectCommit !== projectCommit)
    return {
      status: 'stale',
      cpu,
      measured,
      problems: [`the budget was measured on ${projectName} ${budget.projectCommit}, not ${projectCommit}`],
    };
  const tolerance = entry.tolerance ?? budget.tolerance;
  const limit = entry.engineCpuSeconds * (1 + tolerance);
  const problems = [];
  if (cpu > limit)
    problems.push(
      `engine CPU ${cpu.toFixed(2)}s is over the budget of ${entry.engineCpuSeconds}s + ${Math.round(tolerance * 100)}% = ${limit.toFixed(2)}s`,
    );
  for (const counter of ['parses', 'fileLoads']) {
    if (entry[counter] === undefined) continue;
    const counterLimit = entry[counter] * (1 + budget.counterTolerance);
    if (measured[counter] > counterLimit)
      problems.push(
        `${counter} ${measured[counter]} is over the baseline of ${entry[counter]} (limit ${Math.floor(counterLimit)})`,
      );
  }
  return { status: problems.length ? 'fail' : 'pass', cpu, measured, entry, limit, tolerance, problems };
}

/** The budget entry the runs propose for the platform: medians of CPU and GC, the median run's counters. */
function proposedEntry(runs, { loadwiseCommit, date }) {
  const measured = medianRun(runs);
  return {
    engineCpuSeconds: round(median(runs.map((runSummary) => runSummary.engineCpuSeconds)), 2),
    gcCpuSeconds: round(median(runs.map((runSummary) => runSummary.gcCpuSeconds)), 2),
    parses: measured.parses,
    fileLoads: measured.fileLoads,
    runs: runs.length,
    loadwiseCommit,
    measuredOn: date,
  };
}

/** The budget with the platform's entry replaced; a tolerance set for the platform is kept. */
function updatedBudget(budget, platform, entry, projectCommit) {
  const previous = budget.platforms?.[platform];
  const platforms = {
    ...budget.platforms,
    [platform]: { ...entry, ...(previous?.tolerance !== undefined && { tolerance: previous.tolerance }) },
  };
  if (budget.projectCommit !== undefined && budget.projectCommit !== projectCommit)
    for (const name of Object.keys(platforms)) if (name !== platform) delete platforms[name];
  return { ...budget, projectCommit, platforms };
}

function formatReport({ platform, projectCommit, runs, evaluation, updating = false }) {
  const seconds = (value) => `${value.toFixed(2)}s`.padStart(9);
  const lines = [
    `Go engine CPU for a cold check of ${projectName} ${projectCommit.slice(0, 12)} on ${platform}, ${runs.length} runs`,
    '  run   engine CPU     user   system   GC CPU  GC cycles  processes  requests',
  ];
  runs.forEach((runSummary, index) =>
    lines.push(
      `  ${String(index + 1).padStart(3)}  ${seconds(runSummary.engineCpuSeconds)}  ${seconds(runSummary.userSeconds)}` +
        `${seconds(runSummary.systemSeconds)}${seconds(runSummary.gcCpuSeconds)}  ${String(runSummary.gcCycles).padStart(9)}` +
        `  ${String(runSummary.processes).padStart(9)}  ${String(runSummary.requests).padStart(8)}`,
    ),
  );
  const { measured } = evaluation;
  const phases = phaseNames.map((name) => `${name.replace(/Ms$/, '')} ${Math.round(measured.phasesMs[name])} ms`);
  lines.push(
    `  median engine CPU ${evaluation.cpu.toFixed(2)}s; median run: GC ${measured.gcCpuSeconds.toFixed(2)}s over ${measured.gcCycles} cycles` +
      ` (${Math.round((measured.gcCpuSeconds / measured.engineCpuSeconds) * 100)}% of engine CPU,` +
      ` ${measured.gcIdleSeconds.toFixed(2)}s of it idle marking)`,
    `  program phases, wall time summed over programs: ${phases.join(', ')}`,
    `  parses ${measured.parses}, file loads ${measured.fileLoads}`,
  );
  if (evaluation.status === 'unbaselined') {
    if (!updating)
      lines.push(`No CPU budget for ${platform} yet: record one with --update (5 runs) and commit cpu-budget.json.`);
  } else if (evaluation.status === 'stale') {
    if (!updating)
      lines.push(`The budget is stale (${evaluation.problems[0]}): re-baseline every platform with --update.`);
  } else {
    const change = (evaluation.cpu / evaluation.entry.engineCpuSeconds - 1) * 100;
    lines.push(
      `Budget ${evaluation.entry.engineCpuSeconds}s + ${Math.round(evaluation.tolerance * 100)}% = ${evaluation.limit.toFixed(2)}s:` +
        ` ${evaluation.status.toUpperCase()} (${change >= 0 ? '+' : ''}${change.toFixed(1)}%)`,
      ...evaluation.problems.map((problem) => `  ${problem}`),
    );
    if (evaluation.status === 'pass' && change < -evaluation.tolerance * 100)
      lines.push('  The engine is much faster than its budget: lower it with --update so later regressions show.');
  }
  return lines;
}

function readJson(file) {
  return JSON.parse(fs.readFileSync(file, 'utf8'));
}

function projectPin() {
  const pin = readJson(manifestFile).repos.find(({ name }) => name === projectName);
  if (!pin) throw new Error(`bench/corpus/manifest.json has no ${projectName} pin.`);
  return pin;
}

function git(cwd, args) {
  const result = spawnSync('git', args, { cwd, encoding: 'utf8', windowsHide: true });
  if (result.status !== 0) throw new Error(`git ${args.join(' ')} failed in ${cwd}: ${result.stderr.trim()}`);
  return result.stdout.trim();
}

/** Fetches only the pinned commit, as scripts/prepare-corpus.ts does; an existing checkout at the pin is reused. */
function fetchProject(folder, { url, commit }) {
  if (fs.existsSync(path.join(folder, '.git')) && git(folder, ['rev-parse', 'HEAD']) === commit) return;
  fs.mkdirSync(folder, { recursive: true });
  const options = { cwd: folder, env: { ...process.env, GIT_TERMINAL_PROMPT: '0', GIT_LFS_SKIP_SMUDGE: '1' } };
  run('git', ['init', '--quiet'], options);
  run('git', ['fetch', '--quiet', '--no-tags', '--depth=1', url, commit], options);
  run('git', ['checkout', '--quiet', '--detach', commit], options);
}

function verifyProject(folder, commit) {
  const head = git(folder, ['rev-parse', 'HEAD']);
  if (head !== commit) throw new Error(`${folder} is at ${head}, but the budget is for ${projectName} ${commit}.`);
  if (git(folder, ['status', '--porcelain', '--untracked-files=no']))
    throw new Error(`${folder} has local changes; the budget is for the pinned commit as committed.`);
}

function buildProbe(go, folder) {
  const probe = path.join(folder, process.platform === 'win32' ? 'cpu-probe.exe' : 'cpu-probe');
  run(go, ['build', '-trimpath', '-o', probe, probeSource], {
    cwd: path.dirname(probeSource),
    env: { ...process.env, CGO_ENABLED: '0', GOFLAGS: '' },
  });
  return probe;
}

function sleep(milliseconds) {
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, milliseconds);
}

/** The records of every engine process the check started; a session engine may outlive the CLI by a moment. */
function collectRecords(folder) {
  const deadline = Date.now() + recordWaitMs;
  const ids = (names, extension) =>
    names.filter((name) => name.endsWith(extension)).map((name) => name.slice(0, -extension.length));
  for (;;) {
    const names = fs.readdirSync(folder);
    const failed = ids(names, '.error');
    if (failed.length)
      throw new Error(`the CPU probe failed: ${fs.readFileSync(path.join(folder, `${failed[0]}.error`), 'utf8')}`);
    const started = ids(names, '.start');
    const finished = new Set(ids(names, '.json'));
    if (started.every((id) => finished.has(id))) return started.map((id) => readJson(path.join(folder, `${id}.json`)));
    if (Date.now() > deadline) {
      const waiting = started.filter((id) => !finished.has(id));
      throw new Error(
        `${waiting.length} engine processes (probe ${waiting.join(', ')}) did not finish within ${recordWaitMs / 1000}s` +
          ` of the check; their records stay in ${folder}.`,
      );
    }
    sleep(200);
  }
}

/** One cold check through the probe; throws unless the check completed and an engine answered it. */
function measureCheck({ project, engine, probe }) {
  const folder = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-cpu-records-'));
  const result = spawnSync(process.execPath, [cli, 'check', project, '--json'], {
    cwd: project,
    encoding: 'utf8',
    maxBuffer: 2 ** 31 - 1,
    timeout: runTimeoutMs,
    windowsHide: true,
    env: {
      ...process.env,
      ...measuredEnvironment,
      LOADWISE_ENGINE_BINARY: probe,
      LOADWISE_CPU_PROBE_ENGINE: engine,
      LOADWISE_CPU_PROBE_RECORDS: folder,
    },
  });
  if (result.error) throw result.error;
  // 1 means findings met the threshold, which a real project's check reports.
  if (result.status !== 0 && result.status !== 1)
    throw new Error(`loadwise check exited with ${result.status}:\n${result.stderr.slice(-4000)}`);
  const records = collectRecords(folder);
  const failed = records.find((record) => record.status !== 0);
  if (failed) throw new Error(`the engine (${failed.args.join(' ')}) exited with ${failed.status}`);
  const summary = summarizeRun(records);
  if (summary.requests === 0) throw new Error('no engine request completed, so the check did not use the Go engine');
  // Kept after a failure, for its records.
  fs.rmSync(folder, { recursive: true, force: true });
  return summary;
}

/** The checkout the engine was built from, marked `-dirty` when it has uncommitted changes. */
function loadwiseCommit() {
  const head = spawnSync('git', ['rev-parse', 'HEAD'], { cwd: repositoryRoot, encoding: 'utf8' }).stdout?.trim();
  const dirty = spawnSync('git', ['status', '--porcelain', '--untracked-files=no'], {
    cwd: repositoryRoot,
    encoding: 'utf8',
  }).stdout?.trim();
  return head && dirty ? `${head}-dirty` : head;
}

function writeStepSummary(lines) {
  const file = process.env.GITHUB_STEP_SUMMARY;
  if (file) fs.appendFileSync(file, ['### Go engine CPU budget', '', '```', ...lines, '```', ''].join('\n'));
}

const options = {
  project: { type: 'string' },
  fetch: { type: 'string' },
  engine: { type: 'string' },
  budget: { type: 'string' },
  runs: { type: 'string' },
  warmup: { type: 'string' },
  update: { type: 'boolean', default: false },
  'measurement-out': { type: 'string' },
};

function count(value, fallback, name, minimum) {
  if (value === undefined) return fallback;
  if (!/^\d+$/.test(value) || Number(value) < minimum)
    throw new Error(`--${name} must be a whole number >= ${minimum}.`);
  return Number(value);
}

/**
 * Runs the gate and returns its exit code: 0 within budget (or no budget for this platform yet, which is reported as a
 * warning), 1 over budget or stale. `measure` runs one check and returns its summary; tests replace it.
 */
function runGate(
  argv,
  { measure, platform = `${process.platform}-${process.arch}`, log = console.log, now = new Date() } = {},
) {
  const { values } = parseArgs({ args: argv, options, strict: true });
  const budgetFile = path.resolve(values.budget ?? defaultBudgetFile);
  const runs = count(values.runs, values.update ? updateRuns : checkRuns, 'runs', 1);
  if (values.update && runs < updateRuns) throw new Error(`--update needs at least ${updateRuns} runs.`);
  const warmup = count(values.warmup, 1, 'warmup', 0);
  const pin = projectPin();
  const summaries = [];
  let probeFolder;
  try {
    if (!measure) {
      if (!values.project && !values.fetch) throw new Error('Pass --project <checkout> or --fetch <folder>.');
      const project = path.resolve(values.fetch ?? values.project);
      if (values.fetch) fetchProject(project, pin);
      verifyProject(project, pin.commit);
      if (!fs.existsSync(cli)) throw new Error('dist/bin/loadwise.js is missing: run npm run build first.');
      const engine = path.resolve(values.engine ?? binaryPath());
      if (!fs.existsSync(engine)) throw new Error(`No engine binary at ${engine}: build it with npm run build:engine.`);
      const go = goCommand();
      if (!go) throw new Error('Go is needed to build the CPU probe: install it or set LOADWISE_GO.');
      probeFolder = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-cpu-probe-'));
      const probe = buildProbe(go, probeFolder);
      measure = () => measureCheck({ project, engine, probe });
    }
    // A run that fails is tried once more, so one lost record does not fail the gate; a real failure fails twice.
    const measureOnce = () => {
      try {
        return measure();
      } catch (error) {
        log(`A measurement run failed and is retried once: ${error instanceof Error ? error.message : String(error)}`);
        return measure();
      }
    };
    for (let index = 0; index < warmup; index++) measureOnce();
    for (let index = 0; index < runs; index++) summaries.push(measureOnce());
  } finally {
    if (probeFolder) fs.rmSync(probeFolder, { recursive: true, force: true });
  }

  const budget = readJson(budgetFile);
  const evaluation = evaluate(budget, platform, summaries, pin.commit);
  const entry = proposedEntry(summaries, { loadwiseCommit: loadwiseCommit(), date: now.toISOString().slice(0, 10) });
  const lines = formatReport({
    platform,
    projectCommit: pin.commit,
    runs: summaries,
    evaluation,
    updating: values.update,
  });
  if (values.update) {
    fs.writeFileSync(budgetFile, JSON.stringify(updatedBudget(budget, platform, entry, pin.commit), null, 2) + '\n');
    lines.push(`Updated ${path.relative(process.cwd(), budgetFile)} for ${platform}: ${entry.engineCpuSeconds}s.`);
  }
  for (const line of lines) log(line);
  writeStepSummary(lines);
  if (values['measurement-out'])
    fs.writeFileSync(
      values['measurement-out'],
      JSON.stringify(
        {
          platform,
          projectCommit: pin.commit,
          environment: measuredEnvironment,
          runs: summaries,
          evaluation,
          proposedEntry: entry,
        },
        null,
        2,
      ) + '\n',
    );
  if (values.update) return 0;
  if (evaluation.status === 'unbaselined' && process.env.GITHUB_ACTIONS)
    log(
      `::warning title=Go engine CPU budget::No budget for ${platform}; the measurement artifact holds the proposed entry.`,
    );
  return evaluation.status === 'fail' || evaluation.status === 'stale' ? 1 : 0;
}

export { evaluate, measuredEnvironment, median, parseGcTrace, proposedEntry, runGate, summarizeRun, updatedBudget };

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    process.exitCode = runGate(process.argv.slice(2));
  } catch (error) {
    console.error(`Error: ${error instanceof Error ? error.message : String(error)}`);
    process.exitCode = 2;
  }
}
