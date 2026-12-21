// Regenerates the profile that build.mjs compiles the Go engine with (profile-guided optimization,
// https://go.dev/doc/pgo): engine/cmd/loadwise-engine/default.pgo.
//
//   node scripts/go-engine/pgo-profile.mjs [--corpus <folder>] [--repos <name>,<name>] [--work <folder>] [--out <file>]
//                                          [--concurrency <scans at once>]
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
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { embedLibpgQuery, engineRoot, goCommand, repositoryRoot, run } from './common.mjs';

const defaultRepos = ['twenty', 'rallly', 'juice-shop', 'umami', 'documenso', 'cal.com', 'directus', 'NodeGoat'];
const checkers = 'perf,rel,maint,sec,a11y';
const modes = [[], ['--all-findings']];
const mainPackage = path.join(engineRoot, 'cmd', 'loadwise-engine');
const profileDirectoryVariable = 'LOADWISE_PGO_PROFILE_DIR';
const scanTimeoutMs = 30 * 60 * 1000;
const flushWaitMs = 60 * 1000;

function option(name, fallback) {
  const index = process.argv.indexOf(name);
  return index === -1 ? fallback : process.argv[index + 1];
}

// The original main becomes loadwiseMain; the added main profiles the whole process around it. A process that ends
// through os.Exit (a failed request) leaves no profile, which only drops that process's samples.
const profilingMain = `package main

import (
	"os"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
)

var pgoFinish func()

func pgoExit(code int) {
	if pgoFinish != nil {
		pgoFinish()
	}
	os.Exit(code)
}

func main() {
	directory := os.Getenv("${profileDirectoryVariable}")
	if directory == "" {
		loadwiseMain()
		return
	}
	name := filepath.Join(directory, strconv.Itoa(os.Getpid()))
	_ = os.WriteFile(name+".start", []byte(strings.Join(os.Args[1:], " ")), 0o644)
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
		_ = file.Close()
		_ = os.Rename(name+".partial", name+".pprof")
	}
	loadwiseMain()
	if pgoFinish != nil {
		pgoFinish()
	}
}
`;

function buildProfilingEngine(go, work) {
  const mainFile = path.join(mainPackage, 'main.go');
  const source = fs.readFileSync(mainFile, 'utf8');
  const renamed = source.replace(/^func main\(\) \{$/m, 'func loadwiseMain() {');
  if (renamed === source) throw new Error(`No "func main() {" line in ${mainFile}.`);
  const checkFile = path.join(mainPackage, 'check.go');
  const checkSource = fs.readFileSync(checkFile, 'utf8').replaceAll('os.Exit(', 'pgoExit(');
  const overlayDirectory = path.join(work, 'overlay');
  fs.mkdirSync(overlayDirectory, { recursive: true });
  fs.writeFileSync(path.join(overlayDirectory, 'main.go'), renamed);
  fs.writeFileSync(path.join(overlayDirectory, 'check.go'), checkSource);
  fs.writeFileSync(path.join(overlayDirectory, 'pgo_main.go'), profilingMain);
  const overlay = path.join(work, 'overlay.json');
  fs.writeFileSync(
    overlay,
    JSON.stringify({
      Replace: {
        [mainFile]: path.join(overlayDirectory, 'main.go'),
        [checkFile]: path.join(overlayDirectory, 'check.go'),
        [path.join(mainPackage, 'pgo_main.go')]: path.join(overlayDirectory, 'pgo_main.go'),
      },
    }),
  );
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
    LOADWISE_ENGINE: 'go',
    LOADWISE_ENGINE_BINARY: binary,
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
    if (Date.now() > deadline) {
      console.error(`Note: ${pending.length} engine process(es) left no profile (they exited early).`);
      return;
    }
    Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 250);
  }
}

function profileScan(cli, corpus, env, { repo, mode }) {
  const started = Date.now();
  const args = [cli, 'check', path.join(corpus, repo), '--only', checkers, '--json', ...mode];
  const scan = spawn(process.execPath, args, {
    cwd: repositoryRoot,
    env,
    stdio: ['ignore', 'ignore', 'pipe'],
    timeout: scanTimeoutMs,
    windowsHide: true,
  });
  let stderr = '';
  scan.stderr.setEncoding('utf8').on('data', (text) => (stderr = (stderr + text).slice(-2000)));
  return new Promise((resolve, reject) => {
    scan.on('error', reject);
    scan.on('close', (status) => {
      const label = `${repo} ${mode.join(' ') || '(default)'}`;
      // Exits 1 and 2 report findings; anything else is a scan that did not finish and would skew the profile.
      if (status === null || status > 2) reject(new Error(`loadwise check ${label} exited with ${status}: ${stderr}`));
      else resolve(console.error(`profiled ${label} in ${((Date.now() - started) / 1000).toFixed(0)}s`));
    });
  });
}

async function main() {
  const go = goCommand();
  if (!go) throw new Error('Go is not installed; set LOADWISE_GO to the Go command.');
  const corpus = path.resolve(option('--corpus', path.join(repositoryRoot, '..', 'loadwise-corpus')));
  const repos = option('--repos', defaultRepos.join(',')).split(',');
  const work = path.resolve(option('--work') ?? fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-pgo-')));
  const output = path.resolve(option('--out', path.join(mainPackage, 'default.pgo')));
  const concurrency = Number(option('--concurrency', '1'));
  const cli = path.join(repositoryRoot, 'dist', 'bin', 'loadwise.js');
  if (!fs.existsSync(cli)) throw new Error(`${cli} does not exist: run npm run build first.`);
  for (const repo of repos)
    if (!fs.existsSync(path.join(corpus, repo))) throw new Error(`No corpus checkout at ${path.join(corpus, repo)}.`);

  embedLibpgQuery();
  const binary = buildProfilingEngine(go, work);
  const profiles = path.join(work, 'profiles');
  fs.rmSync(profiles, { recursive: true, force: true });
  fs.mkdirSync(profiles, { recursive: true });
  const env = scanEnvironment(binary, profiles);
  const queue = repos.flatMap((repo) => modes.map((mode) => ({ repo, mode })));
  const worker = async () => {
    for (let next = queue.shift(); next; next = queue.shift()) await profileScan(cli, corpus, env, next);
  };
  await Promise.all(Array.from({ length: concurrency }, worker));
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
    maxBuffer: 1024 ** 3,
    windowsHide: true,
  });
  if (merged.status !== 0) throw new Error(`go tool pprof exited with ${merged.status}: ${merged.stderr}`);
  fs.writeFileSync(output, merged.stdout);
  console.error(`merged ${collected.length} profiles into ${path.relative(process.cwd(), output)}`);
}

await main();
