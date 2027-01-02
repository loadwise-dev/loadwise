// Regenerates the profile that build.mjs compiles the Go engine with (profile-guided optimization,
// https://go.dev/doc/pgo): engine/cmd/loadwise-engine/default.pgo.
//
//   node scripts/go-engine/pgo-profile.mjs [--corpus <folder>] [--repos <name>,<name>] [--work <folder>] [--out <file>]
//                                          [--concurrency <scans at once>]
//   node scripts/go-engine/pgo-profile.mjs --profile-rules
// The rule benchmarks include parsing one file per operation and never regenerate default.pgo.
// Pass --work to keep each run in a new folder under that directory. Failed runs keep their diagnostics too.
//
// It builds a profiling copy of the engine without PGO, runs `loadwise check` with every checker over each repo, once
// by default and once with --all-findings, and merges the CPU profiles of every engine process into one. The profiling
// copy wraps the engine's main function through `go build -overlay`, so no engine source changes. Build the CLI
// (`npm run build`) first; the corpus repos are the checkouts named in bench/corpus/manifest.json. Keep --concurrency at
// 2 or below on a 64 GB machine: an engine that runs out of memory leaves no profile (the script reports how many).
//
// Regenerate after a change that moves where the engine spends its time (a new scan stage, a rewritten hot path or a
// compiler pin bump). A stale profile only costs speed: the engine's output never depends on it.
import { spawn, spawnSync } from 'node:child_process';
import { once } from 'node:events';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { embedLibpgQuery, engineRoot, goCommand, repositoryRoot, run } from './common.mjs';

// Each must scan completely: juice-shop holds files that do not parse on purpose, so its scan exits 2.
const defaultRepos = ['twenty', 'rallly', 'outline', 'umami', 'documenso', 'cal.com', 'directus', 'NodeGoat'];
const checkers = 'perf,rel,maint,sec,a11y';
const modes = [[], ['--all-findings']];
const mainPackage = path.join(engineRoot, 'cmd', 'loadwise-engine');
const profileDirectoryVariable = 'LOADWISE_PGO_PROFILE_DIR';
const scanTimeoutMs = 30 * 60 * 1000;
const flushWaitMs = 60 * 1000;

function option(name, fallback) {
  const index = process.argv.indexOf(name);
  if (index === -1) return fallback;
  const value = process.argv[index + 1];
  if (!value?.trim() || value.startsWith('--')) throw new Error(`${name} requires a value`);
  return value;
}

// The overlay wraps main and flushes before explicit exits, including the normal findings exit.
const profilingMain = `package main

import (
	"os"
	"runtime/pprof"
	"strconv"
	"strings"
)

var pgoFinish func()

func pgoExit(exit func(int), code int) {
	if pgoFinish != nil {
		pgoFinish()
	}
	exit(code)
}

func main() {
	directory := os.Getenv("${profileDirectoryVariable}")
	if directory == "" {
		loadwiseMain()
		return
	}
	// Wait for process exit instead of letting the launcher leave on the early
	// status notice. On Windows its exit can kill us before StopCPUProfile.
	if err := os.Unsetenv(exitNoticeVariable); err != nil {
		panic(err)
	}
	// The marker stays on disk, so even a reused PID cannot claim this name again.
	marker, err := os.CreateTemp(directory, strconv.Itoa(os.Getpid())+"-*.start")
	if err != nil {
		panic(err)
	}
	name := strings.TrimSuffix(marker.Name(), ".start")
	_, _ = marker.WriteString(strings.Join(os.Args[1:], " "))
	if err := marker.Close(); err != nil {
		panic(err)
	}
	file, err := os.Create(name + ".partial")
	if err != nil {
		panic(err)
	}
	if err := pprof.StartCPUProfile(file); err != nil {
		panic(err)
	}
	pgoFinish = func() {
		pgoFinish = nil
		pprof.StopCPUProfile()
		if err := file.Close(); err != nil {
			panic(err)
		}
		if err := os.Rename(name+".partial", name+".pprof"); err != nil {
			panic(err)
		}
	}
	loadwiseMain()
	if pgoFinish != nil {
		pgoFinish()
	}
}
`;

function profilingSources(directory) {
  const sources = new Map();
  for (const name of fs.readdirSync(directory)) {
    if (!name.endsWith('.go') || name.endsWith('_test.go')) continue;
    const source = fs.readFileSync(path.join(directory, name), 'utf8');
    // Pass os.Exit itself so a command that uses os only here keeps a valid import.
    let patched = source.replaceAll(/^([ \t]*)os\.Exit\(/gm, '$1pgoExit(os.Exit, ');
    if (name === 'main.go') patched = patched.replace(/^func main\(\) \{$/m, 'func loadwiseMain() {');
    if (patched !== source) sources.set(name, patched);
  }
  if (!sources.get('main.go')?.includes('func loadwiseMain() {'))
    throw new Error(`No "func main() {" line in ${path.join(directory, 'main.go')}.`);
  sources.set('pgo_main.go', profilingMain);
  return sources;
}

function buildProfilingEngine(go, work) {
  const overlayDirectory = path.join(work, 'overlay');
  fs.mkdirSync(overlayDirectory, { recursive: true });
  const replacements = {};
  for (const [name, source] of profilingSources(mainPackage)) {
    const file = path.join(overlayDirectory, name);
    fs.writeFileSync(file, source);
    replacements[path.join(mainPackage, name)] = file;
  }
  const overlay = path.join(work, 'overlay.json');
  fs.writeFileSync(overlay, JSON.stringify({ Replace: replacements }));
  const binary = path.join(work, 'loadwise-engine-profiling' + (process.platform === 'win32' ? '.exe' : ''));
  run(
    go,
    ['build', '-pgo=off', '-trimpath', '-buildvcs=false', '-overlay', overlay, '-o', binary, './cmd/loadwise-engine'],
    {
      cwd: engineRoot,
      env: { ...process.env, CGO_ENABLED: '0', GOFLAGS: '-mod=readonly' },
    },
  );
  return binary;
}

function scanEnvironment(binary, profiles) {
  const env = { ...process.env };
  for (const key of Object.keys(env)) if (/^LOADWISE_ENGINE/i.test(key) || key === 'GOMAXPROCS') delete env[key];
  return {
    ...env,
    LOADWISE_ENGINE_BINARY: binary,
    LOADWISE_AGENT: '0',
    LOADWISE_NO_CACHE: '1',
    // One `scan` process per request: a `serve` engine still open when the CLI exits is killed before its profile is
    // written. Both run the same scan code.
    LOADWISE_INTERNAL_ENGINE_SESSION: '0',
    [profileDirectoryVariable]: profiles,
  };
}

/** An engine writes its profile as it exits, which can be after the CLI has, so wait until every started one has. */
function waitForProfiles(profiles) {
  const deadline = Date.now() + flushWaitMs;
  for (;;) {
    const names = fs.readdirSync(profiles);
    const pending = names.filter((name) => name.endsWith('.start') && !names.includes(name.replace(/start$/, 'pprof')));
    if (pending.length === 0) return;
    if (Date.now() > deadline) throw new Error(`${pending.length} engine process(es) left no profile.`);
    Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 250);
  }
}

async function profileScan(cli, corpus, env, { repo, mode }) {
  const started = Date.now();
  const args = [cli, 'check', path.join(corpus, repo), '--only', checkers, '--json', ...mode];
  const scan = spawn(process.execPath, args, {
    cwd: repositoryRoot,
    env,
    stdio: ['ignore', 'ignore', 'pipe'],
    timeout: scanTimeoutMs,
    windowsHide: true,
  });
  const label = `${repo} ${mode.join(' ') || '(default)'}`;
  await waitForScan(scan, label);
  console.error(`profiled ${label} in ${((Date.now() - started) / 1000).toFixed(0)}s`);
}

async function waitForScan(scan, label) {
  let stderr = '';
  scan.stderr.setEncoding('utf8').on('data', (text) => (stderr = (stderr + text).slice(-2000)));
  const [status] = await once(scan, 'close');
  // Exit 1 means findings. Exit 2 can mean incomplete coverage or unreadable checker output.
  if (status !== 0 && status !== 1) throw new Error(`loadwise check ${label} exited with ${status}: ${stderr}`);
}

// Generous regression ceilings for the fixed fixtures, including parse cost.
// Keep wall time slack for shared runners and check allocations independently.
const ruleBenchmarks = {
  SwallowedSubmit: { path: './internal/rules/a11y/corerules', ms: 25, bytes: 400_000, allocations: 8500 },
  UnprovenClick: { path: './internal/rules/a11y/coreautofocus', ms: 15, bytes: 300_000, allocations: 7500 },
  StrayConsole: { path: './internal/rules/maint/quality', ms: 15, bytes: 600_000, allocations: 5000 },
};
const sampleCount = 3;

export function checkRuleSamples(output) {
  const rows = [
    ...output.matchAll(/^Benchmark(\w+)File(?:-\d+)?\s+\d+\s+([\d.]+) ns\/op\s+(\d+) B\/op\s+(\d+) allocs\/op\s*$/gm),
  ];
  for (const [rule, budget] of Object.entries(ruleBenchmarks)) {
    const samples = rows.filter((row) => row[1] === rule);
    if (samples.length !== sampleCount) throw new Error(`Expected ${sampleCount} benchmark samples for ${rule}`);
    const median = (column) => samples.map((row) => Number(row[column])).sort((left, right) => left - right)[1];
    const measured = { ms: median(2) / 1e6, bytes: median(3), allocations: median(4) };
    for (const [unit, value] of Object.entries(measured)) {
      if (!Number.isFinite(value) || value > budget[unit]) {
        throw new Error(`${rule} median ${unit} per file: ${value}, budget ${budget[unit]}`);
      }
    }
  }
}

function profileRules(go) {
  const selector = `^Benchmark(${Object.keys(ruleBenchmarks).join('|')})File$`;
  const packages = Object.values(ruleBenchmarks).map((budget) => budget.path);
  const args = ['test', '-p', '1', '-run', '^$', '-bench', selector, '-benchmem', `-count=${sampleCount}`, ...packages];
  const { stdout } = run(go, args, { cwd: engineRoot, stdio: ['ignore', 'pipe', 'inherit'], encoding: 'utf8' });
  process.stdout.write(stdout);
  checkRuleSamples(stdout);
}

export async function withProfileWork(requested, generate) {
  const parent = requested === undefined ? os.tmpdir() : path.resolve(requested);
  if (requested !== undefined) fs.mkdirSync(parent, { recursive: true });
  // Isolate the binary and source overlay as well as the individual profiles on every run.
  const work = fs.mkdtempSync(path.join(parent, 'loadwise-pgo-'));
  console.error(`profiling in ${work}`);
  if (requested !== undefined) return generate(work);

  const created = fs.lstatSync(work, { bigint: true });
  // Never clean up on failure: a rejected worker can still have peers writing profiles.
  const output = await generate(work);
  try {
    const current = fs.lstatSync(work, { bigint: true });
    if (!current.isDirectory() || current.dev !== created.dev || current.ino !== created.ino) return output;
    const relative = path.relative(fs.realpathSync(work), fs.realpathSync(output));
    const outside = path.isAbsolute(relative) || relative.startsWith('..' + path.sep);
    if (outside) fs.rmSync(work, { recursive: true, maxRetries: 3 });
  } catch (error) {
    console.warn(`Profile written. Could not remove temporary files in ${work}: ${error.message}`);
  }
  return output;
}

async function main() {
  const go = goCommand();
  if (!go) throw new Error('Go is not installed; set LOADWISE_GO to the Go command.');
  if (process.argv.includes('--profile-rules')) {
    if (process.argv.length !== 3) throw new Error('--profile-rules runs separately from PGO generation');
    return profileRules(go);
  }
  const corpus = path.resolve(option('--corpus', path.join(repositoryRoot, '..', 'loadwise-corpus')));
  const repos = option('--repos', defaultRepos.join(',')).split(',');
  if (repos.some((repo) => !repo.trim())) throw new Error('--repos requires nonempty repository names');
  const requested = option('--work');
  const output = path.resolve(option('--out', path.join(mainPackage, 'default.pgo')));
  const concurrency = Number(option('--concurrency', '1'));
  if (!Number.isSafeInteger(concurrency) || concurrency < 1)
    throw new Error('--concurrency requires a positive integer');
  const cli = path.join(repositoryRoot, 'dist', 'bin', 'loadwise.js');
  if (!fs.existsSync(cli)) throw new Error(`${cli} does not exist: run npm run build first.`);
  for (const repo of repos)
    if (!fs.existsSync(path.join(corpus, repo))) throw new Error(`No corpus checkout at ${path.join(corpus, repo)}.`);

  run(process.execPath, [path.join(import.meta.dirname, 'pin.mjs')]);
  embedLibpgQuery();
  await withProfileWork(requested, (work) => generateProfile({ go, work, output, corpus, repos, concurrency, cli }));
}

export function freshProfiles(work) {
  const profiles = path.join(work, 'profiles');
  fs.mkdirSync(profiles);
  return profiles;
}

async function generateProfile({ go, work, output, corpus, repos, concurrency, cli }) {
  const binary = buildProfilingEngine(go, work);
  const profiles = freshProfiles(work);
  const env = scanEnvironment(binary, profiles);
  const queue = repos.flatMap((repo) => modes.map((mode) => ({ repo, mode })));
  const worker = async () => {
    for (let next = queue.shift(); next; next = queue.shift()) await profileScan(cli, corpus, env, next);
  };
  await Promise.all(Array.from({ length: Math.min(queue.length, concurrency) }, worker));
  waitForProfiles(profiles);
  // Sorted, so the same profiles always merge in the same order.
  const collected = fs
    .readdirSync(profiles)
    .filter((name) => name.endsWith('.pprof'))
    .sort()
    .map((name) => path.join(profiles, name));
  if (collected.length === 0) throw new Error('No engine process wrote a profile.');
  const merged = spawnSync(go, ['tool', 'pprof', '-proto', ...collected], {
    cwd: engineRoot,
    timeout: scanTimeoutMs,
    maxBuffer: 1024 ** 3,
    windowsHide: true,
  });
  if (merged.error) throw merged.error;
  if (merged.status !== 0) throw new Error(`go tool pprof exited with ${merged.status}: ${merged.stderr}`);
  fs.writeFileSync(output, merged.stdout);
  console.error(`merged ${collected.length} profiles into ${path.relative(process.cwd(), output)}`);
  return output;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) await main();

export { profilingSources, waitForProfiles, waitForScan };
