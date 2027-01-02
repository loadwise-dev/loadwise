// Performance regression gate: wall time and Node peak RSS on a deterministic synthetic monorepo.
//
// Scenarios (each run N times, median reported). The cache includes engine verification. Checks always rescan,
// matching the default CLI and CI. bench/incremental.ts exercises opt-in result replay separately.
//   cold          fresh scan cache directory every run
//   warm          same cache, nothing changed since the priming scan
//   incremental   one file edited since the previous scan, cache kept
//   changed-since `check --changed-since HEAD~1` (fresh cache every run)
//   uncommitted   `check --uncommitted` with one edited file (fresh cache every run)
//
// Peak RSS: bench/profile-rss.mjs is preloaded into the CLI and every Node child it spawns (NODE_OPTIONS --import).
// Each process samples its own resident set every 25 ms and writes the samples on exit. Within each 25 ms window we
// sum the highest sample per Node process. This excludes the Go engine, so the figures cannot establish a change
// in total memory use against older baselines where the checker work ran in Node.
// On Windows the resident set is the working set, so the figure includes shared DLL pages and is not comparable with
// Linux; baselines are therefore kept per platform key. Worker threads run inside a sampled process.
// Only win32-x64 has a baseline so far. The linux-x64 entry the CI job compares against must be measured on that job's
// own runner, because a local Linux machine or WSL is different hardware: copy the medians and peak RSS figures from a
// CI run's `--json` output into bench/perf-baseline.json (`--update-baseline` records the machine it runs on). Until
// that entry exists, CI only reports.
//
// Usage: npm run build && node dist/bench/perf-gate.js [--runs 5] [--json] [--update-baseline]
//        [--require-baseline]
// Exit codes: 0 within thresholds, 1 regression, 2 harness failure.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { performance } from 'node:perf_hooks';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { parseArgs } from 'node:util';
import { pillarOrder } from '../lib/shared/reporting/checker-names.js';
import { scanResponse } from '../lib/shared/reporting/scan-response.js';
import { gitExecutable } from '../lib/shared/system/git.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import { cleanupBenchmarkFixture } from './cleanup.js';

export const scenarioNames = ['cold', 'warm', 'incremental', 'changed-since', 'uncommitted'] as const;
export type ScenarioName = (typeof scenarioNames)[number];

export interface ScenarioMeasurement {
  medianMs: number;
  peakRssMiB: number;
}
export type Measurements = Record<ScenarioName, ScenarioMeasurement>;

export interface Thresholds {
  /** A scenario is slow when its median exceeds baseline times this ratio... */
  timeRatio: number;
  /** ...and also exceeds the baseline by more than this many milliseconds (absorbs noise on fast scenarios). */
  timeSlackMs: number;
  peakRssRatio: number;
}

export const defaultThresholds: Thresholds = { timeRatio: 1.25, timeSlackMs: 500, peakRssRatio: 1.3 };

export interface PlatformBaseline {
  node: string;
  runs: number;
  scenarios: Partial<Measurements>;
}
export interface BaselineFile {
  schema: 1;
  platforms: Record<string, PlatformBaseline>;
}

export interface Comparison {
  scenario: ScenarioName;
  measured: ScenarioMeasurement;
  baseline: ScenarioMeasurement | undefined;
  timeRegressed: boolean;
  rssRegressed: boolean;
}

export function median(values: readonly number[]): number {
  assert.ok(values.length > 0, 'median of no values');
  const sorted = [...values].sort((left, right) => left - right);
  const middle = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[middle] : (sorted[middle - 1] + sorted[middle]) / 2;
}

export const platformKey = (): string => `${process.platform}-${process.arch}`;

export function compareScenario(
  scenario: ScenarioName,
  measured: ScenarioMeasurement,
  baseline: ScenarioMeasurement | undefined,
  thresholds: Thresholds = defaultThresholds,
): Comparison {
  const timeRegressed =
    baseline !== undefined &&
    measured.medianMs > baseline.medianMs * thresholds.timeRatio &&
    measured.medianMs > baseline.medianMs + thresholds.timeSlackMs;
  const rssRegressed = baseline !== undefined && measured.peakRssMiB > baseline.peakRssMiB * thresholds.peakRssRatio;
  return { scenario, measured, baseline, timeRegressed, rssRegressed };
}

export function compareAll(
  measured: Measurements,
  baseline: Partial<Measurements> | undefined,
  thresholds: Thresholds = defaultThresholds,
): Comparison[] {
  return scenarioNames.map((name) => compareScenario(name, measured[name], baseline?.[name], thresholds));
}

export const hasRegression = (comparisons: readonly Comparison[]): boolean =>
  comparisons.some((comparison) => comparison.timeRegressed || comparison.rssRegressed);

// Fixture ------------------------------------------------------------------------------------------------------

const workspaceCount = 6;
const filesPerWorkspace = 52;
const bin = path.resolve(import.meta.dirname, '../bin/loadwise.js');
const rssPreload = pathToFileURL(path.resolve(import.meta.dirname, '../../bench/profile-rss.mjs')).href;
// A developer's signing key would prompt or fail on the fixture commits, and a global hooks path would run there.
const fixtureCommit = ['-c', 'commit.gpgsign=false', '-c', 'core.hooksPath=.git/empty-hooks', 'commit', '-q', '-m'];
const editedFile = 'packages/pkg-0/src/module-0.ts';

function writeFile(root: string, name: string, text: string): void {
  const filename = path.join(root, name);
  fs.mkdirSync(path.dirname(filename), { recursive: true });
  fs.writeFileSync(filename, text);
}

function moduleSource(workspace: number, index: number): string {
  const lines = [
    `import { PrismaClient } from '@prisma/client';`,
    `export interface Row${index} { id: number; label: string; active: boolean }`,
    `const client = new PrismaClient();`,
    `export function normalize${index}(rows: Row${index}[], allowed: number[]) {`,
    `  return rows.filter((row) => allowed.includes(row.id)).map((row) => row.label.trim());`,
    `}`,
    `export async function load${index}(ids: number[]) {`,
    `  const out: unknown[] = [];`,
    `  for (const id of ids) out.push(await client.user.findUnique({ where: { id } }));`,
    `  return out;`,
    `}`,
    `export async function save${index}(input: string) {`,
    `  const parsed = JSON.parse(input) as { name: string };`,
    `  try { await client.post.create({ data: { title: parsed.name, authorId: ${workspace} } }); } catch {}`,
    `}`,
  ];
  // Every third module imports a sibling so the dependency graph is not empty.
  if (index % 3 === 0 && index > 0) lines.unshift(`import { normalize${index - 1} } from './module-${index - 1}.js';`);
  return lines.join('\n') + '\n';
}

function componentSource(index: number): string {
  return (
    [
      `export function Card${index}({ title, items }: { title: string; items: string[] }) {`,
      `  return (`,
      `    <section onClick={() => items.length}>`,
      `      <img src="/card-${index}.png" />`,
      `      <h2>{title}</h2>`,
      `      {items.map((item) => <button>{item}</button>)}`,
      `    </section>`,
      `  );`,
      `}`,
    ].join('\n') + '\n'
  );
}

export function makeFixture(root: string): number {
  writeFile(
    root,
    'package.json',
    JSON.stringify({ name: 'perf-gate-fixture', private: true, type: 'module', workspaces: ['packages/*'] }),
  );
  writeFile(
    root,
    'prisma/schema.prisma',
    [
      'generator client {',
      '  provider = "prisma-client-js"',
      '}',
      'datasource db {',
      '  provider = "postgresql"',
      '  url      = env("DATABASE_URL")',
      '}',
      'model User {',
      '  id    Int    @id @default(autoincrement())',
      '  email String @unique',
      '  posts Post[]',
      '}',
      'model Post {',
      '  id       Int    @id @default(autoincrement())',
      '  title    String',
      '  authorId Int',
      '  author   User   @relation(fields: [authorId], references: [id])',
      '}',
      '',
    ].join('\n'),
  );
  let fileCount = 0;
  for (let workspace = 0; workspace < workspaceCount; workspace++) {
    const dir = `packages/pkg-${workspace}`;
    writeFile(root, `${dir}/package.json`, JSON.stringify({ name: `@fixture/pkg-${workspace}`, version: '1.0.0' }));
    writeFile(
      root,
      `${dir}/tsconfig.json`,
      JSON.stringify({
        compilerOptions: { target: 'ES2022', module: 'NodeNext', strict: true, jsx: 'preserve', types: [] },
        include: ['src'],
      }),
    );
    for (let index = 0; index < filesPerWorkspace; index++) {
      const component = index % 4 === 3;
      writeFile(
        root,
        `${dir}/src/${component ? 'card' : 'module'}-${index}.${component ? 'tsx' : 'ts'}`,
        component ? componentSource(index) : moduleSource(workspace, index),
      );
      fileCount++;
    }
  }
  return fileCount;
}

function git(root: string, ...args: string[]): void {
  const executable = gitExecutable(root);
  assert.ok(executable, 'git was not found');
  const run = spawnSync(executable, ['-c', 'user.name=bench', '-c', 'user.email=bench@example.com', ...args], {
    cwd: root,
    encoding: 'utf8',
    windowsHide: true,
  });
  assert.equal(run.status, 0, `git ${args.join(' ')} failed: ${run.stderr}`);
}

function initRepository(root: string): void {
  git(root, 'init', '-q');
  git(root, 'add', '-A');
  git(root, ...fixtureCommit, 'base');
  // A second commit gives `--changed-since HEAD~1` a real range with changes in several files.
  for (const index of [1, 2, 5])
    fs.appendFileSync(
      path.join(root, `packages/pkg-1/src/module-${index}.ts`),
      `\nexport const touched${index} = ${index};\n`,
    );
  git(root, 'add', '-A');
  git(root, ...fixtureCommit, 'second');
}

// Measurement --------------------------------------------------------------------------------------------------

interface RunResult {
  ms: number;
  peakRssMiB: number;
}

interface RssRecord {
  samples: [number, number][];
}

const rssWindowMs = 25;
const bytesPerMiB = 1024 * 1024;

// Sum concurrent samples instead of adding the lifetime peaks of separate Node processes.
export function peakNodeMiB(directory: string): number {
  const windows = new Map<number, number>();
  const records = fs.readdirSync(directory).filter((name) => name.endsWith('.rss.json'));
  assert.ok(records.length > 0, 'The RSS preload wrote no samples');
  for (const name of records) {
    const record: RssRecord = JSON.parse(fs.readFileSync(path.join(directory, name), 'utf8'));
    assert.ok(Array.isArray(record.samples) && record.samples.length, `No RSS samples in ${name}`);
    const peakPerWindow = new Map<number, number>();
    for (const [time, rss] of record.samples) {
      assert.ok(
        Number.isSafeInteger(time) && time >= 0 && Number.isSafeInteger(rss) && rss > 0,
        `Invalid RSS sample in ${name}`,
      );
      const window = Math.floor(time / rssWindowMs);
      peakPerWindow.set(window, Math.max(peakPerWindow.get(window) ?? 0, rss));
    }
    for (const [window, rss] of peakPerWindow) windows.set(window, (windows.get(window) ?? 0) + rss);
  }
  return Math.max(...windows.values()) / bytesPerMiB;
}

export function assertFixtureReport(exitCode: number, stdout: string, minimumFiles?: number): void {
  const result = scanResponse(exitCode, stdout, '', pillarOrder);
  if (result.status !== 'complete') {
    const failures = result.status === 'incomplete' && result.incompleteCheckers;
    const details = failures
      ? failures.map(({ checker, reason }) => `${checker} (${reason})`).join(', ')
      : result.notes;
    assert.fail(`Incomplete fixture scan: ${details}`);
  }
  // The fixture has configured TypeScript and JSX sources for every checker, even when the diff yields no findings.
  for (const checker of pillarOrder) {
    const section = result.report[checker];
    assert.ok(section, `No ${checker} result for the fixture`);
    if (minimumFiles !== undefined) {
      const count = section.scannedFiles;
      assert.ok(
        typeof count === 'number' && Number.isSafeInteger(count) && count >= minimumFiles,
        `${checker} reported ${count} scanned files for a fixture with ${minimumFiles} source files`,
      );
    }
    const skipped = section.skippedFiles;
    assert.ok(
      skipped === undefined || skipped === 0 || (Array.isArray(skipped) && skipped.length === 0),
      `${checker} skipped fixture files`,
    );
  }
}

function scan(root: string, cacheRoot: string, flags: readonly string[], scratch: string): RunResult {
  const rssDirectory = fs.mkdtempSync(path.join(scratch, 'rss-'));
  const started = performance.now();
  const run = spawnSync(process.execPath, [bin, 'check', '--json', ...flags], {
    cwd: root,
    encoding: 'utf8',
    maxBuffer: 1 << 28,
    windowsHide: true,
    timeout: 300_000,
    env: {
      ...process.env,
      LOADWISE_AGENT: '0',
      LOADWISE_CRASH_REPORTS: '0',
      LOADWISE_SCAN_CACHE_ROOT: cacheRoot,
      LOADWISE_NO_CACHE: '0',
      LOADWISE_REPLAY: '0',
      NODE_OPTIONS: [process.env.NODE_OPTIONS, `--import=${rssPreload}`].filter(Boolean).join(' '),
      BENCH_RSS_DIRECTORY: rssDirectory,
    },
  });
  const ms = performance.now() - started;
  if (run.error) throw run.error;
  assert.ok(run.status === 0 || run.status === 1, `check ${flags.join(' ')} exited ${run.status}\n${run.stderr}`);
  assertFixtureReport(run.status, run.stdout, flags.length ? undefined : workspaceCount * filesPerWorkspace);
  return { ms, peakRssMiB: peakNodeMiB(rssDirectory) };
}

export function summarize(results: readonly RunResult[]): ScenarioMeasurement {
  // Keep the measured precision for comparisons and future baselines. Round only the human-readable table.
  return {
    medianMs: median(results.map((result) => result.ms)),
    peakRssMiB: median(results.map((result) => result.peakRssMiB)),
  };
}

export function measure(runs: number, scratch: string): { measurements: Measurements; fileCount: number } {
  const root = path.join(scratch, 'fixture');
  const fileCount = makeFixture(root);
  initRepository(root);
  const freshCache = () => fs.mkdtempSync(path.join(scratch, 'cache-'));
  const repeat = (run: (index: number) => RunResult) =>
    summarize(Array.from({ length: runs }, (_, index) => run(index)));

  const cold = repeat(() => scan(root, freshCache(), [], scratch));
  const sharedCache = freshCache();
  scan(root, sharedCache, [], scratch); // priming scan, not measured
  const warm = repeat(() => scan(root, sharedCache, [], scratch));
  const changedSince = repeat(() => scan(root, freshCache(), ['--changed-since', 'HEAD~1'], scratch));
  const incremental = repeat((index) => {
    fs.appendFileSync(path.join(root, editedFile), `\nexport const gateEdit${index} = ${index};\n`);
    return scan(root, sharedCache, [], scratch);
  });
  // The incremental runs left the file edited, which is the `--uncommitted` selection.
  const uncommitted = repeat(() => scan(root, freshCache(), ['--uncommitted'], scratch));
  return {
    fileCount,
    measurements: { cold, warm, incremental, 'changed-since': changedSince, uncommitted },
  };
}

// Reporting ----------------------------------------------------------------------------------------------------

export function readBaselineFile(file: string, requiredPlatform?: string): BaselineFile {
  const parsed: BaselineFile = fs.existsSync(file)
    ? JSON.parse(fs.readFileSync(file, 'utf8'))
    : { schema: 1, platforms: {} };
  assert.equal(parsed.schema, 1, `Unsupported baseline schema in ${file}`);
  assert.ok(isRecord(parsed.platforms), `Invalid baseline platforms in ${file}`);
  if (requiredPlatform && !Object.hasOwn(parsed.platforms, requiredPlatform))
    throw new Error(`No baseline for ${requiredPlatform} in ${file}`);
  for (const [platform, baseline] of Object.entries(parsed.platforms)) {
    const scenarios = baseline?.scenarios;
    assert.ok(
      isRecord(scenarios) && scenarioNames.some((name) => Object.hasOwn(scenarios, name)),
      `No baseline scenarios for ${platform}`,
    );
    for (const name of scenarioNames) {
      const measurement = scenarios[name];
      if (measurement === undefined && platform !== requiredPlatform) continue;
      assert.ok(
        measurement &&
          Number.isFinite(measurement.medianMs) &&
          measurement.medianMs >= 0 &&
          Number.isFinite(measurement.peakRssMiB) &&
          measurement.peakRssMiB > 0,
        `Missing or invalid ${name} measurements for ${platform}`,
      );
    }
  }
  return parsed;
}

function formatTable(comparisons: readonly Comparison[]): string {
  const header = ['scenario', 'median ms', 'base ms', 'Node peak RSS MiB', 'base MiB', 'status'];
  const rows = comparisons.map(({ scenario, measured, baseline, timeRegressed, rssRegressed }) => [
    scenario,
    measured.medianMs.toFixed(2),
    baseline ? baseline.medianMs.toFixed(2) : '-',
    measured.peakRssMiB.toFixed(2),
    baseline ? baseline.peakRssMiB.toFixed(2) : '-',
    !baseline
      ? 'no baseline'
      : timeRegressed || rssRegressed
        ? `REGRESSION (${[timeRegressed && 'time', rssRegressed && 'rss'].filter(Boolean).join('+')})`
        : 'ok',
  ]);
  const widths = header.map((title, column) => Math.max(title.length, ...rows.map((row) => row[column].length)));
  const line = (cells: string[]) => cells.map((cell, column) => cell.padEnd(widths[column])).join('  ');
  return [line(header), ...rows.map(line)].join('\n');
}

// A fixed file in the repository: the gate never reads or writes a path taken from its arguments.
const baselinePath = path.resolve(import.meta.dirname, '../../bench/perf-baseline.json');

// The baseline is read and, with --update-baseline, written, so a path argument must stay inside the repository.
function main(argv: string[]): number {
  const { values } = parseArgs({
    args: argv,
    options: {
      runs: { type: 'string', default: '5' },
      json: { type: 'boolean', default: false },
      'update-baseline': { type: 'boolean', default: false },
      'require-baseline': { type: 'boolean', default: false },
    },
  });
  const runs = Number(values.runs);
  if (!Number.isSafeInteger(runs) || runs < 1) throw new Error('--runs must be a positive integer');
  const key = platformKey();
  const requiredPlatform = values['require-baseline'] && !values['update-baseline'] ? key : undefined;
  const baselineFile = readBaselineFile(baselinePath, requiredPlatform);
  const baseline = baselineFile.platforms[key];

  const scratch = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-perf-gate-'));
  try {
    const { measurements, fileCount } = measure(runs, scratch);
    const comparisons = compareAll(measurements, baseline?.scenarios);
    const regressed = hasRegression(comparisons);
    if (values['update-baseline']) {
      baselineFile.platforms[key] = { node: process.version, runs, scenarios: measurements };
      fs.writeFileSync(baselinePath, JSON.stringify(baselineFile, null, 2) + '\n');
    }
    if (values.json) {
      console.log(
        JSON.stringify(
          {
            platform: key,
            node: process.version,
            runs,
            fileCount,
            rssScope: 'node-processes-only',
            resultReplay: false,
            thresholds: defaultThresholds,
            comparisons,
            regressed,
          },
          null,
          2,
        ),
      );
    } else {
      console.log(
        `${key}, ${process.version}, ${fileCount} files in ${workspaceCount} workspaces, median of ${runs} runs`,
      );
      console.log(formatTable(comparisons));
      console.log('Checks rescan the fixture. Warm runs reuse the cache directory with result replay off.');
      console.log('RSS excludes the Go engine. Older Node-only builds ran the checkers inside the measured processes.');
      if (!baseline) console.log(`No baseline for ${key}; nothing was compared.`);
      if (values['update-baseline']) console.log(`Baseline for ${key} written to ${baselinePath}`);
    }
    return regressed && !values['update-baseline'] ? 1 : 0;
  } finally {
    cleanupBenchmarkFixture(scratch, () => fs.rmSync(scratch, { recursive: true, force: true }));
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    process.exitCode = main(process.argv.slice(2));
  } catch (error) {
    console.error(
      `perf-gate harness failure: ${error instanceof Error ? (error.stack ?? error.message) : String(error)}`,
    );
    process.exitCode = 2;
  }
}
