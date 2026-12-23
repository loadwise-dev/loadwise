// engine/release-pins.json is committed before a release tag. It names the version and binary SHA-256s of the engine
// published for this commit's engine sources. The GitHub Action fetches that package and accepts only those bytes, and a
// tagged build of the engine or the editor package fails when what it built differs.
//
//   node scripts/go-engine/release-pins.mjs <engine-pins.json>
//
// <engine-pins.json> is the one package-platforms.mjs wrote, normally taken from the `go-engine-npm-packages` artifact of
// a go-engine workflow run for this commit, whose Go version the release also uses.
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { releaseTargets, repositoryRoot } from './common.mjs';
import { enginePackageName } from './platform-binary.mjs';

const releasePinsPath = 'engine/release-pins.json';
// Generated outputs and development tools do not contribute sources to the released engine.
const unusedDirectories = new Set([
  '.typescript-go',
  '.tsgo',
  'bin',
  'cmd/yaml-dump',
  'internal/lintcheck',
  'internal/pgquery/parity',
]);
const unusedByBuild = (relative) =>
  relative === 'release-pins.json' ||
  relative === 'README.md' ||
  relative.endsWith('_test.go') ||
  relative.endsWith('.wasm') ||
  relative.split('/').includes('testdata');

function sourceFiles(directory, relative = '') {
  return fs.readdirSync(path.join(directory, relative), { withFileTypes: true }).flatMap((entry) => {
    const child = relative ? `${relative}/${entry.name}` : entry.name;
    if (entry.isDirectory()) return unusedDirectories.has(child) ? [] : sourceFiles(directory, child);
    return unusedByBuild(child) ? [] : [child];
  });
}

/** A digest of the files under engine/ that decide what the engine does. Normalize line endings only in text. */
function engineSourceDigest(root = repositoryRoot) {
  const engine = path.join(root, 'engine');
  const hash = createHash('sha256');
  for (const file of sourceFiles(engine).sort()) {
    const bytes = fs.readFileSync(path.join(engine, file));
    const contents = file.endsWith('.pgo') ? bytes : bytes.toString('latin1').replaceAll('\r\n', '\n');
    hash.update(`${file}\0${contents.length}\0`).update(contents, 'latin1');
  }
  return hash.digest('hex');
}

function readReleasePins(root = repositoryRoot) {
  const file = path.join(root, releasePinsPath);
  return fs.existsSync(file) ? JSON.parse(fs.readFileSync(file, 'utf8')) : undefined;
}

/**
 * Why the committed pins do not describe the engine of `version` built from this checkout, or undefined when they do.
 * `built` maps `<platform>-<arch>` to the SHA-256 of a binary just built.
 */
function releasePinsProblem(version, built = {}, root = repositoryRoot) {
  const pins = readReleasePins(root);
  if (!pins) return `${releasePinsPath} is missing`;
  if (pins.version !== version)
    return `${releasePinsPath} pins version ${pins.version}, and this checkout is ${version}`;
  if (pins.source !== engineSourceDigest(root)) return `engine/ changed after ${releasePinsPath} was written`;
  for (const [target, sha256] of Object.entries(built)) {
    if (pins.sha256?.[target] !== sha256)
      return `the ${target} binary built here has SHA-256 ${sha256}, and ${releasePinsPath} pins ${pins.sha256?.[target]}`;
  }
  return undefined;
}

function writeReleasePins(enginePinsFile, root = repositoryRoot) {
  const { version } = JSON.parse(fs.readFileSync(path.join(root, 'package.json'), 'utf8'));
  const enginePins = JSON.parse(fs.readFileSync(enginePinsFile, 'utf8'));
  const sha256 = {};
  for (const { platform, arch } of releaseTargets) {
    const name = enginePackageName(platform, arch);
    const key = `${platform}-${arch}`;
    const hash = enginePins.loadwiseEngine?.sha256?.[key];
    if (enginePins.optionalDependencies?.[name] !== version || !hash)
      throw new Error(`${enginePinsFile} does not pin ${name} at ${version}, the version in package.json.`);
    sha256[key] = hash;
  }
  const pins = { version, source: engineSourceDigest(root), sha256 };
  fs.writeFileSync(path.join(root, releasePinsPath), JSON.stringify(pins, null, 2) + '\n');
}

export { engineSourceDigest, readReleasePins, releasePinsPath, releasePinsProblem, writeReleasePins };

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const [enginePinsFile] = process.argv.slice(2);
  if (!enginePinsFile) throw new Error('Usage: release-pins.mjs <engine-pins.json>');
  writeReleasePins(enginePinsFile);
  console.error(`wrote ${releasePinsPath}`);
}
