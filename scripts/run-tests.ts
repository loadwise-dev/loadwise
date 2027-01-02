// Runs the test suite: `npm test` and each CI shard share this one list of test files.
// Full-suite CI uses --ci-shard=I/N (or I,J/N) for stable file assignments. Node's --test-shard is an alternative.
// Forward Node options before the test files so Node parses them as options.

import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { userSetHeapLimit } from '../lib/shared/system/heap-limit.js';
import { testFiles, unitTestFiles } from './test-files.js';
import { withDefaultTestTimeout } from './test-timeout.js';
import { slowSuiteWeights, timingSuiteWeights } from './test-weights.js';

function currentTests(glob: string, expand: boolean): string[] {
  const sourceGlob = glob.slice('dist/'.length).replace(/\.js$/, '.ts');
  const expected = fs.globSync(sourceGlob).map((source) => path.join('dist', source.replace(/\.ts$/, '.js')));
  if (expected.length === 0) throw new Error(`No test sources match ${sourceGlob}`);

  const compiled = new Set(fs.globSync(glob).map((file) => path.normalize(file)));
  for (const file of expected) {
    if (!compiled.has(file)) throw new Error(`Missing compiled test ${file}. Run npm run build.`);
  }
  // Keep Node's compact glob on clean builds. An incremental build can leave output for deleted or moved sources.
  return !expand && compiled.size === expected.length ? [glob] : expected.sort();
}

// Options used to configure or load tests may take a separate value before the test paths.
const nodeOptionsWithValues = new Set([
  '--experimental-test-isolation',
  '--experimental-test-tag-filter',
  '--test-concurrency',
  '--test-coverage-branches',
  '--test-coverage-exclude',
  '--test-coverage-functions',
  '--test-coverage-include',
  '--test-coverage-lines',
  '--test-global-setup',
  '--test-isolation',
  '--test-name-pattern',
  '--test-random-seed',
  '--test-reporter',
  '--test-reporter-destination',
  '--test-rerun-failures',
  '--test-shard',
  '--test-skip-pattern',
  '--test-timeout',
  '--conditions',
  '-C',
  '--env-file',
  '--env-file-if-exists',
  '--experimental-loader',
  '--import',
  '--loader',
  '--redirect-warnings',
  '--require',
  '-r',
  '--unhandled-rejections',
  '--watch-path',
]);

function runnerArguments(args: readonly string[]) {
  const options: string[] = [];
  const files: string[] = [];
  let shardOption: string | undefined;
  let nodeShard = false;
  let unitOnly = false;
  for (let index = 0; index < args.length; index += 1) {
    // Node accepts underscores in option names. Preserve patterns and paths after the equals sign.
    const argument = args[index].replace(/^--(?:experimental[-_])?test[-_][^=]*/, (name) => name.replaceAll('_', '-'));
    if (argument === '--') {
      files.push(...args.slice(index + 1));
      break;
    }
    if (argument === '--unit') {
      unitOnly = true;
    } else if (argument.startsWith('--ci-shard=')) {
      if (shardOption) throw new Error('Pass --ci-shard once.');
      shardOption = argument;
    } else if (argument.startsWith('-')) {
      if (argument === '--test-shard' || argument.startsWith('--test-shard=')) nodeShard = true;
      options.push(argument);
      if (nodeOptionsWithValues.has(argument) && index + 1 < args.length) {
        index += 1;
        options.push(args[index]);
      }
    } else {
      files.push(argument);
    }
  }
  if (shardOption && nodeShard) throw new Error('--ci-shard cannot be combined with --test-shard.');
  if (unitOnly && files.length) throw new Error('--unit cannot be combined with explicit test files.');
  return { options, files, shardOption, unitOnly };
}

function discoverUnitTests(): string[] {
  if (fs.existsSync('test/manual-session.ts')) return unitTestFiles.flatMap((file) => currentTests(file, false));
  // Node's test patterns can silently skip missing literal paths in a compiled-only checkout.
  for (const file of unitTestFiles) {
    if (!fs.statSync(file, { throwIfNoEntry: false })?.isFile())
      throw new Error(`Missing compiled test ${file}. Run npm run build.`);
  }
  return unitTestFiles;
}

// Every suite is listed by path, so the linear-time suites can be split from the others on every platform.
function discoverTests(): string[] {
  if (fs.existsSync('test/manual-session.ts')) return testFiles.flatMap((glob) => currentTests(glob, true));
  // A shard can legitimately be empty, but the compiled-only tree must contain tests before sharding.
  const compiled = fs.globSync(testFiles);
  if (!compiled.length) throw new Error('No compiled tests found. Run npm run build.');
  return compiled;
}

function ciShard(files: readonly string[], option: string): string[] {
  // A comma list such as 1,3/4 runs several shards in one Node process, so a runner covering two shards has no idle
  // tail between them.
  const match = /^--ci-shard=([1-9]\d*(?:,[1-9]\d*)*)\/([1-9]\d*)$/.exec(option);
  const indexes = match?.[1].split(',').map(Number) ?? [];
  const count = Number(match?.[2]);
  if (
    !Number.isSafeInteger(count) ||
    !indexes.length ||
    indexes.some((index) => !Number.isSafeInteger(index) || index > count)
  ) {
    throw new Error('Expected --ci-shard=I/N or I,J/N with 1 <= I <= N.');
  }
  const selectedBuckets = new Set(indexes.map((index) => index - 1));
  // Node's sorted round-robin assignment repeatedly groups expensive suites together. The known slow suites are
  // placed by weight, and hashing the name of every other suite spreads the small ones evenly while adding a file
  // preserves every existing suite's assignment.
  const suites = files.map((file) => ({
    file,
    name: path
      .relative('dist/test', file)
      .split(path.sep)
      .join('/')
      .replace(/\.test\.js$/, ''),
  }));
  const selected = new Set(suites.map(({ name }) => name));
  const slowBuckets = new Map([
    ...slowSuiteBuckets(count, selected, slowSuiteWeights),
    ...slowSuiteBuckets(count, selected, timingSuiteWeights),
  ]);
  return suites
    .filter(({ name }) => {
      const bucket = slowBuckets.get(name) ?? createHash('sha256').update(name).digest().readUInt32BE() % count;
      return selectedBuckets.has(bucket);
    })
    .map(({ file }) => file);
}

// Longest-processing-time assignment over the weighted suites in the selection, so an explicit subset of them is
// balanced too. Every shard of one CI job passes the same file list, so they agree on it.
function slowSuiteBuckets(
  count: number,
  selected: ReadonlySet<string>,
  weights: Readonly<Record<string, number>>,
): Map<string, number> {
  const bySize = Object.entries(weights)
    .filter(([name]) => selected.has(name))
    .sort(([nameA, weightA], [nameB, weightB]) => weightB - weightA || nameA.localeCompare(nameB));
  // More shards than slow suites leave the extra shards with hashed suites only.
  const loads = Array.from({ length: Math.min(count, bySize.length) }, () => 0);
  const buckets = new Map<string, number>();
  for (const [name, weight] of bySize) {
    const lightest = loads.indexOf(Math.min(...loads));
    loads[lightest] += weight;
    buckets.set(name, lightest);
  }
  return buckets;
}

// Node starts a process per test file, and those processes do not inherit the runner's own --max-old-space-size,
// so one runaway suite once grew to 42 GB. They do inherit NODE_OPTIONS, so the cap goes there unless the caller
// already chose a heap size. 4096 MB matches Node's default on CI's 16 GB runners and the checkers' minimum.
const defaultTestHeapMegabytes = 4096;
const testHeapVariable = 'LOADWISE_TEST_HEAP_MB';

function testEnvironment(env: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  if (userSetHeapLimit(env.NODE_OPTIONS, [])) return env;
  const megabytes = env[testHeapVariable] || String(defaultTestHeapMegabytes);
  if (!/^[1-9]\d*$/.test(megabytes)) throw new Error(`${testHeapVariable} must be a whole number of megabytes.`);
  return { ...env, NODE_OPTIONS: `${env.NODE_OPTIONS ?? ''} --max-old-space-size=${megabytes}`.trim() };
}

// A suite that imports this helper compares the run times of two input sizes. Seven other suites running beside it on
// a shared CI runner can slow one size and not the other, so these suites run afterwards, one at a time.
const timingHelperImport = /\bfrom\s*["'][^"'\n]*\/linear-time\.js["']/;
// Each timing measurement starts from a collected heap, and a larger young generation keeps the full-size input's
// allocations from reaching the old generation, whose collections would cost the larger input disproportionately.
const timingNodeOptions = ['--expose-gc', '--max-semi-space-size=64'];

// Two Node processes would each start a reporter and each run a global setup: a report file would be rewritten, a
// single-document report (TAP, JUnit) would be printed twice, and a setup would run twice. Coverage would cover only
// one group, --test-shard would shard each group on its own, two runs would rewrite one rerun-failures manifest, and suites sharing one process (isolation none) would
// be split apart. Such a run therefore keeps every suite in one process.
const singleProcessOptions = [
  '--test-reporter',
  '--test-reporter-destination',
  '--test-global-setup',
  '--test-shard',
  '--test-rerun-failures',
  '--experimental-test-coverage',
];
const isolationOptions = ['--test-isolation', '--experimental-test-isolation'];

function needsOneProcess(testOptions: readonly string[]): boolean {
  return testOptions.some((option, index) => {
    const [name, value = testOptions[index + 1]] = option.split('=', 2);
    if (singleProcessOptions.includes(name) || name.startsWith('--test-coverage-')) return true;
    return isolationOptions.includes(name) && value === 'none';
  });
}

/** The timing group always runs one suite at a time, so a caller's concurrency applies to the parallel group only. */
function withoutConcurrency(testOptions: readonly string[]): string[] {
  return testOptions.filter(
    (option, index) => !option.startsWith('--test-concurrency') && testOptions[index - 1] !== '--test-concurrency',
  );
}

function splitTimingSuites(files: readonly string[], testOptions: readonly string[]) {
  const together = { parallel: files, timing: [] };
  if (needsOneProcess(testOptions)) return together;
  // A glob pattern passed as an explicit test path cannot be split.
  if (files.some((file) => !fs.statSync(file, { throwIfNoEntry: false })?.isFile())) return together;
  const timing = files.filter((file) => timingHelperImport.test(fs.readFileSync(file, 'utf8')));
  return { parallel: files.filter((file) => !timing.includes(file)), timing };
}

// Windows rejects a command line longer than this, which the full list of suites exceeds. Node expands brace patterns
// itself and sorts the files it finds, so one `folder/{a,b}.test.js` pattern per folder runs the same suites.
const windowsCommandLineLimit = 32_767;
// Room for the quotes Windows may add around each argument and the space before it.
const argumentSeparatorLength = 3;
const testSuffix = '.test.js';
const plainTestName = /^[\w.-]+$/;

function commandLineLength(args: readonly string[]): number {
  return args.reduce((length, argument) => length + argument.length + argumentSeparatorLength, 0);
}

function folderPatterns(files: readonly string[]): string[] {
  const namesByFolder = new Map<string, string[]>();
  const literal: string[] = [];
  for (const file of files) {
    const name = path.basename(file, testSuffix);
    if (!file.endsWith(testSuffix) || !plainTestName.test(name)) {
      literal.push(file);
      continue;
    }
    const folder = path.dirname(file).split(path.sep).join('/');
    namesByFolder.set(folder, [...(namesByFolder.get(folder) ?? []), name]);
  }
  const patterns = [...namesByFolder].map(([folder, names]) =>
    names.length === 1 ? `${folder}/${names[0]}${testSuffix}` : `${folder}/{${names.join(',')}}${testSuffix}`,
  );
  return [...patterns, ...literal];
}

function runNodeTests(
  nodeOptions: readonly string[],
  testOptions: readonly string[],
  files: readonly string[],
): number {
  const leading = ['--import', './dist/test/manual-session.js', ...nodeOptions, '--test', ...testOptions, '--'];
  const tooLong =
    process.platform === 'win32' &&
    commandLineLength([process.execPath, ...leading, ...files]) > windowsCommandLineLimit;
  const suiteTimeoutMs = 60 * 60_000;
  const run = spawnSync(process.execPath, [...leading, ...(tooLong ? folderPatterns(files) : files)], {
    timeout: testOptions.includes('--watch') ? undefined : suiteTimeoutMs,
    stdio: 'inherit',
    env: testEnvironment(process.env),
  });
  if (run.error && 'code' in run.error && run.error.code === 'ETIMEDOUT') {
    console.error(`The Node test runner timed out after ${suiteTimeoutMs} ms.`);
  } else if (run.error) console.error(`Could not start the Node test runner: ${run.error.message}`);
  else if (run.signal) console.error(`The Node test runner terminated with signal ${run.signal}.`);
  return run.status ?? 1;
}

// More suites at once than cores leaves them waiting on each other, and fewer leaves a large machine idle. The floor
// keeps the concurrency CI's 4-vCPU runners and their job timeouts were tuned for.
const minimumTestConcurrency = 8;
const maximumTestConcurrency = 16;
const reservedCores = 2;
const testConcurrencyVariable = 'LOADWISE_TEST_CONCURRENCY';

function parallelConcurrency(env: NodeJS.ProcessEnv): number {
  const configured = env[testConcurrencyVariable];
  if (configured) {
    if (!/^[1-9]\d*$/.test(configured)) throw new Error(`${testConcurrencyVariable} must be a positive whole number.`);
    const concurrency = Number(configured);
    if (concurrency > maximumTestConcurrency)
      throw new Error(`${testConcurrencyVariable} cannot exceed ${maximumTestConcurrency}.`);
    return concurrency;
  }
  return Math.min(maximumTestConcurrency, Math.max(minimumTestConcurrency, os.availableParallelism() - reservedCores));
}

const { options: callerOptions, files: explicitFiles, shardOption, unitOnly } = runnerArguments(process.argv.slice(2));
const options = withDefaultTestTimeout(callerOptions, process.env);
const selectedTests = explicitFiles.length ? explicitFiles : unitOnly ? discoverUnitTests() : discoverTests();
const files = shardOption ? ciShard(selectedTests, shardOption) : selectedTests;
const { parallel, timing } = splitTimingSuites(files, options);
// Tests may deliberately use another engine. A checkout build is the only one this stamp describes.
if (process.env.LOADWISE_ENGINE_BINARY === undefined && fs.existsSync('engine/bin')) {
  const script = path.resolve(import.meta.dirname, '../../scripts/go-engine/build-stamp.mjs');
  const { buildStampProblem } = await import(pathToFileURL(script).href);
  const problem: string | undefined = buildStampProblem();
  if (problem) console.warn(`Warning: ${problem}. Run npm run build:engine before trusting the results.`);
}
// Node treats an empty file list as automatic discovery, so an empty group is not run.
const statuses = [
  parallel.length
    ? runNodeTests([], [`--test-concurrency=${parallelConcurrency(process.env)}`, ...options], parallel)
    : 0,
  timing.length ? runNodeTests(timingNodeOptions, [...withoutConcurrency(options), '--test-concurrency=1'], timing) : 0,
];
process.exitCode = statuses.find((status) => status !== 0) ?? 0;
