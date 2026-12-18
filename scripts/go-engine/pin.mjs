// Puts typescript-go at the pinned commit into engine/.typescript-go (gitignored), applies engine/patches and copies
// engine/_tsgo-additions into it. The engine's go.mod replaces the typescript-go module with that folder.
//
//   node scripts/go-engine/pin.mjs           fetch when needed, then apply patches and additions
//   node scripts/go-engine/pin.mjs --check   exit 1 when the folder does not match the pin (no changes made)
//
// Bumping: change `commit`, `tag` and `typescript` in engine/typescript-go.pin.json, run this script, fix what no longer
// applies or compiles, then run the parity harness. LOADWISE_TSGO_SOURCE may name a local clone to fetch from.
import fs from 'node:fs';
import path from 'node:path';
import {
  additionsDirectory,
  cloneDirectory,
  currentStamp,
  expectedStamp,
  isPinned,
  patchDirectory,
  readPin,
  run,
  stampFile,
} from './common.mjs';

// Only what the Go build reads; the test baselines and editor packages are most of the repository's bytes.
const sparsePatterns = ['/*', '!/testdata/', '!/_submodules/', '!/_extension/', '!/_packages/', '!/_tools/'];

const git = (...args) => run('git', ['-C', cloneDirectory, ...args]);

function fetchPinnedCommit(pin) {
  if (!fs.existsSync(path.join(cloneDirectory, '.git'))) {
    fs.mkdirSync(cloneDirectory, { recursive: true });
    git('init', '--quiet');
    git('remote', 'add', 'origin', process.env.LOADWISE_TSGO_SOURCE || pin.repository);
    git('config', 'core.autocrlf', 'false');
    git('config', 'core.sparseCheckout', 'true');
    fs.writeFileSync(path.join(cloneDirectory, '.git', 'info', 'sparse-checkout'), sparsePatterns.join('\n') + '\n');
  }
  git('fetch', '--quiet', '--depth', '1', '--filter=blob:none', 'origin', pin.commit);
}

function resetToPin(pin, previous) {
  // Files an earlier run added are untracked, so the checkout leaves them; a patch that creates them would then fail.
  for (const name of previous?.additions ?? []) fs.rmSync(path.join(cloneDirectory, name), { force: true });
  git('checkout', '--quiet', '--force', '--detach', pin.commit);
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

function main() {
  if (process.argv.includes('--check')) {
    if (isPinned()) return;
    console.error(
      'engine/.typescript-go does not match engine/typescript-go.pin.json. Run node scripts/go-engine/pin.mjs',
    );
    process.exit(1);
  }
  if (isPinned()) return;
  const pin = readPin();
  const previous = currentStamp();
  const stamp = expectedStamp();
  if (previous?.commit !== pin.commit) fetchPinnedCommit(pin);
  fs.rmSync(stampFile, { force: true });
  resetToPin(pin, previous);
  applyOverlay(stamp);
  fs.writeFileSync(stampFile, JSON.stringify(stamp, null, 2) + '\n');
  console.error(`typescript-go ${pin.typescript} (${pin.commit.slice(0, 12)}) is ready in engine/.typescript-go`);
}

main();
