// Names and verifies the cached engine binaries of this action.
//
//   node engine-cache.mjs digest            print the digest of everything the build reads
//   node engine-cache.mjs record <target>   write down what engine/bin/<target> was built from
//   node engine-cache.mjs verify <target>   exit 1 unless the binary there was built from this checkout
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { releaseTargets, repositoryRoot } from '../../../scripts/go-engine/common.mjs';
import { engineSourceDigest } from '../../../scripts/go-engine/release-pins.mjs';

// What decides the binary besides engine/. The action holds the Go version; the build script holds the flags. The
// PostgreSQL parser comes from node_modules, but the build accepts only the bytes engine/libpg-query.pin.json names.
export const buildFiles = [
  '.github/actions/build-scan-engine/action.yml',
  'scripts/go-engine/build.mjs',
  'scripts/go-engine/build-stamp.mjs',
  'scripts/go-engine/common.mjs',
  'scripts/go-engine/compiler-module.mjs',
  'scripts/go-engine/pin.mjs',
  'scripts/go-engine/platform-binary.mjs',
  'scripts/go-engine/release-pins.mjs',
];

export function engineBuildDigest(root = repositoryRoot) {
  const hash = createHash('sha256').update(engineSourceDigest(root));
  for (const file of buildFiles) {
    const contents = fs.readFileSync(path.join(root, file), 'utf8').replaceAll('\r\n', '\n');
    hash.update(`\0${file}\0${contents}`);
  }
  return hash.digest('hex');
}

function engineFiles(target, root) {
  if (!releaseTargets.some(({ platform, arch }) => `${platform}-${arch}` === target))
    throw new Error(`Unknown engine target ${target}.`);
  const folder = path.join(root, 'engine', 'bin', target);
  const binary = path.join(folder, target.startsWith('win32-') ? 'loadwise-engine.exe' : 'loadwise-engine');
  return { binary, record: `${folder}.json` };
}

const sha256Of = (file) => createHash('sha256').update(fs.readFileSync(file)).digest('hex');

export function recordEngine(target, root = repositoryRoot) {
  const { binary, record } = engineFiles(target, root);
  fs.writeFileSync(record, JSON.stringify({ target, build: engineBuildDigest(root), sha256: sha256Of(binary) }) + '\n');
}

/** Why the binary of `target` is not the one this checkout builds, or undefined when it is. */
export function engineProblem(target, root = repositoryRoot) {
  const { binary, record } = engineFiles(target, root);
  if (!fs.existsSync(binary) || !fs.existsSync(record)) return `no ${target} engine was restored`;
  const recorded = JSON.parse(fs.readFileSync(record, 'utf8'));
  if (recorded.target !== target) return `the restored engine is for ${recorded.target}`;
  if (recorded.build !== engineBuildDigest(root)) return 'the restored engine was built from other sources';
  if (recorded.sha256 !== sha256Of(binary)) return 'the restored engine differs from the one that was built';
  return undefined;
}

function main([command, target]) {
  if (command === 'digest') console.log(engineBuildDigest());
  else if (command === 'record') recordEngine(target);
  else if (command === 'verify') {
    const problem = engineProblem(target);
    if (!problem) return;
    console.error(problem);
    process.exitCode = 1;
  } else throw new Error('Usage: engine-cache.mjs digest | record <target> | verify <target>');
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) main(process.argv.slice(2));
