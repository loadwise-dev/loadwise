import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import { stripTypeScriptTypes } from 'node:module';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

// Node runs this file as .ts straight from an unbuilt Action checkout, where no compiled module
// exists to import, so it finds the package root itself: above scripts/ as .ts, above
// dist/scripts/ once compiled.
const source = path.resolve(import.meta.dirname, import.meta.filename.endsWith('.ts') ? '..' : '../..');
const runnerTemp = fs.realpathSync.native(process.env.RUNNER_TEMP || os.tmpdir());
const runtimePrefix = 'loadwise-runtime-';
const prebuilt = fs.existsSync(path.join(source, 'dist/bin/github-action.js'));
// Bump the format when the cached layout or the install and compile commands change shape.
const cacheFormat = 'loadwise-runtime-v2';
// actions/cache restores into and saves from this fixed staging path; scans never run from it.
const cacheDirectory = path.join(runnerTemp, 'loadwise-runtime-cache');
const cacheManifest = 'loadwise-runtime-manifest.json';
// What a cold setup produces: installed dependencies, plus the compiled output of an unbuilt checkout.
const cachedEntries = prebuilt ? ['node_modules'] : ['node_modules', 'dist'];

// The Go scan engine: the one built in this checkout, or else the published package engine/release-pins.json names.
const engineBinaryName = `loadwise-engine${process.platform === 'win32' ? '.exe' : ''}`;
const builtEngine = `engine/bin/${engineBinaryName}`;
const engineTarget = `${process.platform}-${process.arch}`;
const enginePackage = `@loadwise/engine-${engineTarget}`;
const needsEnginePackage = !process.env.LOADWISE_ENGINE_BINARY && !fs.existsSync(path.join(source, builtEngine));
const releasePinsPath = 'engine/release-pins.json';
const executableMode = 0o700;
const compiledRoots = ['bin', 'lib'];
const hashBufferBytes = 128 * 1024;

interface CacheManifest {
  key: string;
  files: Record<string, string>;
}

function runtimeEntries(): string[] {
  return [
    'package.json',
    'package-lock.json',
    'polyglot',
    'schema',
    // The report formats read rule names and wording from it.
    'engine/internal/ruledata',
    builtEngine,
    ...(prebuilt ? ['dist/bin', 'dist/lib'] : ['bin', 'lib']),
  ];
}

function cleanupRuntime(filename: string): void {
  const runtime = path.resolve(filename);
  const name = path.basename(runtime);
  if (
    path.dirname(runtime) !== runnerTemp ||
    !name.startsWith(runtimePrefix) ||
    !/^[a-z0-9]{6}$/i.test(name.slice(runtimePrefix.length))
  ) {
    throw new Error('Expected a staged runtime directory in RUNNER_TEMP.');
  }
  // SARIF is written to a different directory and remains available to the upload step.
  fs.rmSync(runtime, { recursive: true, force: true, maxRetries: 3, retryDelay: 100 });
}

function stageRuntime(): string {
  const runtime = fs.mkdtempSync(path.join(runnerTemp, runtimePrefix));
  try {
    for (const entry of runtimeEntries()) {
      const origin = path.join(source, entry);
      if (!fs.existsSync(origin)) continue;
      const destination = path.join(runtime, entry);
      fs.mkdirSync(path.dirname(destination), { recursive: true });
      fs.cpSync(origin, destination, { recursive: true, filter: (filename) => !filename.endsWith('.map') });
    }
  } catch (error) {
    try {
      cleanupRuntime(runtime);
    } catch {
      console.warn('Could not clean the partially staged Loadwise runtime.');
    }
    throw error;
  }
  return runtime;
}

function readJson(filename: string) {
  return JSON.parse(fs.readFileSync(filename, 'utf8'));
}

// Writes the release's binary hash into the staged manifest, which is what the engine lookup verifies against, and
// returns the package to fetch. Returns nothing when a built binary or LOADWISE_ENGINE_BINARY is used instead.
async function pinEnginePackage(runtime: string): Promise<string | undefined> {
  if (!needsEnginePackage) return undefined;
  const releasePins = await import(pathToFileURL(path.join(source, 'scripts/go-engine/release-pins.mjs')).href);
  const manifestFile = path.join(runtime, 'package.json');
  const manifest = readJson(manifestFile);
  const problem: string | undefined = releasePins.releasePinsProblem(manifest.version, {}, source);
  if (problem)
    throw new Error(
      `No scan engine is published for this commit of the Loadwise Action: ${problem}. Use a release tag, such as loadwise-dev/loadwise@v${manifest.version}, or the commit that tag names.`,
    );
  const { sha256 } = releasePins.readReleasePins(source);
  if (!sha256[engineTarget]) throw new Error(`Loadwise has no scan engine for ${engineTarget} runners.`);
  fs.writeFileSync(manifestFile, JSON.stringify({ ...manifest, loadwiseEngine: { sha256 } }, null, 2));
  return `${enginePackage}@${manifest.version}`;
}

// Unpacks the tarball `npm pack` left in the runtime, and keeps the binary only if it is the pinned one.
async function installEngine(runtime: string): Promise<void> {
  const programs = await import(pathToFileURL(path.join(source, '.github/scripts/find-program.mjs')).href);
  const { version, loadwiseEngine } = readJson(path.join(runtime, 'package.json'));
  const tarball = path.join(runtime, `loadwise-engine-${engineTarget}-${version}.tgz`);
  const destination = path.join(runtime, 'node_modules', enginePackage);
  fs.mkdirSync(destination, { recursive: true });
  // Only the two files the lookup reads. The path is relative because GNU tar reads `C:` as a remote host.
  const extractTimeoutMs = 5 * 60_000;
  execFileSync(
    programs.requireProgram('tar'),
    [
      '-xzf',
      path.relative(destination, tarball),
      '--strip-components=1',
      'package/package.json',
      `package/bin/${engineBinaryName}`,
    ],
    { cwd: destination, stdio: 'inherit', timeout: extractTimeoutMs },
  );
  const binary = path.join(destination, 'bin', engineBinaryName);
  const actual = fileDigest(binary);
  const pinned = loadwiseEngine.sha256[engineTarget];
  if (actual !== pinned) {
    fs.rmSync(destination, { recursive: true, force: true });
    throw new Error(
      `${enginePackage}@${version} from the npm registry holds a binary with SHA-256 ${actual}, and this Action pins ${pinned}.`,
    );
  }
  fs.chmodSync(binary, executableMode);
  fs.rmSync(tarball);
}

// An unbuilt checkout has no compiler to install: Node removes the types itself, which needs erasable syntax only.
function compileRuntime(runtime: string): void {
  const outputDirectories = new Set<string>();
  for (const root of compiledRoots) {
    const entries = fs.readdirSync(path.join(runtime, root), { recursive: true, withFileTypes: true });
    for (const entry of entries) {
      const relative = path.relative(runtime, path.join(entry.parentPath, entry.name));
      if (!entry.isFile() || !/(?<!\.d)\.c?ts$/.test(relative)) continue;
      const output = path.join(runtime, 'dist', relative.replace(/ts$/, 'js'));
      const directory = path.dirname(output);
      if (!outputDirectories.has(directory)) {
        fs.mkdirSync(directory, { recursive: true });
        outputDirectories.add(directory);
      }
      try {
        fs.writeFileSync(output, stripTypeScriptTypes(fs.readFileSync(path.join(runtime, relative), 'utf8')));
      } catch (error) {
        throw new Error(`Cannot compile ${relative}: ${error instanceof Error ? error.message : String(error)}`);
      }
    }
  }
}

// The engine and optional native dependencies can each be tens of megabytes.
function fileDigest(filename: string, buffer: Buffer = Buffer.allocUnsafe(hashBufferBytes)): string {
  const hash = createHash('sha256');
  const descriptor = fs.openSync(filename, 'r');
  try {
    for (;;) {
      const bytesRead = fs.readSync(descriptor, buffer);
      if (!bytesRead) return hash.digest('hex');
      hash.update(buffer.subarray(0, bytesRead));
    }
  } finally {
    fs.closeSync(descriptor);
  }
}

// Maps each file below the entries to its SHA-256, and each symlink to its target, by relative path.
function fingerprint(root: string, entries: readonly string[], skipMaps = false): Record<string, string> {
  const files: Record<string, string> = {};
  const buffer = Buffer.allocUnsafe(hashBufferBytes);
  const visit = (relative: string) => {
    const filename = path.join(root, relative);
    const stats = fs.lstatSync(filename, { throwIfNoEntry: false });
    if (!stats) return;
    const key = relative.split(path.sep).join('/');
    if (stats.isSymbolicLink()) files[key] = `symlink:${fs.readlinkSync(filename)}`;
    else if (stats.isDirectory()) for (const child of fs.readdirSync(filename)) visit(path.join(relative, child));
    else if (!skipMaps || !key.endsWith('.map')) {
      files[key] = fileDigest(filename, buffer);
    }
  };
  for (const entry of entries) visit(entry);
  return Object.fromEntries(
    Object.entries(files).sort(([left], [right]) => (left < right ? -1 : left > right ? 1 : 0)),
  );
}

// The key covers the Action's own runtime content and lock file, the commands in action.yml, the
// runner OS and architecture, and the Node version, so any change to them misses the cache.
function cacheKey(): string {
  const content = createHash('sha256')
    .update(cacheFormat)
    .update(needsEnginePackage ? enginePackage : 'no-engine-package')
    .update(fs.readFileSync(import.meta.filename));
  const keyedEntries = ['action.yml', releasePinsPath, ...runtimeEntries()];
  for (const [file, digest] of Object.entries(fingerprint(source, keyedEntries, true))) {
    content.update(`${file}\0${digest}\n`);
  }
  const platform = process.env.RUNNER_OS || process.platform;
  const arch = process.env.RUNNER_ARCH || process.arch;
  return `${cacheFormat}-${platform}-${arch}-node${process.versions.node}-${content.digest('hex')}`.toLowerCase();
}

// A pull request whose head lives in another repository can run Action code its author controls,
// so it never writes the cache. actions/cache already scopes such a save to the pull request ref,
// out of reach of base-branch runs; skipping it also keeps fork runs off the repository's cache quota.
function maySaveCache(): boolean {
  if (!process.env.GITHUB_EVENT_NAME?.startsWith('pull_request')) return true;
  return process.env.LOADWISE_PR_HEAD_REPOSITORY === process.env.GITHUB_REPOSITORY;
}

function cleanupCache(): void {
  fs.rmSync(cacheDirectory, { recursive: true, force: true, maxRetries: 3, retryDelay: 100 });
}

// Clears a stale staging directory a persistent runner may still hold, then prints step outputs.
function prepareCache(): void {
  const key = cacheKey();
  if (/[\r\n]/.test(key) || /[\r\n]/.test(cacheDirectory))
    throw new Error('Runtime cache outputs must be single-line values.');
  cleanupCache();
  console.log(`key=${key}`);
  console.log(`directory=${cacheDirectory}`);
  console.log(`save=${maySaveCache()}`);
}

function readManifest(): CacheManifest | undefined {
  try {
    const manifest: CacheManifest = JSON.parse(fs.readFileSync(path.join(cacheDirectory, cacheManifest), 'utf8'));
    if (
      typeof manifest?.key !== 'string' ||
      !manifest.files ||
      typeof manifest.files !== 'object' ||
      Array.isArray(manifest.files) ||
      !Object.keys(manifest.files).length
    )
      return;
    return manifest;
  } catch {
    return undefined;
  }
}

function sameFiles(actual: Record<string, string>, expected: Record<string, string>): boolean {
  const actualEntries = Object.entries(actual);
  return (
    actualEntries.length === Object.keys(expected).length &&
    actualEntries.every(([file, digest]) => Object.hasOwn(expected, file) && expected[file] === digest)
  );
}

// Moves a restored cache into the staged runtime only when its manifest has the expected key and
// every cached file matches it; anything else leaves the runtime to a cold build. The manifest
// catches incomplete or mismatched restores; the trust boundary itself is the actions/cache scope.
function restoreCache(runtime: string, key: string): boolean {
  const manifest = readManifest();
  if (!manifest) {
    console.log('No cached Loadwise runtime was restored.');
    return false;
  }
  if (
    manifest.key !== key ||
    !cachedEntries.every((entry) =>
      fs.lstatSync(path.join(cacheDirectory, entry), { throwIfNoEntry: false })?.isDirectory(),
    ) ||
    !sameFiles(fingerprint(cacheDirectory, cachedEntries), manifest.files)
  ) {
    console.log('::warning::The cached Loadwise runtime did not match its manifest; building it again.');
    return false;
  }
  const restored: string[] = [];
  try {
    for (const entry of cachedEntries) {
      const destination = path.join(runtime, entry);
      if (fs.lstatSync(destination, { throwIfNoEntry: false })) throw new Error('Runtime entry already exists.');
      fs.renameSync(path.join(cacheDirectory, entry), destination);
      restored.push(entry);
    }
  } catch {
    // A cold build must not inherit part of a failed restore.
    for (const entry of restored) {
      const destination = path.join(runtime, entry);
      try {
        fs.renameSync(destination, path.join(cacheDirectory, entry));
      } catch {
        // Only discard entries moved by this restore. A failed cleanup must stop cold setup.
        fs.rmSync(destination, { recursive: true, force: true, maxRetries: 3, retryDelay: 100 });
      }
    }
    console.log('::warning::Could not restore the cached Loadwise runtime; building it again.');
    return false;
  }
  return true;
}

function storeCache(runtime: string, key: string): void {
  cleanupCache();
  fs.mkdirSync(cacheDirectory);
  for (const entry of cachedEntries) {
    const origin = path.join(runtime, entry);
    if (!fs.existsSync(origin)) continue;
    fs.cpSync(origin, path.join(cacheDirectory, entry), { recursive: true, verbatimSymlinks: true });
  }
  const manifest: CacheManifest = { key, files: fingerprint(cacheDirectory, cachedEntries) };
  fs.writeFileSync(path.join(cacheDirectory, cacheManifest), JSON.stringify(manifest));
}

const [mode, runtimeArgument = '', keyArgument = ''] = process.argv.slice(2);
if (mode === '--cleanup') cleanupRuntime(runtimeArgument);
else if (mode === '--prepare-cache') prepareCache();
else if (mode === '--engine-package') console.log((await pinEnginePackage(runtimeArgument)) ?? '');
else if (mode === '--install-engine') await installEngine(runtimeArgument);
else if (mode === '--compile') compileRuntime(runtimeArgument);
else if (mode === '--restore-cache') {
  try {
    process.exitCode = restoreCache(runtimeArgument, keyArgument) ? 0 : 1;
  } catch (error) {
    console.error(error);
    process.exitCode = 2;
  }
} else if (mode === '--store-cache') storeCache(runtimeArgument, keyArgument);
else if (mode === '--cleanup-cache') cleanupCache();
else console.log(stageRuntime());
