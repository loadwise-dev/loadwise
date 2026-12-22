// Proves the Go engine reports what the TypeScript engine reports, on pinned corpus repositories, and holds each Go run
// to the time and memory limits in compare-engines.json.
//
//   node scripts/go-engine/compare-engines.mjs                      the fast set, fetched at its pinned commits
//   node scripts/go-engine/compare-engines.mjs --set full --shard 2/8
//   node scripts/go-engine/compare-engines.mjs --repos NodeGoat,rallly --corpus <folder of pinned checkouts>
//
// Other options: --out <folder> (reports and differences), --engine <binary>, --js-root <checkout with a built dist/>.
// Build first: `npx tsc -p tsconfig.json` and `node scripts/go-engine/build.mjs --require`.
// Exits 1 when a repository differs, is handed over to Node, fails to run or exceeds a limit.
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { binaryPath, repositoryRoot } from './common.mjs';

const handoverExitCode = 3;
// 0 is clean, 1 has findings, 2 is an incomplete scan. All three print a report.
const reportExitCodes = new Set([0, 1, 2]);
const checkArguments = ['check', '--json', '--all-findings'];
const runTimeoutMs = 30 * 60_000;
const printedValueLength = 300;
const bytesPerMiB = 1024 * 1024;
// Variables that make the CLI behave as if an AI agent or an earlier loadwise setting were driving it.
const inheritedSettings = /^(CLAUDE|CURSOR_|CODEX_|ANTIGRAVITY_|COPILOT_|LOADWISE_|AI_AGENT)/i;
const memoryScript = path.join(import.meta.dirname, 'measure-process.ps1');

/** The identity of a list entry. A finding keeps it when only its details differ, so those are compared one by one. */
function keyOf(item) {
  if (!item?.ruleId) return JSON.stringify(item);
  return [item.ruleId, item.file, item.line, item.column, item.id].join('|');
}

const shown = (value) => String(JSON.stringify(value)).slice(0, printedValueLength);

function describe(item) {
  return item?.ruleId ? `${keyOf(item)} ${shown(item.message)}` : shown(item);
}

function diffLists(left, right, at, found) {
  const unmatched = new Map();
  for (const [index, item] of right.entries()) {
    const key = keyOf(item);
    if (!unmatched.has(key)) unmatched.set(key, []);
    unmatched.get(key).push({ item, index });
  }
  let previousIndex = -1;
  let reordered = false;
  for (const item of left) {
    const match = unmatched.get(keyOf(item))?.shift();
    if (!match) {
      found.push(`${at}: ONLY JS ${describe(item)}`);
      continue;
    }
    reordered ||= match.index < previousIndex;
    previousIndex = match.index;
    diffValues(item, match.item, item?.ruleId ? `${at}[${item.ruleId} ${item.file}:${item.line}]` : at, found);
  }
  for (const { item } of [...unmatched.values()].flat()) found.push(`${at}: ONLY GO ${describe(item)}`);
  if (reordered) found.push(`${at}: ORDER differs`);
}

function diffValues(left, right, at, found) {
  const isObject = (value) => value !== null && typeof value === 'object';
  if (Array.isArray(left) && Array.isArray(right)) return diffLists(left, right, at, found);
  if (isObject(left) && isObject(right) && !Array.isArray(left) && !Array.isArray(right)) {
    for (const name of new Set([...Object.keys(left), ...Object.keys(right)])) {
      // Each report names the engine that scanned it: the one expected difference, and the proof that Go ran in Go.
      if (name === 'engine' && typeof right[name] === 'string') {
        if (left[name] !== 'js' || right[name] !== 'go')
          found.push(`${at}.engine: expected js | go, got ${shown(left[name])} | ${shown(right[name])}`);
      } else diffValues(left[name], right[name], `${at}.${name}`, found);
    }
  } else if (left !== right) found.push(`${at}: js ${shown(left)} | go ${shown(right)}`);
}

const noteLines = (stderr) => stderr.split(/\r?\n/).filter(Boolean);

function parsedReport(stdout) {
  try {
    return JSON.parse(stdout);
  } catch {
    return undefined;
  }
}

/** `handover` (Go left the check to Node), `failed`, `different` or `identical`, with the lines that say why. */
function compareRuns(js, go) {
  if (go.code === handoverExitCode) return { status: 'handover', details: noteLines(go.stderr) };
  const reports = [];
  for (const [engine, result] of [
    ['js', js],
    ['go', go],
  ]) {
    const report = reportExitCodes.has(result.code) ? parsedReport(result.stdout) : undefined;
    if (!report) {
      const exit = result.signal ?? `exit ${result.code}`;
      return { status: 'failed', details: [`${engine} printed no report (${exit})`, ...noteLines(result.stderr)] };
    }
    reports.push(report);
  }
  const details = js.code === go.code ? [] : [`exit code: js ${js.code} | go ${go.code}`];
  diffValues(reports[0], reports[1], 'report', details);
  diffLists(noteLines(js.stderr), noteLines(go.stderr), 'stderr', details);
  return { status: details.length ? 'different' : 'identical', details };
}

/** Peak resident memory from GNU `time -v` (kbytes). */
function parseGnuTime(text) {
  const kibibytes = /Maximum resident set size \(kbytes\): (\d+)/.exec(text)?.[1];
  return kibibytes === undefined ? undefined : Number(kibibytes) / 1024;
}

/** Splits the block BSD `time -l` appends to stderr off the program's own notes; its resident size is in bytes. */
function splitBsdTime(stderr) {
  const start = stderr.search(/^ *[\d.]+ real +[\d.]+ user +[\d.]+ sys *$/m);
  if (start === -1) return { stderr, peakMemoryMiB: undefined };
  const bytes = /^ *(\d+) +maximum resident set size/m.exec(stderr.slice(start))?.[1];
  return {
    stderr: stderr.slice(0, start),
    peakMemoryMiB: bytes === undefined ? undefined : Number(bytes) / bytesPerMiB,
  };
}

function overLimits({ wallSeconds, peakMemoryMiB }, limits) {
  const problems = [];
  if (wallSeconds > limits.wallSeconds)
    problems.push(`wall time ${wallSeconds.toFixed(1)} s is over ${limits.wallSeconds} s`);
  if (peakMemoryMiB === undefined) problems.push('peak memory was not measured');
  else if (peakMemoryMiB > limits.peakMemoryMiB)
    problems.push(`peak memory ${peakMemoryMiB.toFixed(0)} MiB is over ${limits.peakMemoryMiB} MiB`);
  return problems;
}

/** The manifest pins to compare: the named ones, else a whole set, cut to shard `index/count` when given. */
function selectRepos(pins, names, shard) {
  const selected = names.map((name) => {
    const pin = pins.find((candidate) => candidate.name === name);
    if (!pin) throw new Error(`${name} is not in bench/corpus/manifest.json.`);
    return pin;
  });
  if (!shard) return selected;
  const [index, count] = shard.split('/').map(Number);
  if (!(index >= 1 && index <= count)) throw new Error(`--shard wants index/count, such as 2/8, not ${shard}.`);
  return selected.filter((_, position) => position % count === index - 1);
}

/** Runs a command with its streams in files, so a report of many MiB cannot fill a pipe. */
function runToFiles(command, args, { cwd, env, outputBase }) {
  const stdout = fs.openSync(`${outputBase}.json`, 'w');
  const stderr = fs.openSync(`${outputBase}.err`, 'w');
  const started = performance.now();
  return new Promise((resolve, reject) => {
    const child = spawn(command, args, {
      cwd,
      env,
      stdio: ['ignore', stdout, stderr],
      windowsHide: true,
      timeout: runTimeoutMs,
    });
    child.on('error', reject);
    child.on('close', (code, signal) => {
      fs.closeSync(stdout);
      fs.closeSync(stderr);
      resolve({
        code,
        signal,
        wallSeconds: (performance.now() - started) / 1000,
        stdout: fs.readFileSync(`${outputBase}.json`, 'utf8'),
        stderr: fs.readFileSync(`${outputBase}.err`, 'utf8'),
      });
    });
  });
}

/** The Go run under the platform's process accounting: its result plus peak memory. */
async function runMeasured(binary, options) {
  const measurement = `${options.outputBase}.measure`;
  fs.rmSync(measurement, { force: true });
  if (process.platform === 'darwin') {
    const result = await runToFiles('/usr/bin/time', ['-l', binary, ...checkArguments], options);
    return { ...result, ...splitBsdTime(result.stderr) };
  }
  if (process.platform === 'linux') {
    const result = await runToFiles('/usr/bin/time', ['-v', '-o', measurement, binary, ...checkArguments], options);
    return { ...result, peakMemoryMiB: parseGnuTime(fs.readFileSync(measurement, 'utf8')) };
  }
  const powershellArguments = ['-NoProfile', '-NonInteractive', '-ExecutionPolicy', 'Bypass', '-File', memoryScript];
  const result = await runToFiles(
    'powershell',
    [...powershellArguments, '-Report', measurement, '-Executable', binary, '-Arguments', checkArguments.join(' ')],
    options,
  );
  if (!fs.existsSync(measurement)) return result;
  const { wallSeconds, peakBytes } = JSON.parse(fs.readFileSync(measurement, 'utf8'));
  // The wrapper times the engine alone, without PowerShell's own start.
  return { ...result, wallSeconds, peakMemoryMiB: peakBytes / bytesPerMiB };
}

function engineEnvironment(out, overrides) {
  const inherited = Object.entries(process.env).filter(([name]) => !inheritedSettings.test(name));
  const state = path.join(out, 'state');
  return {
    ...Object.fromEntries(inherited),
    LOADWISE_NO_CACHE: '1',
    // Rules hidden by default are compared too.
    LOADWISE_SHOW_UNPROVEN_RULES: '1',
    // Review history must not carry over from the machine or from the other engine's run.
    LOCALAPPDATA: state,
    XDG_STATE_HOME: state,
    ...overrides,
  };
}

async function compareRepo(name, checkout, { out, engine, jsRoot }) {
  const folder = path.join(out, name);
  fs.mkdirSync(folder, { recursive: true });
  const js = await runToFiles(process.execPath, [path.join(jsRoot, 'dist/bin/loadwise.js'), ...checkArguments], {
    cwd: checkout,
    env: engineEnvironment(out, { LOADWISE_ENGINE: 'js', LOADWISE_GO_CHECK: '0' }),
    outputBase: path.join(folder, 'js'),
  });
  const go = await runMeasured(engine, {
    cwd: checkout,
    env: engineEnvironment(out, {
      LOADWISE_ENGINE: 'go',
      LOADWISE_PACKAGE_ROOT: jsRoot,
      // Says why on stderr when the engine hands the check over.
      LOADWISE_CHECK_DEBUG: '1',
    }),
    outputBase: path.join(folder, 'go'),
  });
  return { ...compareRuns(js, go), js, go };
}

/** Fetches the pins the way the corpus scorer does, with the same bytes on every platform. */
async function fetchCheckouts(pins, root, jsRoot) {
  Object.assign(process.env, {
    GIT_LFS_SKIP_SMUDGE: '1',
    GIT_CONFIG_COUNT: '2',
    GIT_CONFIG_KEY_0: 'core.autocrlf',
    GIT_CONFIG_VALUE_0: 'false',
    GIT_CONFIG_KEY_1: 'core.longpaths',
    GIT_CONFIG_VALUE_1: 'true',
  });
  const script = pathToFileURL(path.join(jsRoot, 'dist/scripts/prepare-corpus.js'));
  const { prepareCorpus } = await import(script.href);
  await prepareCorpus(root, { repos: pins });
}

function verifyCheckout(checkout, commit) {
  const head = execFileSync('git', ['-C', checkout, 'rev-parse', 'HEAD'], { encoding: 'utf8', windowsHide: true });
  if (head.trim() !== commit) throw new Error(`${checkout} is not at its pinned commit ${commit}.`);
}

function option(name, fallback) {
  const index = process.argv.indexOf(name);
  return index === -1 ? fallback : process.argv[index + 1];
}

async function main() {
  const settings = JSON.parse(fs.readFileSync(path.join(import.meta.dirname, 'compare-engines.json'), 'utf8'));
  const manifestFile = path.join(repositoryRoot, 'bench', 'corpus', 'manifest.json');
  const { repos: pins } = JSON.parse(fs.readFileSync(manifestFile, 'utf8'));
  const set = option('--set', 'fast');
  if (set !== 'fast' && set !== 'full') throw new Error(`--set is fast or full, not ${set}.`);
  const setNames = set === 'fast' ? settings.fastRepos : pins.map(({ name }) => name);
  const names = option('--repos')?.split(',') ?? setNames;
  const selected = selectRepos(pins, names, option('--shard'));

  const out = path.resolve(option('--out', path.join(os.tmpdir(), 'loadwise-compare-engines')));
  const jsRoot = path.resolve(option('--js-root', repositoryRoot));
  const engine = path.resolve(option('--engine', binaryPath()));
  fs.mkdirSync(out, { recursive: true });
  let corpus = option('--corpus');
  if (!corpus) {
    corpus = path.join(out, 'corpus');
    await fetchCheckouts(selected, corpus, jsRoot);
  }

  const summary = [];
  for (const { name, commit } of selected) {
    const checkout = path.resolve(corpus, name);
    verifyCheckout(checkout, commit);
    const { status, details, js, go } = await compareRepo(name, checkout, { out, engine, jsRoot });
    const problems = status === 'identical' || status === 'different' ? overLimits(go, limitsFor(settings, name)) : [];
    const lines = [...details, ...problems.map((problem) => `LIMIT ${problem}`)];
    if (lines.length) fs.writeFileSync(path.join(out, name, 'differences.txt'), lines.join('\n') + '\n');
    const memory = go.peakMemoryMiB === undefined ? '?' : go.peakMemoryMiB.toFixed(0);
    console.log(
      `${name}: ${status}${problems.length ? ', over limit' : ''} ` +
        `(js ${js.wallSeconds.toFixed(1)} s, go ${go.wallSeconds.toFixed(1)} s, go peak ${memory} MiB)`,
    );
    for (const line of lines) console.log(`  ${line}`);
    summary.push({
      name,
      status,
      overLimits: problems,
      differences: details.length,
      jsWallSeconds: js.wallSeconds,
      goWallSeconds: go.wallSeconds,
      goPeakMemoryMiB: go.peakMemoryMiB,
    });
    const report = { platform: process.platform, arch: process.arch, cpus: os.availableParallelism(), repos: summary };
    fs.writeFileSync(path.join(out, 'summary.json'), JSON.stringify(report, null, 2) + '\n');
  }

  const passed = summary.filter((repo) => repo.status === 'identical' && !repo.overLimits.length);
  console.log(`${passed.length} of ${summary.length} repositories identical and within limits. Reports: ${out}`);
  if (!summary.length || passed.length < summary.length) process.exitCode = 1;
}

/** A repository's own limits, else the defaults. */
function limitsFor({ limits }, name) {
  return { ...limits.default, ...limits.repos[name] };
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) await main();

export { compareRuns, limitsFor, overLimits, parseGnuTime, selectRepos, splitBsdTime };
