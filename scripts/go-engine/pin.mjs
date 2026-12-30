// Puts typescript-go at the pinned commit into engine/.typescript-go (gitignored), applies engine/patches and copies
// engine/_tsgo-additions into it. A separate generated module keeps the upstream checkout intact.
//
//   node scripts/go-engine/pin.mjs           fetch when needed, then apply patches and additions
//   node scripts/go-engine/pin.mjs --check   exit 1 when the folder does not match the pin (no changes made)
//
// Bumping: update the pin and overlays, verify the resulting compilerSha256 with a fresh checkout, then run parity.
// LOADWISE_TSGO_SOURCE may name a local clone to fetch from.
import fs from 'node:fs';
import path from 'node:path';
import {
  additionsDirectory,
  cloneDirectory,
  currentStamp,
  engineRoot,
  expectedStamp,
  isPinned,
  localCommandTimeoutMs,
  patchDirectory,
  readPin,
  run,
  stampFile,
} from './common.mjs';
import { prepareCompilerModule } from './compiler-module.mjs';

// Only what the Go build reads; the test baselines and editor packages are most of the repository's bytes.
const sparsePatterns = ['/*', '!/testdata/', '!/_submodules/', '!/_extension/', '!/_packages/', '!/_tools/'];

// Never fall back to the parent repository if the compiler checkout is incomplete.
const git = (...args) => {
  // A filtered clone can still fetch blobs during checkout.
  const options = ['fetch', 'checkout'].includes(args[0]) ? {} : { timeout: localCommandTimeoutMs };
  run('git', ['-C', cloneDirectory, '--git-dir=.git', ...args], options);
};

export function fetchPinnedCommit(directory, runGit, pin, source) {
  const metadata = path.join(directory, '.git');
  const existing = fs.lstatSync(metadata, { throwIfNoEntry: false });
  if (!existing) {
    fs.mkdirSync(directory, { recursive: true });
    if (fs.readdirSync(directory).length) throw new Error('Expected an empty directory for the compiler checkout.');
    runGit('init', '--quiet');
  } else if (!existing.isDirectory()) {
    throw new Error('Expected a standalone compiler checkout.');
  }
  runGit('config', '--replace-all', 'remote.origin.url', pin.repository);
  runGit('config', 'core.autocrlf', 'false');
  runGit('config', 'core.sparseCheckout', 'true');
  runGit('config', 'core.sparseCheckoutCone', 'false');
  const info = path.join(metadata, 'info');
  fs.mkdirSync(info, { recursive: true });
  fs.writeFileSync(path.join(info, 'sparse-checkout'), sparsePatterns.join('\n') + '\n');
  // A local mirror is for this fetch only. Get the blobs now so checkout
  // doesn't have to look up missing objects through the canonical remote.
  const options = source ? ['--no-write-fetch-head', '--', source] : ['--filter=blob:none', 'origin'];
  runGit('fetch', '--quiet', '--depth', '1', ...options, pin.commit);
}

function resetToPin(pin) {
  git('checkout', '--quiet', '--force', '--detach', pin.commit);
  // Files an earlier run added are untracked, so the checkout leaves them and the overlay would refuse to overwrite
  // them. The stamp cannot list them: a run that stopped halfway has already removed it.
  git('clean', '--quiet', '--force', '-d', '-x');
}

function applyOverlay(stamp) {
  for (const name of stamp.patches) git('apply', '--whitespace=nowarn', path.join(patchDirectory, name));
  for (const name of stamp.additions) {
    const target = path.join(cloneDirectory, name);
    if (fs.existsSync(target)) throw new Error(`engine/_tsgo-additions/${name} would overwrite an upstream file.`);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.copyFileSync(path.join(additionsDirectory, name), target);
  }
}

function updateCheckout() {
  const pin = readPin();
  const previous = currentStamp();
  const stamp = expectedStamp();
  if (previous?.commit !== pin.commit) fetchPinnedCommit(cloneDirectory, git, pin, process.env.LOADWISE_TSGO_SOURCE);
  fs.rmSync(stampFile, { force: true });
  resetToPin(pin);
  applyOverlay(stamp);
  fs.writeFileSync(stampFile, JSON.stringify(stamp, null, 2) + '\n');
  console.error(`typescript-go ${pin.typescript} (${pin.commit.slice(0, 12)}) is ready in engine/.typescript-go`);
}

function main() {
  const target = path.join(engineRoot, '.tsgo');
  const { compilerSha256 } = readPin();
  if (process.argv.includes('--check')) {
    if (isPinned() && prepareCompilerModule(cloneDirectory, target, compilerSha256, true)) return;
    console.error('The compiler checkout or private module is stale. Run node scripts/go-engine/pin.mjs');
    process.exitCode = 1;
    return;
  }
  if (!isPinned()) updateCheckout();
  prepareCompilerModule(cloneDirectory, target, compilerSha256);
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename) main();
