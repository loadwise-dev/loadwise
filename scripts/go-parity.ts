// Compares the Go scan engine with the JS engine, rule by rule, on corpus repositories, on the full payload of every
// finding and in order. Layers: the final report, each program job's outcome (before the Node tail), and with --full the
// whole run (stdout, stderr, exit code, coverage).
// Usage: node dist/scripts/go-parity.js [--unit <id>]... [--rule <id>]... [--repo <name|path>]... [--final] [--full]
//   [--refresh] [--out <dir>] [--baseline <dir>] [--prepare] [--json <file>]
// LOADWISE_ENGINE_BINARY selects the engine binary. The JS run is cached under <out>/<repo>/<command>/js and reused
// while dist/.tsbuildinfo is unchanged; the Go engine always reruns.
// Agents that work side by side share one JS baseline and keep their Go runs apart: `--prepare --out <shared>` runs
// the JS engine for every checker once, and each agent then passes `--baseline <shared> --out <its own folder>`, which
// reads the baseline and never writes it.

import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import { packageRoot } from '../lib/shared/package-root.js';
import { pillarOfRule } from '../lib/shared/rule-registry.js';
import type { PillarName } from '../lib/shared/types/pillar-name.js';
import { MAX_OUTPUT_BYTES } from './bounded-spawn.js';
import {
  compareRules,
  compareRuns,
  describeCell,
  type ParityReport,
  type RuleComparison,
  type RunComparison,
  type TraceJob,
  type TraceSet,
} from './go-parity-compare.js';

// The CLI and build stamp of the build this script belongs to, so a build in another folder compares its own CLI.
const BUILD_DIR = path.resolve(import.meta.dirname, '..');
const CLI_PATH = path.join(BUILD_DIR, 'bin', 'loadwise.js');
const CORPUS_DIR = path.resolve(packageRoot, '..', 'loadwise-corpus');
const DEFAULT_OUT_DIR = path.join(packageRoot, '.scratch', 'go-parity');
const BUILD_INFO_PATH = path.join(BUILD_DIR, '.tsbuildinfo');
const RUN_TIMEOUT_MS = 40 * 60 * 1000;
const HELLO_TIMEOUT_MS = 30 * 1000;
const DEFAULT_REPOS = ['rallly', 'dittofeed'];
const FINAL_REPOS = ['rallly', 'dittofeed', 'twenty', 'documenso', 'formbricks', 'umami'];
const COMMAND_OF_PILLAR: Readonly<Partial<Record<PillarName, string>>> = {
  performance: 'perf',
  reliability: 'rel',
  security: 'sec',
  accessibility: 'a11y',
};
const PANIC_MARKER = 'loadwise-engine: panic';
const BLOCKED_PATTERN = /^loadwise-engine: blocked: (\S+) is not ported/gm;
const STDERR_HEAD_LINES = 8;
const FAILURE_EXIT_CODE = 1;
const USAGE_EXIT_CODE = 2;
const NO_UNIT = '(no unit)';
const TRACE_FILE_PATTERN = /^(js|go)-\d+-(\d+)\.json$/;

class UsageError extends Error {}

interface Options {
  units: string[];
  rules: string[];
  repos: string[];
  final: boolean;
  full: boolean;
  refresh: boolean;
  out: string;
  baseline?: string;
  prepare: boolean;
  json?: string;
}

interface Hello {
  rules: string[];
  units: Record<string, string[]>;
}

interface EngineRunResult {
  stdout: string;
  stderr: string;
  exitCode: number | null;
  report: ParityReport | null;
  trace: TraceSet;
}

/** What one repository's rules came to: a comparison per rule, or the reason none could be made. */
interface RepoResult {
  repo: string;
  comparisons: Map<string, RuleComparison>;
  failure: Map<string, string>;
  runs: Array<{ command: string; comparison: RunComparison }>;
}

const VALUE_FLAGS = ['--unit', '--rule', '--repo', '--out', '--baseline', '--json'];
const BOOLEAN_FLAGS = ['--final', '--full', '--refresh', '--prepare'];

function parseArguments(argv: readonly string[]): Options {
  const options: Options = {
    units: [],
    rules: [],
    repos: [],
    final: false,
    full: false,
    refresh: false,
    prepare: false,
    out: DEFAULT_OUT_DIR,
  };
  for (let index = 0; index < argv.length; index++) {
    const flag = argv[index];
    if (BOOLEAN_FLAGS.includes(flag)) {
      if (flag === '--final') options.final = true;
      else if (flag === '--full') options.full = true;
      else if (flag === '--prepare') options.prepare = true;
      else options.refresh = true;
      continue;
    }
    if (!VALUE_FLAGS.includes(flag)) throw new UsageError(`Unknown argument ${flag}.`);
    const value = argv[++index];
    if (value === undefined) throw new UsageError(`${flag} needs a value.`);
    if (flag === '--unit') options.units.push(value);
    else if (flag === '--rule') options.rules.push(value);
    else if (flag === '--repo') options.repos.push(value);
    else if (flag === '--out') options.out = path.resolve(value);
    else if (flag === '--baseline') options.baseline = path.resolve(value);
    else options.json = path.resolve(value);
  }
  return options;
}

function engineBinary(): string {
  const configured = process.env.LOADWISE_ENGINE_BINARY;
  const binary =
    configured ??
    path.join(packageRoot, 'engine', 'bin', process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine');
  if (!fs.existsSync(binary))
    throw new UsageError(`The engine binary ${binary} does not exist. Build it or set LOADWISE_ENGINE_BINARY.`);
  return binary;
}

function readHello(binary: string): Hello {
  const run = spawnSync(binary, ['hello'], { encoding: 'utf8', timeout: HELLO_TIMEOUT_MS, windowsHide: true });
  if (run.error || run.status !== 0)
    throw new UsageError(`The engine hello failed: ${run.error?.message ?? run.stderr.slice(0, 500)}`);
  const line = run.stdout.split('\n').find((candidate) => candidate.includes('"hello"'));
  if (!line) throw new UsageError(`The engine hello printed no hello line: ${run.stdout.slice(0, 500)}`);
  const hello: { rules?: string[]; units?: Record<string, string[]> } = JSON.parse(line);
  return { rules: hello.rules ?? [], units: hello.units ?? {} };
}

function selectRules(options: Options, hello: Hello): string[] {
  const known = Object.keys(hello.units);
  const unknownUnit = options.units.find((unit) => !Object.hasOwn(hello.units, unit));
  if (unknownUnit) throw new UsageError(`Unknown unit ${unknownUnit}. Known units: ${known.join(', ') || '(none)'}.`);
  const unknownRule = options.rules.find((rule) => !hello.rules.includes(rule));
  if (unknownRule) throw new UsageError(`The engine has not ported rule ${unknownRule}.`);
  if (options.units.length === 0 && options.rules.length === 0) return [...hello.rules];
  const selected = new Set([...options.units.flatMap((unit) => hello.units[unit] ?? []), ...options.rules]);
  return hello.rules.filter((rule) => selected.has(rule));
}

function resolveRepos(options: Options, notes: string[]): Array<{ name: string; dir: string }> {
  const requested = options.final ? FINAL_REPOS : options.repos.length > 0 ? options.repos : DEFAULT_REPOS;
  const repos: Array<{ name: string; dir: string }> = [];
  for (const entry of requested) {
    const dir = fs.existsSync(entry) ? path.resolve(entry) : path.join(CORPUS_DIR, entry);
    if (fs.existsSync(dir)) repos.push({ name: path.basename(dir), dir });
    else if (options.final) notes.push(`Skipped ${entry}: ${dir} is absent.`);
    else throw new UsageError(`Repository ${entry} not found at ${dir}.`);
  }
  return repos;
}

function buildStamp(): string {
  const info = fs.statSync(BUILD_INFO_PATH, { throwIfNoEntry: false });
  return info ? `${info.mtimeMs}:${info.size}` : 'no-build-info';
}

function parseReport(text: string): ParityReport | null {
  try {
    const report: ParityReport = JSON.parse(text);
    return Array.isArray(report?.findings) ? report : null;
  } catch {
    return null;
  }
}

function readTrace(folder: string): TraceSet {
  const trace = new Map<number, TraceJob>();
  if (!fs.existsSync(folder)) return trace;
  for (const name of fs.readdirSync(folder).sort()) {
    const match = TRACE_FILE_PATTERN.exec(name);
    if (!match) continue;
    const job: TraceJob = JSON.parse(fs.readFileSync(path.join(folder, name), 'utf8'));
    const index = Number(match[2]);
    const earlier = trace.get(index);
    // Two processes may write the same job index; their findings are joined and the plans renumbered.
    trace.set(
      index,
      earlier
        ? {
            outcome: { findings: [...earlier.outcome.findings, ...job.outcome.findings] },
            plans: [
              ...earlier.plans,
              ...job.plans.map(([position, plans]): [number, unknown] => [
                position + earlier.outcome.findings.length,
                plans,
              ]),
            ],
          }
        : job,
    );
  }
  return trace;
}

function loadFolder(folder: string): EngineRunResult {
  const stdout = fs.readFileSync(path.join(folder, 'report.json'), 'utf8');
  const exit = Number(fs.readFileSync(path.join(folder, 'exit.txt'), 'utf8'));
  return {
    stdout,
    stderr: fs.readFileSync(path.join(folder, 'stderr.txt'), 'utf8'),
    exitCode: Number.isNaN(exit) ? null : exit,
    report: parseReport(stdout),
    trace: readTrace(path.join(folder, 'trace')),
  };
}

function scan(
  folder: string,
  repoDir: string,
  command: string,
  engine: 'js' | 'go',
  extraEnvironment: Record<string, string>,
): EngineRunResult {
  fs.rmSync(folder, { recursive: true, force: true });
  fs.mkdirSync(folder, { recursive: true });
  const run = spawnSync(
    process.execPath,
    [CLI_PATH, command, '-p', repoDir, '--json', '--all-findings', '--engine', engine],
    {
      cwd: packageRoot,
      encoding: 'utf8',
      timeout: RUN_TIMEOUT_MS,
      maxBuffer: MAX_OUTPUT_BYTES,
      windowsHide: true,
      env: {
        ...process.env,
        LOADWISE_NO_CACHE: '1',
        LOADWISE_ENGINE_TRACE: path.join(folder, 'trace'),
        ...extraEnvironment,
      },
    },
  );
  const stderr = run.error ? `${run.error.message}\n${run.stderr ?? ''}` : (run.stderr ?? '');
  fs.writeFileSync(path.join(folder, 'report.json'), run.stdout ?? '');
  fs.writeFileSync(path.join(folder, 'stderr.txt'), stderr);
  fs.writeFileSync(path.join(folder, 'exit.txt'), String(run.status ?? ''));
  return loadFolder(folder);
}

function cachedJsRun(
  folder: string,
  repoDir: string,
  command: string,
  options: Options,
  stamp: string,
): EngineRunResult {
  const stampFile = path.join(folder, 'stamp.txt');
  const fresh = !options.refresh && fs.existsSync(stampFile) && fs.readFileSync(stampFile, 'utf8') === stamp;
  if (fresh && fs.existsSync(path.join(folder, 'exit.txt'))) return loadFolder(folder);
  const result = scan(folder, repoDir, command, 'js', {});
  if (result.report) fs.writeFileSync(stampFile, stamp);
  return result;
}

/** The JS run of a shared baseline, which this process must not write: other agents read it at the same time. */
function baselineJsRun(folder: string): EngineRunResult {
  if (!fs.existsSync(path.join(folder, 'exit.txt')))
    throw new UsageError(`The baseline has no JS run at ${folder}. Create it with --prepare --out <baseline folder>.`);
  return loadFolder(folder);
}

/** Runs the JS engine for every checker on the repositories, so that later runs only start the Go engine. */
function prepareBaseline(options: Options, notes: string[]): void {
  const stamp = buildStamp();
  for (const repo of resolveRepos(options, notes)) {
    for (const command of Object.values(COMMAND_OF_PILLAR)) {
      console.error(`[go-parity] ${repo.name} ${command}: JS`);
      const run = cachedJsRun(path.join(options.out, repo.name, command, 'js'), repo.dir, command, options, stamp);
      if (!run.report) notes.push(`${repo.name} ${command}: no JS report (exit ${run.exitCode}): ${head(run.stderr)}`);
    }
  }
}

/** Skeleton functions the Go run reached (rule.NotPorted), with the number of files each one stopped. */
function blockedBy(stderr: string): string[] {
  const files = new Map<string, number>();
  for (const match of stderr.matchAll(BLOCKED_PATTERN)) files.set(match[1], (files.get(match[1]) ?? 0) + 1);
  return [...files].map(([name, count]) => `${name} (${count} files)`);
}

const head = (text: string): string => text.split(/\r?\n/).filter(Boolean).slice(0, STDERR_HEAD_LINES).join('\n');

function goEnvironment(options: Options): Record<string, string> {
  return {
    ...(options.units.length > 0 && { LOADWISE_ENGINE_UNITS: options.units.join(',') }),
    ...(options.rules.length > 0 && { LOADWISE_ENGINE_RULES: options.rules.join(',') }),
  };
}

function rulesByCommand(rules: readonly string[], notes: string[]): Map<string, string[]> {
  const groups = new Map<string, string[]>();
  for (const rule of rules) {
    const pillar = pillarOfRule(rule);
    const command = pillar && COMMAND_OF_PILLAR[pillar];
    if (!command) {
      notes.push(`Rule ${rule} has no checker command (pillar ${pillar ?? 'unknown'}) and was not compared.`);
      continue;
    }
    groups.set(command, [...(groups.get(command) ?? []), rule]);
  }
  return groups;
}

function compareRepo(
  repo: { name: string; dir: string },
  groups: ReadonlyMap<string, string[]>,
  options: Options,
  stamp: string,
  notes: string[],
): RepoResult {
  const result: RepoResult = { repo: repo.name, comparisons: new Map(), failure: new Map(), runs: [] };
  for (const [command, rules] of groups) {
    const base = path.join(options.out, repo.name, command);
    console.error(`[go-parity] ${repo.name} ${command}: JS`);
    const js = options.baseline
      ? baselineJsRun(path.join(options.baseline, repo.name, command, 'js'))
      : cachedJsRun(path.join(base, 'js'), repo.dir, command, options, stamp);
    if (!js.report)
      throw new UsageError(
        `The JS run for ${repo.name} ${command} produced no report (exit ${js.exitCode}):\n${head(js.stderr)}`,
      );
    console.error(`[go-parity] ${repo.name} ${command}: Go`);
    const go = scan(path.join(base, 'go'), repo.dir, command, 'go', goEnvironment(options));
    const blocked = blockedBy(go.stderr);
    if (blocked.length > 0)
      notes.push(`${repo.name} ${command}: waiting for unported dependencies: ${blocked.join(', ')}`);
    if (go.stderr.includes(PANIC_MARKER) || !go.report) {
      const message = go.stderr.includes(PANIC_MARKER)
        ? `engine panic: ${head(go.stderr)}`
        : `no Go report (exit ${go.exitCode}): ${head(go.stderr)}`;
      for (const rule of rules) result.failure.set(rule, message);
      notes.push(`${repo.name} ${command}: ${message}`);
      continue;
    }
    const jsSide = { report: js.report, trace: js.trace };
    const goSide = { report: go.report, trace: go.trace };
    for (const comparison of compareRules(jsSide, goSide, rules)) result.comparisons.set(comparison.ruleId, comparison);
    result.runs.push({ command, comparison: compareRuns({ ...js, report: js.report }, { ...go, report: go.report }) });
  }
  return result;
}

type Verdict = 'PASS' | 'FAIL' | 'NO-EVIDENCE';

function ruleVerdict(rule: string, results: readonly RepoResult[]): Verdict {
  const cells = results.map((result) => ({
    comparison: result.comparisons.get(rule),
    failure: result.failure.get(rule),
  }));
  if (cells.some((cell) => cell.failure !== undefined || (cell.comparison && !cell.comparison.passed))) return 'FAIL';
  return cells.some((cell) => cell.comparison && cell.comparison.evidence > 0) ? 'PASS' : 'NO-EVIDENCE';
}

function cellText(rule: string, result: RepoResult): string {
  const failure = result.failure.get(rule);
  if (failure !== undefined) return 'FAIL engine error';
  const comparison = result.comparisons.get(rule);
  return comparison ? describeCell(comparison) : 'n/a';
}

function unitOf(rule: string, hello: Hello): string {
  return Object.entries(hello.units).find(([, rules]) => rules.includes(rule))?.[0] ?? NO_UNIT;
}

function formatTable(rows: readonly string[][]): string[] {
  const widths = rows[0].map((_, column) => Math.max(...rows.map((row) => row[column].length)));
  return rows.map((row) =>
    row
      .map((cell, column) => cell.padEnd(widths[column]))
      .join('  ')
      .trimEnd(),
  );
}

function formatReport(
  rules: readonly string[],
  results: readonly RepoResult[],
  hello: Hello,
  options: Options,
  notes: string[],
) {
  const unitNames = [...new Set(rules.map((rule) => unitOf(rule, hello)))];
  const rows: string[][] = [['rule', ...results.map((result) => result.repo), 'verdict']];
  const verdicts = new Map(rules.map((rule): [string, Verdict] => [rule, ruleVerdict(rule, results)]));
  const unitLines: string[] = [];
  const unitData: Array<{ unit: string; passed: boolean; rulesPassed: number; rules: number; compared: number }> = [];
  for (const unit of unitNames) {
    const unitRules = rules.filter((rule) => unitOf(rule, hello) === unit);
    rows.push([`[${unit}]`, ...results.map(() => ''), '']);
    for (const rule of unitRules)
      rows.push([`  ${rule}`, ...results.map((result) => cellText(rule, result)), verdicts.get(rule) ?? '']);
    const states = unitRules.map((rule) => verdicts.get(rule));
    const failed = states.filter((state) => state === 'FAIL').length;
    const passed = states.filter((state) => state === 'PASS').length;
    const noEvidence = states.filter((state) => state === 'NO-EVIDENCE').length;
    const compared = results.reduce(
      (sum, result) =>
        sum + unitRules.reduce((inner, rule) => inner + (result.comparisons.get(rule)?.report.jsCount ?? 0), 0),
      0,
    );
    unitData.push({ unit, passed: failed === 0, rulesPassed: passed, rules: unitRules.length, compared });
    unitLines.push(
      `UNIT ${unit}: ${failed === 0 ? 'PASS' : 'FAIL'} (rules passed ${passed}/${unitRules.length}, findings compared ${compared}` +
        `${noEvidence > 0 ? `, no evidence ${noEvidence}` : ''})`,
    );
  }
  const lines = rules.length > 0 ? formatTable(rows) : ['(no rules selected)'];
  const examples: string[] = [];
  for (const rule of rules) {
    for (const result of results) {
      const failure = result.failure.get(rule);
      if (failure !== undefined) examples.push(`${rule} @ ${result.repo}: ${failure}`);
      const comparison = result.comparisons.get(rule);
      if (!comparison || comparison.passed) continue;
      for (const layer of ['report', 'outcome'] as const) {
        for (const example of comparison[layer].examples) {
          examples.push(`${rule} @ ${result.repo} [${layer}] ${example.kind} ${example.where}: ${example.detail}`);
        }
      }
    }
  }
  const noEvidenceRules = rules.filter((rule) => verdicts.get(rule) === 'NO-EVIDENCE');
  if (noEvidenceRules.length > 0)
    notes.push(`NO-EVIDENCE (0 findings in every repo, needs fixture goldens): ${noEvidenceRules.join(', ')}`);
  for (const result of results) {
    for (const { command, comparison } of result.runs) {
      const issues = [
        ...comparison.stderrOnlyJs.map((line) => `stderr only in JS: ${line}`),
        ...comparison.stderrOnlyGo.map((line) => `stderr only in Go: ${line}`),
        ...(comparison.scannedFilesEqual ? [] : ['scannedFiles differ']),
        ...(options.full
          ? [
              ...(comparison.stdoutEqual ? [] : ['stdout differs']),
              ...(comparison.exitEqual ? [] : ['exit code differs']),
              ...(comparison.skippedFilesEqual ? [] : ['skippedFiles differ']),
              ...(comparison.coverageEqual ? [] : ['coverage differs']),
            ]
          : []),
      ];
      for (const issue of issues) notes.push(`${options.full ? 'run' : 'info'} ${result.repo} ${command}: ${issue}`);
    }
  }
  return { lines, unitLines, examples, verdicts, unitData };
}

function runFailed(results: readonly RepoResult[]): boolean {
  return results.some((result) =>
    result.runs.some(
      ({ comparison }) =>
        !comparison.stdoutEqual ||
        !comparison.exitEqual ||
        !comparison.scannedFilesEqual ||
        !comparison.skippedFilesEqual ||
        !comparison.coverageEqual ||
        comparison.stderrOnlyJs.length + comparison.stderrOnlyGo.length > 0,
    ),
  );
}

function main(argv: readonly string[]): number {
  const options = parseArguments(argv);
  const notes: string[] = [];
  if (options.prepare) {
    prepareBaseline(options, notes);
    for (const note of notes) console.log(note);
    return notes.length > 0 ? FAILURE_EXIT_CODE : 0;
  }
  const hello = readHello(engineBinary());
  const rules = selectRules(options, hello);
  if (rules.length === 0) {
    console.log('(empty matrix)');
    console.log('Note: the engine reports no ported rules for this selection, so nothing was compared.');
    if (options.json)
      fs.writeFileSync(
        options.json,
        JSON.stringify({ rules: [], repos: [], units: [], notes: ['no ported rules'] }, null, 2),
      );
    return 0;
  }
  const repos = resolveRepos(options, notes);
  const groups = rulesByCommand(rules, notes);
  const stamp = buildStamp();
  const results = repos.map((repo) => compareRepo(repo, groups, options, stamp, notes));
  const report = formatReport(rules, results, hello, options, notes);
  console.log(report.lines.join('\n'));
  console.log('');
  console.log(report.unitLines.join('\n'));
  if (report.examples.length > 0)
    console.log(`\nDifferences (up to 5 per rule):\n${report.examples.map((line) => `  ${line}`).join('\n')}`);
  if (notes.length > 0) console.log(`\nNotes:\n${notes.map((note) => `  ${note}`).join('\n')}`);
  if (options.json) {
    const data = {
      rules: rules.map((rule) => ({
        rule,
        unit: unitOf(rule, hello),
        verdict: report.verdicts.get(rule),
        repos: Object.fromEntries(
          results.map((result) => [
            result.repo,
            { failure: result.failure.get(rule), comparison: result.comparisons.get(rule) },
          ]),
        ),
      })),
      repos: results.map((result) => ({ repo: result.repo, runs: result.runs })),
      units: report.unitData,
      notes,
    };
    fs.mkdirSync(path.dirname(options.json), { recursive: true });
    fs.writeFileSync(options.json, JSON.stringify(data, null, 2));
  }
  const anyFailed = [...report.verdicts.values()].includes('FAIL');
  return anyFailed || (options.full && runFailed(results)) ? FAILURE_EXIT_CODE : 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) {
  try {
    process.exitCode = main(process.argv.slice(2));
  } catch (error) {
    if (!(error instanceof UsageError)) throw error;
    console.error(`go-parity: ${error.message}`);
    process.exitCode = USAGE_EXIT_CODE;
  }
}

export { main, parseArguments, selectRules };
