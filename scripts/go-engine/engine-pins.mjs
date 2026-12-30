// Puts the Go engine pins into the loadwise package.json before a release packs it, and checks what the release is
// about to publish.
//
//   node scripts/go-engine/engine-pins.mjs --inject <engine-pins.json> [--package <package.json>]
//   node scripts/go-engine/engine-pins.mjs --check <loadwise-x.y.z.tgz> <folder>
//
// --inject adds the six `@loadwise/engine-<platform>-<arch>` packages as optionalDependencies at loadwise's own exact
// version, and the `loadwiseEngine.sha256` pins that lib/shared/system/engine-binary.ts checks an installed binary
// against. package-platforms.mjs writes engine-pins.json. The repository's package.json never lists the packages: their
// version does not exist until the release publishes it, so `npm ci` could not resolve them.
// --check reads the packed loadwise tarball and <folder>, which holds engine-pins.json and the six packed child
// packages as go-engine.yml uploads them. It fails unless the tarball names all six at its own exact version with those
// pins, and each child is the named package at that version, without npm scripts, holding the pinned binary, executable.
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { isDeepStrictEqual } from 'node:util';
import zlib from 'node:zlib';
import { releaseTargets, repositoryRoot } from './common.mjs';
import { enginePackageName, engineBinaryRelativePath, scope } from './platform-binary.mjs';

const sha256Pattern = /^[0-9a-f]{64}$/;
const tarBlockSize = 512;
const executableBits = 0o111;
const manifestEntry = 'package/package.json';

function readJson(file) {
  return JSON.parse(fs.readFileSync(file, 'utf8'));
}

/** The pins of exactly the six release targets at `version`. Throws when one is missing, extra or malformed. */
function completePins(pins, version) {
  const optionalDependencies = {};
  const sha256 = {};
  for (const { platform, arch } of releaseTargets) {
    const name = enginePackageName(platform, arch);
    const key = `${platform}-${arch}`;
    const pinnedVersion = pins?.optionalDependencies?.[name];
    if (pinnedVersion !== version)
      throw new Error(`The pins name ${name} at ${pinnedVersion}, and loadwise ${version} needs exactly ${version}.`);
    const hash = pins.loadwiseEngine?.sha256?.[key];
    if (typeof hash !== 'string' || !sha256Pattern.test(hash)) throw new Error(`The pins have no SHA-256 for ${key}.`);
    optionalDependencies[name] = version;
    sha256[key] = hash;
  }
  const complete = { optionalDependencies, loadwiseEngine: { sha256 } };
  if (!isDeepStrictEqual(pins, complete))
    throw new Error(`The pins hold more than the six release targets: ${JSON.stringify(pins)}`);
  return complete;
}

/** `manifest` with the six engine packages as exact optional dependencies, and their binary hashes. */
function injectPins(manifest, pins) {
  const { optionalDependencies, loadwiseEngine } = completePins(pins, manifest.version);
  return {
    ...manifest,
    optionalDependencies: { ...manifest.optionalDependencies, ...optionalDependencies },
    loadwiseEngine,
  };
}

/** Throws unless a loadwise manifest lists exactly the six engine packages of `pins`, at its own version. */
function checkManifest(manifest, pins) {
  const { optionalDependencies, loadwiseEngine } = completePins(pins, manifest.version);
  const listed = Object.fromEntries(
    Object.entries(manifest.optionalDependencies ?? {}).filter(([name]) => name.startsWith(`${scope}/`)),
  );
  if (!isDeepStrictEqual(listed, optionalDependencies))
    throw new Error(
      `loadwise ${manifest.version} lists the engine packages ${JSON.stringify(listed)}, expected ${JSON.stringify(optionalDependencies)}.`,
    );
  if (!isDeepStrictEqual(manifest.loadwiseEngine, loadwiseEngine))
    throw new Error(
      `loadwise ${manifest.version} pins ${JSON.stringify(manifest.loadwiseEngine)}, expected ${JSON.stringify(loadwiseEngine)}.`,
    );
}

/** The regular files of an npm tarball by path, each with its contents and the mode it is extracted with. */
function tarFiles(tarball) {
  const archive = zlib.gunzipSync(fs.readFileSync(tarball));
  const files = new Map();
  let offset = 0;
  while (offset + tarBlockSize <= archive.length) {
    const header = archive.subarray(offset, offset + tarBlockSize);
    if (header.every((byte) => byte === 0)) break;
    const field = (start, length) => header.toString('utf8', start, start + length).split('\0', 1)[0];
    const size = Number.parseInt(field(124, 12), 8);
    if (Number.isNaN(size)) throw new Error(`${tarball} has an entry without a size at byte ${offset}.`);
    const name = [field(345, 155), field(0, 100)].filter(Boolean).join('/');
    const type = field(156, 1);
    const start = offset + tarBlockSize;
    if (type === '0' || type === '')
      files.set(name, { mode: Number.parseInt(field(100, 8), 8), contents: archive.subarray(start, start + size) });
    offset = start + Math.ceil(size / tarBlockSize) * tarBlockSize;
  }
  return files;
}

function packedManifest(tarball) {
  const manifest = tarFiles(tarball).get(manifestEntry);
  if (!manifest) throw new Error(`${tarball} has no ${manifestEntry}.`);
  return JSON.parse(manifest.contents.toString('utf8'));
}

/** The file `npm pack` writes for a package: `@loadwise/engine-linux-x64` 1.2.3 is loadwise-engine-linux-x64-1.2.3.tgz. */
function tarballName(name, version) {
  return `${name.replace('@', '').replace('/', '-')}-${version}.tgz`;
}

/** Throws unless the packed child is the package `target` needs at `version`, with the pinned binary. */
function checkChild(tarball, { platform, arch }, version, pinned) {
  const name = enginePackageName(platform, arch);
  const files = tarFiles(tarball);
  const manifest = JSON.parse(files.get(manifestEntry)?.contents.toString('utf8') ?? '{}');
  if (manifest.name !== name || manifest.version !== version)
    throw new Error(`${tarball} is ${manifest.name}@${manifest.version}, expected ${name}@${version}.`);
  if (manifest.scripts) throw new Error(`${name} carries npm scripts, which would run on every install.`);
  if (!isDeepStrictEqual(manifest.os, [platform]) || !isDeepStrictEqual(manifest.cpu, [arch]))
    throw new Error(`${name} must install only on ${platform} ${arch}.`);
  for (const filename of ['LICENSE', 'THIRD-PARTY-NOTICES.txt']) {
    if (!files.get(`package/${filename}`)?.contents.toString('utf8').trim())
      throw new Error(`${name} has a missing or empty ${filename}.`);
  }
  const binary = files.get(`package/${engineBinaryRelativePath(platform)}`);
  if (!binary) throw new Error(`${name} has no ${engineBinaryRelativePath(platform)}.`);
  const actual = createHash('sha256').update(binary.contents).digest('hex');
  if (actual !== pinned) throw new Error(`${name} holds a binary with SHA-256 ${actual}, and loadwise pins ${pinned}.`);
  if (platform !== 'win32' && (binary.mode & executableBits) !== executableBits)
    throw new Error(
      `${name}'s binary has mode ${binary.mode.toString(8)} and would not start. Pack it on Linux or macOS.`,
    );
}

/** Checks the packed loadwise against the pins and the six packed children in `folder`. Returns the version. */
function checkRelease(tarball, folder) {
  const pins = readJson(path.join(folder, 'engine-pins.json'));
  const manifest = packedManifest(tarball);
  checkManifest(manifest, pins);
  for (const target of releaseTargets) {
    const name = enginePackageName(target.platform, target.arch);
    const pinned = pins.loadwiseEngine.sha256[`${target.platform}-${target.arch}`];
    checkChild(path.join(folder, tarballName(name, manifest.version)), target, manifest.version, pinned);
  }
  return manifest.version;
}

function main(argv) {
  const [mode, first, second] = argv;
  if (mode === '--inject' && first) {
    const packageOption = argv.indexOf('--package');
    const packageFile = packageOption === -1 ? path.join(repositoryRoot, 'package.json') : argv[packageOption + 1];
    const manifest = injectPins(readJson(packageFile), readJson(first));
    fs.writeFileSync(packageFile, JSON.stringify(manifest, null, 2) + '\n');
    console.error(`pinned the ${releaseTargets.length} engine packages at ${manifest.version} in ${packageFile}`);
  } else if (mode === '--check' && first && second) {
    const version = checkRelease(first, second);
    console.error(`loadwise ${version} names and pins the ${releaseTargets.length} engine packages in ${second}`);
  } else {
    throw new Error(
      'Usage: engine-pins.mjs --inject <engine-pins.json> [--package <package.json>] | --check <loadwise.tgz> <folder>',
    );
  }
}

export { checkChild, checkManifest, checkRelease, injectPins, packedManifest, tarballName };

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    main(process.argv.slice(2));
  } catch (error) {
    console.error(`Error: ${error instanceof Error ? error.message : String(error)}`);
    process.exitCode = 1;
  }
}
