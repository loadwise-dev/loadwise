// Compares the Go scan engine with the JS engine, rule by rule, on corpus repositories, on the full payload of every
// finding and in order. Layers: the final report, each program job's outcome (before the Node tail), and with --full the
// whole run (stdout, stderr, exit code, coverage).
// Usage: node dist/scripts/go-parity.js [--unit <id>]... [--rule <id>]... [--repo <name|path>]... [--repo-set <name>]
//   [--final] [--full] [--refresh] [--out <dir>] [--baseline <dir>] [--prepare] [--json <file>] [--unit-index <file>]
// [--checker perf|rel|a11y|maint]... restricts both preparation and comparison to those commands.
// --snapshot <pin.json> compares complete selected checkers against a frozen JS run. Add --prepare to
// write a new snapshot from fresh JS runs on the selected clean Git checkouts.
// --repo-set baseline is the five repositories of the shared baseline (rallly, dittofeed, documenso, formbricks, umami);
// --final adds twenty (the coordinator's gate). A helper unit (no rules of its own) is judged by the rule units nearest
// above it in the Go import graph; the unit index (LOADWISE_UNIT_INDEX or --unit-index, default the go-port-units INDEX.md
// of the porting experiments) maps unit ids to their Go packages.
// LOADWISE_ENGINE_BINARY selects the engine binary. The JS run is cached under <out>/<repo>/<command>/js and reused
// while dist/.tsbuildinfo is unchanged; the Go engine always reruns.
// Agents that work side by side share one JS baseline and keep their Go runs apart: `--prepare --out <shared>` runs
// the JS engine for every checker once, and each agent then passes `--baseline <shared> --out <its own folder>`, which
// reads the baseline and never writes it.

import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import os from 'node:os';
import { packageRoot } from '../lib/shared/package-root.js';
import { compareText } from '../lib/shared/system/compare-text.js';
import { fileKey } from '../lib/shared/system/file-key.js';
import { runGit } from '../lib/shared/system/git.js';
import { isPathInsideOrEqual } from '../lib/shared/system/path-inside.js';
import { realTarget } from '../lib/shared/system/real-target.js';
import { pillarOfRule, rulesByPillar } from '../lib/shared/rule-registry.js';
import type { PillarName } from '../lib/shared/types/pillar-name.js';
import { MAX_OUTPUT_BYTES } from './bounded-spawn.js';
import { differingSnapshotJobs, readSnapshot, writeSnapshot, type SnapshotRun } from './go-parity-snapshot.js';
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
const BASELINE_REPOS = ['rallly', 'dittofeed', 'documenso', 'formbricks', 'umami'];
const FINAL_REPOS = ['rallly', 'dittofeed', 'twenty', 'documenso', 'formbricks', 'umami'];
const REPO_SETS: Readonly<Record<string, readonly string[]>> = {
  default: DEFAULT_REPOS,
  baseline: BASELINE_REPOS,
  final: FINAL_REPOS,
};
const COMMAND_OF_PILLAR: Readonly<Partial<Record<PillarName, string>>> = {
  performance: 'perf',
  reliability: 'rel',
  maintainability: 'maint',
  security: 'sec',
  accessibility: 'a11y',
};
const GO_COMMAND_TIMEOUT_MS = 10 * 60 * 1000;
const GO_MODULE_PREFIX = 'github.com/loadwise-dev/loadwise/engine/';
const DEFAULT_UNIT_INDEX = path.join(
  os.homedir(),
  'Desktop',
  'AI Output',
  'loadwise-speed-experiments',
  'go-port-units',
  'INDEX.md',
);
const PANIC_MARKER = 'loadwise-engine: panic';
const BLOCKED_PATTERN = /^loadwise-engine: blocked: (\S+) is not ported/gm;
const STDERR_HEAD_LINES = 8;
const FAILURE_EXIT_CODE = 1;
const USAGE_EXIT_CODE = 2;
const NO_UNIT = '(no unit)';
const TRACE_FILE_PATTERN = /^(js|go)-\d+-(\d+)\.json$/;
const SELECTABLE_CHECKERS = ['perf', 'rel', 'a11y', 'maint'];
const MARKUP_RULES = [
  'a11y-competing-autofocus',
  'svelte-each-missing-key',
  'svelte-index-as-key',
  'vue-index-as-key',
  'vue-v-if-with-v-for',
];

class UsageError extends Error {}

interface Options {
  checkers: string[];
  units: string[];
  rules: string[];
  repos: string[];
  final: boolean;
  full: boolean;
  refresh: boolean;
  out: string;
  baseline?: string;
  snapshot?: string;
  prepare: boolean;
  json?: string;
  repoSet?: string;
  unitIndex?: string;
}

interface Hello {
  rules: string[];
  units: Record<string, string[]>;
  scanKinds?: string[];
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
  runs: Array<{ command: string; comparison: RunComparison; differingJobs?: number[] }>;
}

const VALUE_FLAGS = [
  '--checker',
  '--unit',
  '--rule',
  '--repo',
  '--repo-set',
  '--unit-index',
  '--out',
  '--baseline',
  '--snapshot',
  '--json',
];
const BOOLEAN_FLAGS = ['--final', '--full', '--refresh', '--prepare'];

function parseArguments(argv: readonly string[]): Options {
  const options: Options = {
    checkers: [],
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
    if (!value || value.startsWith('--')) throw new UsageError(`${flag} needs a value.`);
    if (flag === '--checker') {
      if (!SELECTABLE_CHECKERS.includes(value))
        throw new UsageError(`Unknown checker ${value}. Choose ${SELECTABLE_CHECKERS.join(', ')}.`);
      if (!options.checkers.includes(value)) options.checkers.push(value);
    } else if (flag === '--unit') options.units.push(value);
    else if (flag === '--rule') options.rules.push(value);
    else if (flag === '--repo') options.repos.push(value);
    else if (flag === '--repo-set') {
      if (!Object.hasOwn(REPO_SETS, value))
        throw new UsageError(`Unknown repository set ${value}. Known sets: ${Object.keys(REPO_SETS).join(', ')}.`);
      options.repoSet = value;
    } else if (flag === '--unit-index') options.unitIndex = path.resolve(value);
    else if (flag === '--out') options.out = path.resolve(value);
    else if (flag === '--baseline') options.baseline = path.resolve(value);
    else if (flag === '--snapshot') options.snapshot = path.resolve(value);
    else options.json = path.resolve(value);
  }
  if (options.baseline && (options.refresh || options.prepare))
    throw new UsageError('--baseline is read-only. Use --prepare --out <folder> to refresh a shared baseline.');
  if (options.snapshot) {
    if (options.baseline || (options.refresh && !options.prepare))
      throw new UsageError('A frozen --snapshot cannot be combined with --baseline or refreshed in place.');
    if (!options.checkers.length || options.rules.length || options.units.length)
      throw new UsageError('Choose complete checkers with --checker for a snapshot. Omit --rule and --unit.');
    const output = options.json && fileKey(options.json);
    if (output && [options.snapshot, options.snapshot + '.ndjson.gz'].some((file) => fileKey(file) === output))
      throw new UsageError('Choose a separate --json output file for the comparison.');
    options.full = true;
    options.refresh = options.prepare;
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
  const hello: Partial<Hello> = JSON.parse(line);
  return { rules: hello.rules ?? [], units: hello.units ?? {}, scanKinds: hello.scanKinds };
}

/** The Go package of every unit id the unit index lists, as an import path of the engine module. */
function readUnitPackages(indexFile: string): Map<string, string> {
  if (!fs.existsSync(indexFile))
    throw new UsageError(`The unit index ${indexFile} does not exist (--unit-index or LOADWISE_UNIT_INDEX).`);
  const packages = new Map<string, string>();
  for (const line of fs.readFileSync(indexFile, 'utf8').split(/\r?\n/)) {
    const cells = line.split('|').map((cell) => cell.trim());
    const id = /^\[([^\]]+)\]/.exec(cells[1] ?? '')?.[1];
    const goPackage = cells.at(-2);
    if (id && goPackage?.startsWith('engine/internal/'))
      packages.set(id, GO_MODULE_PREFIX + goPackage.slice('engine/'.length));
  }
  return packages;
}

/** Package -> the packages that import it, for the whole engine module (`go list`). */
function readImporters(): Map<string, string[]> {
  const run = spawnSync(
    process.env.LOADWISE_GO ?? 'go',
    ['list', '-f', '{{.ImportPath}}\t{{join .Imports " "}}', './internal/...'],
    {
      cwd: path.join(packageRoot, 'engine'),
      encoding: 'utf8',
      timeout: GO_COMMAND_TIMEOUT_MS,
      windowsHide: true,
      maxBuffer: MAX_OUTPUT_BYTES,
    },
  );
  if (run.error || run.status !== 0)
    throw new UsageError(`go list failed: ${run.error?.message ?? run.stderr.slice(0, 500)}`);
  const importers = new Map<string, string[]>();
  for (const line of run.stdout.split(/\r?\n/)) {
    const [importer, imports] = line.split('\t');
    if (!importer) continue;
    for (const imported of (imports ?? '').split(' ').filter(Boolean))
      importers.set(imported, [...(importers.get(imported) ?? []), importer]);
  }
  return importers;
}

/**
 * The rule units nearest above a helper unit: a breadth-first walk up the import graph from the helper's package that
 * stops at the first level holding a package of a unit with rules. A helper has no rules of its own, so the parity of
 * those units is its check.
 */
function ruleUnitsAbove(helper: string, hello: Hello, options: Options): string[] {
  const packages = readUnitPackages(options.unitIndex ?? process.env.LOADWISE_UNIT_INDEX ?? DEFAULT_UNIT_INDEX);
  const start = packages.get(helper);
  if (!start) throw new UsageError(`Unknown unit ${helper}: it is neither a unit with rules nor in the unit index.`);
  const unitOfPackage = new Map<string, string>();
  for (const unit of Object.keys(hello.units)) {
    const goPackage = packages.get(unit);
    if (goPackage) unitOfPackage.set(goPackage, unit);
  }
  const importers = readImporters();
  const seen = new Set([start]);
  let level = [start];
  while (level.length > 0) {
    const next: string[] = [];
    for (const goPackage of level) {
      for (const importer of importers.get(goPackage) ?? []) {
        if (!seen.has(importer)) {
          seen.add(importer);
          next.push(importer);
        }
      }
    }
    const found = [
      ...new Set(next.map((goPackage) => unitOfPackage.get(goPackage)).filter((unit) => unit !== undefined)),
    ];
    if (found.length > 0) return found.sort(compareText);
    level = next;
  }
  throw new UsageError(`No unit with rules imports the helper unit ${helper}, so there is no parity to compare.`);
}

/** The units a run is judged by: the named ones, a helper unit replaced by the rule units above it. */
function expandUnits(options: Options, hello: Hello, notes: string[]): string[] {
  const units: string[] = [];
  for (const unit of options.units) {
    if (Object.hasOwn(hello.units, unit)) {
      units.push(unit);
      continue;
    }
    const above = ruleUnitsAbove(unit, hello, options);
    notes.push(`Helper unit ${unit} has no rules: judged by the units above it (${above.join(', ')}).`);
    units.push(...above);
  }
  return [...new Set(units)];
}

function commandOfRule(rule: string): string | undefined {
  const pillar = pillarOfRule(rule);
  return pillar && COMMAND_OF_PILLAR[pillar];
}

function selectRules(options: Options, hello: Hello): string[] {
  const known = Object.keys(hello.units);
  const unknownUnit = options.units.find((unit) => !Object.hasOwn(hello.units, unit));
  if (unknownUnit) throw new UsageError(`Unknown unit ${unknownUnit}. Known units: ${known.join(', ') || '(none)'}.`);
  // Scan handlers run outside the program-entry registry used by hello.rules.
  const available = new Set(hello.rules);
  if (hello.scanKinds?.includes('maint'))
    for (const rule of rulesByPillar.maintainability.knownRules) available.add(rule);
  if (hello.scanKinds?.includes('markup')) for (const rule of MARKUP_RULES) available.add(rule);
  const unknownRule = options.rules.find((rule) => !available.has(rule));
  if (unknownRule) throw new UsageError(`The engine has not ported rule ${unknownRule}.`);
  const selected = new Set([...options.units.flatMap((unit) => hello.units[unit] ?? []), ...options.rules]);
  const rules = [...available].filter((rule) => {
    if ((options.units.length || options.rules.length) && !selected.has(rule)) return false;
    return !options.checkers.length || options.checkers.includes(commandOfRule(rule) ?? '');
  });
  for (const checker of options.checkers) {
    if (!rules.some((rule) => commandOfRule(rule) === checker))
      throw new UsageError(`No ported rules for the requested ${checker} selection.`);
  }
  return rules;
}

function resolveRepos(options: Options): Array<{ name: string; dir: string }> {
  const requested = options.final
    ? FINAL_REPOS
    : options.repos.length > 0
      ? options.repos
      : (REPO_SETS[options.repoSet ?? 'default'] ?? DEFAULT_REPOS);
  const repos: Array<{ name: string; dir: string }> = [];
  for (const entry of requested) {
    const dir = fs.existsSync(entry) ? path.resolve(entry) : path.join(CORPUS_DIR, entry);
    if (!fs.statSync(dir, { throwIfNoEntry: false })?.isDirectory())
      throw new UsageError(`Repository ${entry} not found at ${dir}.`);
    const name = path.basename(options.snapshot ? fs.realpathSync.native(dir) : dir);
    if (repos.some((repo) => fileKey(repo.name) === fileKey(name)))
      throw new UsageError(`Duplicate repository folder name ${name} would overwrite comparison files.`);
    if (options.snapshot) {
      // scan() replaces its output folder. Pins and their adjacent archives must survive every scan.
      for (const checker of options.checkers) {
        const folder = path.join(options.out, name, checker, options.prepare ? 'js' : 'go');
        const existing = fs.lstatSync(folder, { throwIfNoEntry: false });
        if (
          (existing && !existing.isDirectory()) ||
          isPathInsideOrEqual(realTarget(folder), realTarget(options.snapshot))
        )
          throw new UsageError(`Keep the snapshot outside the scan output folder ${folder}.`);
      }
    }
    repos.push({ name, dir });
  }
  return repos;
}

function buildStamp(): string {
  const info = fs.statSync(BUILD_INFO_PATH, { throwIfNoEntry: false }) ?? fs.statSync(CLI_PATH);
  return `${BUILD_DIR}:${info.mtimeMs}:${info.size}`;
}

function parseReport(text: string): ParityReport | null {
  try {
    const report: ParityReport = JSON.parse(text);
    return Array.isArray(report?.findings) ? report : null;
  } catch {
    return null;
  }
}

function readTrace(folder: string, engine: 'js' | 'go'): TraceSet {
  const trace = new Map<number, TraceJob>();
  if (!fs.existsSync(folder)) return trace;
  for (const name of fs.readdirSync(folder).sort()) {
    const match = TRACE_FILE_PATTERN.exec(name);
    if (!match) continue;
    const job: TraceJob & { engine?: string } = JSON.parse(fs.readFileSync(path.join(folder, name), 'utf8'));
    if (match[1] !== engine || (job.engine !== undefined && job.engine !== engine))
      throw new UsageError(`Unexpected engine for ${engine} trace ${path.join(folder, name)}.`);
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

function loadFolder(folder: string, engine: 'js' | 'go'): EngineRunResult {
  const stdout = fs.readFileSync(path.join(folder, 'report.json'), 'utf8');
  const exit = fs.readFileSync(path.join(folder, 'exit.txt'), 'utf8').trim();
  const report = parseReport(stdout);
  if (report && 'engine' in report && report.engine !== engine)
    throw new UsageError(`Expected a ${engine} report at ${folder}, got ${String(report.engine)}.`);
  if (report && !/^\d+$/.test(exit)) throw new UsageError(`Missing or invalid exit code at ${folder}.`);
  return {
    stdout,
    stderr: fs.readFileSync(path.join(folder, 'stderr.txt'), 'utf8'),
    exitCode: exit ? Number(exit) : null,
    report,
    trace: readTrace(path.join(folder, 'trace'), engine),
  };
}

function scanArguments(command: string, repoDir: string, engine: 'js' | 'go'): string[] {
  const target = command === 'maint' ? [repoDir] : ['-p', repoDir];
  return [CLI_PATH, command, ...target, '--json', '--all-findings', '--engine', engine];
}

function scanEnvironment(
  folder: string,
  extraEnvironment: Record<string, string>,
  parent = process.env,
): NodeJS.ProcessEnv {
  const env = { ...parent };
  // An inherited engine override would otherwise turn the JavaScript reference into a second Go run.
  for (const key of Object.keys(env)) {
    if (/^LOADWISE_ENGINE(?:_RULES|_UNITS)?$/i.test(key)) delete env[key];
  }
  return { ...env, LOADWISE_NO_CACHE: '1', LOADWISE_ENGINE_TRACE: path.join(folder, 'trace'), ...extraEnvironment };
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
  const run = spawnSync(process.execPath, scanArguments(command, repoDir, engine), {
    cwd: packageRoot,
    encoding: 'utf8',
    timeout: RUN_TIMEOUT_MS,
    maxBuffer: MAX_OUTPUT_BYTES,
    windowsHide: true,
    env: scanEnvironment(folder, extraEnvironment),
  });
  const stderr = run.error ? `${run.error.message}\n${run.stderr ?? ''}` : (run.stderr ?? '');
  fs.writeFileSync(path.join(folder, 'report.json'), run.stdout ?? '');
  fs.writeFileSync(path.join(folder, 'stderr.txt'), stderr);
  fs.writeFileSync(path.join(folder, 'exit.txt'), String(run.status ?? ''));
  return loadFolder(folder, engine);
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
  if (fresh && fs.existsSync(path.join(folder, 'exit.txt'))) return loadFolder(folder, 'js');
  const result = scan(folder, repoDir, command, 'js', {});
  if (result.report) fs.writeFileSync(stampFile, stamp);
  return result;
}

/** The JS run of a shared baseline, which this process must not write: other agents read it at the same time. */
function baselineJsRun(folder: string, stamp: string): EngineRunResult {
  if (!fs.existsSync(path.join(folder, 'exit.txt')))
    throw new UsageError(`The baseline has no JS run at ${folder}. Create it with --prepare --out <baseline folder>.`);
  const stampFile = path.join(folder, 'stamp.txt');
  if (!fs.existsSync(stampFile) || fs.readFileSync(stampFile, 'utf8') !== stamp)
    throw new UsageError(
      `Stale JS baseline at ${folder}. Rebuild it with --prepare --refresh --out <baseline folder>.`,
    );
  return loadFolder(folder, 'js');
}

function baselineCommands(options: Options): string[] {
  return options.checkers.length ? options.checkers : Object.values(COMMAND_OF_PILLAR);
}

// An uncommitted edit would give two different inputs the same snapshot identity.
function snapshotCommit(directory: string): string {
  const head = runGit(directory, ['rev-parse', 'HEAD']);
  // Without long paths Git for Windows can report deeply nested tracked files as deleted.
  const pathOptions = process.platform === 'win32' ? ['-c', 'core.longpaths=true'] : [];
  const status = runGit(directory, [...pathOptions, 'status', '--porcelain=v1', '--untracked-files=normal']);
  const failure = [head, status].find((result) => !result.ok);
  if (failure) {
    const reason = failure.error?.message || failure.stderr.trim() || `exit code ${failure.status}`;
    throw new UsageError(`Cannot verify Git checkout at ${directory}: ${reason}`);
  }
  if (status.stdout.trim()) throw new UsageError(`A snapshot requires a clean Git checkout at ${directory}.`);
  return head.stdout.trim();
}

/** Prepare only the JavaScript references that the selected checkers will read. */
function prepareBaseline(options: Options, notes: string[]): void {
  const stamp = buildStamp();
  const runs: SnapshotRun[] = [];
  for (const repo of resolveRepos(options)) {
    const commit = options.snapshot && snapshotCommit(repo.dir);
    for (const command of baselineCommands(options)) {
      console.error(`[go-parity] ${repo.name} ${command}: JS`);
      const run = cachedJsRun(
        path.join(options.out, repo.name, command, 'js'),
        repo.dir,
        command,
        options,
        `${stamp}:${repo.dir}`,
      );
      if (!run.report) notes.push(`${repo.name} ${command}: no JS report (exit ${run.exitCode}): ${head(run.stderr)}`);
      else if (commit) {
        if (run.exitCode === null) throw new UsageError(`Interrupted JS run for ${repo.name} ${command}.`);
        runs.push({
          repo: repo.name,
          commit,
          checker: command,
          report: run.report,
          exitCode: run.exitCode,
          stderr: run.stderr,
          trace: run.trace,
        });
      }
    }
    if (commit && snapshotCommit(repo.dir) !== commit)
      throw new UsageError(`Checkout changed while preparing ${repo.name}.`);
  }
  if (options.snapshot && !notes.length) writeSnapshot(options.snapshot, runs);
}

/** Skeleton functions the Go run reached (rule.NotPorted), with the number of files each one stopped. */
function blockedBy(stderr: string): string[] {
  const files = new Map<string, number>();
  for (const match of stderr.matchAll(BLOCKED_PATTERN)) files.set(match[1], (files.get(match[1]) ?? 0) + 1);
  return [...files].map(([name, count]) => `${name} (${count} files)`);
}

const head = (text: string): string => text.split(/\r?\n/).filter(Boolean).slice(0, STDERR_HEAD_LINES).join('\n');

function goEnvironment(options: Options, command: string): Record<string, string> {
  // --full compares the entire CLI report. Match the unfiltered JS invocation even for a per-rule breakdown.
  if (options.full && SELECTABLE_CHECKERS.includes(command)) return {};
  return {
    ...(options.units.length > 0 && { LOADWISE_ENGINE_UNITS: options.units.join(',') }),
    ...(options.rules.length > 0 && { LOADWISE_ENGINE_RULES: options.rules.join(',') }),
  };
}

function rulesByCommand(rules: readonly string[], notes: string[]): Map<string, string[]> {
  const groups = new Map<string, string[]>();
  for (const rule of rules) {
    const command = commandOfRule(rule);
    if (!command) {
      notes.push(
        `Rule ${rule} has no checker command (pillar ${pillarOfRule(rule) ?? 'unknown'}) and was not compared.`,
      );
      continue;
    }
    groups.set(command, [...(groups.get(command) ?? []), rule]);
  }
  return groups;
}

function snapshotJsRun(runs: readonly SnapshotRun[], repo: string, commit: string, checker: string): EngineRunResult {
  const run = runs.find((entry) => fileKey(entry.repo) === fileKey(repo) && entry.checker === checker);
  if (!run) throw new UsageError(`Snapshot has no JS run for ${repo} ${checker}.`);
  if (run.commit !== commit) throw new UsageError(`Snapshot expects ${repo} at ${run.commit}, found ${commit}.`);
  return { ...run, stdout: JSON.stringify(run.report) };
}

function compareRepo(
  repo: { name: string; dir: string },
  groups: ReadonlyMap<string, string[]>,
  options: Options,
  stamp: string,
  notes: string[],
  snapshot?: readonly SnapshotRun[],
): RepoResult {
  const result: RepoResult = { repo: repo.name, comparisons: new Map(), failure: new Map(), runs: [] };
  const commit = snapshot && snapshotCommit(repo.dir);
  for (const [command, rules] of groups) {
    const base = path.join(options.out, repo.name, command);
    console.error(`[go-parity] ${repo.name} ${command}: ${snapshot ? 'JS snapshot' : 'JS'}`);
    const js =
      snapshot && commit
        ? snapshotJsRun(snapshot, repo.name, commit, command)
        : options.baseline
          ? baselineJsRun(path.join(options.baseline, repo.name, command, 'js'), `${stamp}:${repo.dir}`)
          : cachedJsRun(path.join(base, 'js'), repo.dir, command, options, `${stamp}:${repo.dir}`);
    if (!js.report)
      throw new UsageError(
        `The JS run for ${repo.name} ${command} produced no report (exit ${js.exitCode}):\n${head(js.stderr)}`,
      );
    console.error(`[go-parity] ${repo.name} ${command}: Go`);
    const go = scan(path.join(base, 'go'), repo.dir, command, 'go', goEnvironment(options, command));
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
    result.runs.push({
      command,
      comparison: compareRuns({ ...js, report: js.report }, { ...go, report: go.report }),
      ...(snapshot && { differingJobs: differingSnapshotJobs(js.trace, go.trace) }),
    });
  }
  if (commit && snapshotCommit(repo.dir) !== commit)
    throw new UsageError(`Checkout changed while comparing ${repo.name}.`);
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
    for (const { command, comparison, differingJobs } of result.runs) {
      const issues = [
        ...(differingJobs?.length ? [`snapshot differs for jobs ${differingJobs.join(', ')}`] : []),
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
      ({ comparison, differingJobs }) =>
        (differingJobs?.length ?? 0) > 0 ||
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
  const parsed = parseArguments(argv);
  const notes: string[] = [];
  let options = parsed;
  if (options.prepare) {
    prepareBaseline(options, notes);
    for (const note of notes) console.log(note);
    return notes.length > 0 ? FAILURE_EXIT_CODE : 0;
  }
  const hello = readHello(engineBinary());
  // A helper unit is replaced by the rule units above it, for the rule selection and the engine's own unit filter.
  options = { ...parsed, units: expandUnits(parsed, hello, notes) };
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
  const repos = resolveRepos(options);
  const groups = rulesByCommand(rules, notes);
  const stamp = buildStamp();
  const snapshot = options.snapshot ? readSnapshot(options.snapshot) : undefined;
  const results = repos.map((repo) => compareRepo(repo, groups, options, stamp, notes, snapshot));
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
    // A replay output aliasing the input pin or archive must never replace it.
    fs.writeFileSync(options.json, JSON.stringify(data, null, 2), { flag: options.snapshot ? 'wx' : 'w' });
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

export {
  baselineCommands,
  baselineJsRun,
  goEnvironment,
  main,
  parseArguments,
  resolveRepos,
  scanArguments,
  scanEnvironment,
  selectRules,
  snapshotJsRun,
};
