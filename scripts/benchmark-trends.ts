import { execFileSync, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { performance } from 'node:perf_hooks';
import { isDeepStrictEqual } from 'node:util';
import { packagePath, packageRoot } from '../lib/shared/package-root.js';
import { errorCode } from '../lib/shared/system/error-code.js';
import { isRecord } from '../lib/shared/system/is-record.js';
import { requireProgram } from './find-program.js';

interface TimingSummary {
  median: number;
  minimum: number;
  maximum: number;
}

interface BenchmarkSample {
  milliseconds: number;
  workloadOutput: string;
}

interface BenchmarkResult extends TimingSummary {
  benchmark: string;
  workloadId: string;
  samples: BenchmarkSample[];
}

interface Snapshot {
  revision: string;
  environment: {
    node: string;
    platform: string;
    arch: string;
    cpu: string;
    image: string;
  };
  sampleCount: number;
  benchmarks: BenchmarkResult[];
}

const sampleCount = 3;
const workloads = [
  ['scanner', ['dist/bench/scanner.js', 'dist/bench/large.js']],
  ['patterns', ['dist/bench/patterns.js']],
] as const;

function isTiming(value: unknown): value is number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0;
}

function isBenchmarkSample(value: unknown): value is BenchmarkSample {
  return isRecord(value) && isTiming(value.milliseconds) && typeof value.workloadOutput === 'string';
}

function isBenchmarkResult(value: unknown, expectedSamples: number): value is BenchmarkResult {
  if (!isRecord(value)) return false;
  const { benchmark, workloadId, median, minimum, maximum, samples } = value;
  if (
    typeof benchmark !== 'string' ||
    !benchmark ||
    typeof workloadId !== 'string' ||
    !workloadId ||
    !Array.isArray(samples) ||
    samples.length !== expectedSamples ||
    !samples.every(isBenchmarkSample)
  )
    return false;
  const summary = summarizeTimings(samples.map(({ milliseconds }) => milliseconds));
  return isTiming(median) && median === summary.median && minimum === summary.minimum && maximum === summary.maximum;
}

function isSnapshot(value: unknown): value is Snapshot {
  if (!isRecord(value)) return false;
  const { revision, environment, sampleCount: count, benchmarks } = value;
  if (
    typeof revision !== 'string' ||
    !/^(?:[a-f\d]{40}|[a-f\d]{64})$/i.test(revision) ||
    !isRecord(environment) ||
    typeof count !== 'number' ||
    !Number.isSafeInteger(count) ||
    count < 1 ||
    !Array.isArray(benchmarks) ||
    !benchmarks.length
  )
    return false;
  return (
    ['node', 'platform', 'arch', 'cpu', 'image'].every((key) => typeof environment[key] === 'string') &&
    benchmarks.every((record: unknown) => isBenchmarkResult(record, count)) &&
    new Set(benchmarks.map(({ benchmark }) => benchmark)).size === benchmarks.length
  );
}

export function readPriorSnapshot(filename?: string): Snapshot | undefined {
  if (!filename) return;
  let snapshot: unknown;
  try {
    snapshot = JSON.parse(fs.readFileSync(filename, 'utf8'));
  } catch (error: unknown) {
    if (errorCode(error) === 'ENOENT') return;
    const reason = error instanceof SyntaxError ? 'it contains invalid JSON' : 'the file could not be read';
    console.warn(`Ignoring the prior benchmark snapshot because ${reason}. Starting a new baseline.`);
    return;
  }
  if (isSnapshot(snapshot)) return snapshot;
  console.warn(
    'Ignoring the prior benchmark snapshot because required fields are missing or invalid. Starting a new baseline.',
  );
}

function identifyWorkload(modules: readonly string[]): string {
  // Hash the code that generates and runs the fixtures, leaving the scanner implementation free to change.
  const moduleDigests = modules.map((module) =>
    createHash('sha256')
      .update(fs.readFileSync(packagePath(module)))
      .digest('hex'),
  );
  return createHash('sha256')
    .update(JSON.stringify([sampleCount, moduleDigests]))
    .digest('hex');
}

export function sameBenchmarkConditions(
  current: Pick<Snapshot, 'environment' | 'sampleCount'>,
  previous: Pick<Snapshot, 'environment' | 'sampleCount'>,
): boolean {
  return current.sampleCount === previous.sampleCount && isDeepStrictEqual(current.environment, previous.environment);
}

export function findComparableBenchmark(
  current: Pick<BenchmarkResult, 'benchmark' | 'workloadId'>,
  previous: readonly BenchmarkResult[],
): BenchmarkResult | undefined {
  return previous.find((record) => record.benchmark === current.benchmark && record.workloadId === current.workloadId);
}

export function summarizeTimings(samples: number[]): TimingSummary {
  const ordered = [...samples].sort((left, right) => left - right);
  const middle = Math.floor(ordered.length / 2);
  const median = ordered.length % 2 === 0 ? (ordered[middle - 1] + ordered[middle]) / 2 : ordered[middle];
  return { median, minimum: ordered[0], maximum: ordered[ordered.length - 1] };
}

export function classifyTrend(current: TimingSummary, previous?: TimingSummary): string {
  if (!previous) return 'baseline';
  if (current.maximum < previous.minimum) return 'faster';
  if (current.minimum > previous.maximum) return 'slower';
  return 'within observed noise';
}

function measure(benchmark: string): BenchmarkSample {
  const started = performance.now();
  const run = spawnSync(process.execPath, [packagePath('dist/bench', `${benchmark}.js`)], {
    cwd: packageRoot,
    encoding: 'utf8',
    timeout: 180_000,
  });
  if (run.error) throw run.error;
  if (run.status !== 0) throw new Error(`${benchmark} exited ${run.status}\n${run.stdout}\n${run.stderr}`);
  return { milliseconds: performance.now() - started, workloadOutput: run.stdout.trim() };
}

function main(reportPath: string, priorPath?: string): void {
  if (!reportPath) throw new Error('Usage: node dist/scripts/benchmark-trends.js <output.json> [prior.json]');
  const previous = readPriorSnapshot(priorPath);
  const gitTimeoutMs = 60_000;
  const snapshot: Snapshot = {
    revision: execFileSync(requireProgram('git'), ['rev-parse', 'HEAD'], {
      cwd: packageRoot,
      encoding: 'utf8',
      timeout: gitTimeoutMs,
    }).trim(),
    environment: {
      node: process.version,
      platform: process.platform,
      arch: process.arch,
      cpu: os.cpus()[0]?.model ?? 'unknown',
      image: process.env.ImageOS ?? os.release(),
    },
    sampleCount,
    benchmarks: [],
  };
  const comparable = previous && sameBenchmarkConditions(snapshot, previous);
  const summary = [
    `## Scanner benchmark trends\n\nRevision \`${snapshot.revision}\` on ${snapshot.environment.platform} ${snapshot.environment.arch} with Node ${snapshot.environment.node}.\n`,
    comparable
      ? `Compared to \`${previous.revision}\` where workloads match.\n`
      : 'Baseline run for this environment.\n',
    'Elapsed time in milliseconds for three separate benchmark processes. Ranges show observed variability.\n',
    '| Benchmark | Median | Range | Previous median | Trend |',
    '| --- | ---: | ---: | ---: | --- |',
  ];
  for (const [benchmark, modules] of workloads) {
    const workloadId = identifyWorkload(modules);
    const samples = Array.from({ length: sampleCount }, () => measure(benchmark));
    const result = summarizeTimings(samples.map(({ milliseconds }) => milliseconds));
    const benchmarkResult = { benchmark, workloadId, samples, ...result };
    snapshot.benchmarks.push(benchmarkResult);
    const old = findComparableBenchmark(benchmarkResult, comparable ? previous.benchmarks : []);
    summary.push(
      `| ${benchmark} | ${result.median.toFixed(1)} | ${result.minimum.toFixed(1)}–${result.maximum.toFixed(1)} | ${old?.median.toFixed(1) ?? '—'} | ${classifyTrend(result, old)} |`,
    );
  }
  fs.writeFileSync(reportPath, `${JSON.stringify(snapshot, null, 2)}\n`);
  const markdown = `${summary.join('\n')}\n`;
  if (process.env.GITHUB_STEP_SUMMARY) fs.appendFileSync(process.env.GITHUB_STEP_SUMMARY, markdown);
  process.stdout.write(markdown);
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) {
  main(process.argv[2], process.argv[3]);
}
