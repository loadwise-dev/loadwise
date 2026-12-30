import { access, constants, readFile, realpath, stat } from 'node:fs/promises';
import { createRequire } from 'node:module';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import semver from 'semver';

// Prefer the project's checkers when they speak the report format used by this server. Every minor line from
// 0.6 up to the bundled server's own is compatible, so the range follows the bundled version instead of a list.
const oldestCompatible = '0.6.0';
const compatiblePrerelease = '0.9.0-rc.1';

async function readManifest(location) {
  const contents = await readFile(fileURLToPath(new URL(location, import.meta.url)), 'utf8').catch(() => undefined);
  if (contents === undefined) return;
  try {
    return JSON.parse(contents);
  } catch {
    return;
  }
}

// A missing or unparsable manifest has no version, so the caller falls through to the next candidate.
export async function readVersion(location) {
  const version = (await readManifest(location))?.version;
  return typeof version === 'string' ? version : undefined;
}

// The packaged extension keeps the server beside this file; a source checkout keeps it one level up.
async function bundledServer() {
  for (const location of ['./server/package.json', '../package.json']) {
    const manifest = await readManifest(location);
    if (!semver.valid(manifest?.version)) continue;
    const nodeRange = manifest.engines?.node;
    return { version: manifest.version, nodeRange: typeof nodeRange === 'string' ? nodeRange : undefined };
  }
}

function compatibleRange(bundledVersion) {
  const { major, minor } = semver.parse(bundledVersion);
  return `>=${oldestCompatible} <${major}.${minor + 1}.0`;
}

function versionIncompatibility(version, bundledVersion) {
  const range = compatibleRange(bundledVersion);
  // A range never matches a prerelease, so a release candidate project is compared with its own server by name.
  if (version === bundledVersion || version === compatiblePrerelease || semver.satisfies(version, range)) return;
  return semver.gt(version, bundledVersion)
    ? `version ${version} is newer than the bundled server ${bundledVersion}`
    : `version ${version} is older than ${oldestCompatible} or a prerelease`;
}

// The project CLI runs on this editor's Node, and so does the bundled server, whatever its own engines
// field says. Only a requirement stricter than the bundled server's makes the project CLI the worse choice.
function runtimeIncompatibility(required, bundledRequired) {
  if (typeof required !== 'string' || semver.satisfies(process.versions.node, required)) return;
  if (semver.validRange(required) && semver.validRange(bundledRequired) && semver.subset(bundledRequired, required))
    return;
  return `it needs Node ${required} but this editor runs ${process.versions.node}`;
}

function incompatibility(manifest, bundledVersion, bundledNodeRange) {
  const cli = manifest?.bin?.loadwise;
  if (manifest?.name !== 'loadwise' || typeof cli !== 'string' || !semver.valid(manifest.version))
    return 'it is not a Loadwise package with a loadwise executable';
  const versionProblem = versionIncompatibility(manifest.version, bundledVersion);
  if (versionProblem) return versionProblem;
  const runtimeProblem = runtimeIncompatibility(manifest.engines?.node, bundledNodeRange);
  if (runtimeProblem) return runtimeProblem;
  if (path.isAbsolute(cli)) return 'its executable path is absolute';
}

async function executable(file) {
  try {
    if (!(await stat(file)).isFile()) return false;
    await access(file, constants.X_OK);
    return true;
  } catch {
    return false;
  }
}

// A checkout has the engine build script but no release pins. Older JavaScript CLIs need neither.
async function missingEngine(packageRoot, manifest) {
  if (process.env.LOADWISE_ENGINE_BINARY !== undefined) return false;
  const pins = manifest.loadwiseEngine?.sha256 ?? {};
  if (!manifest.scripts?.['build:engine'] && !Object.keys(pins).length) return false;
  const file = process.platform === 'win32' ? 'loadwise-engine.exe' : 'loadwise-engine';
  if (await executable(path.join(packageRoot, 'engine', 'bin', file))) return false;
  const target = `${process.platform}-${process.arch}`;
  if (!pins[target]) return true;
  const name = '@loadwise/engine-' + target;
  try {
    const installed = createRequire(path.join(packageRoot, 'package.json')).resolve(name + '/package.json');
    const engine = JSON.parse(await readFile(installed, 'utf8'));
    if (engine.name !== name || engine.version !== manifest.version) return true;
    return !(await executable(path.join(path.dirname(installed), 'bin', file)));
  } catch {
    return true;
  }
}

async function checkerIn(directory, manifest, bundled, log) {
  const reason = incompatibility(manifest, bundled.version, bundled.nodeRange);
  if (reason) return void log(`Ignoring the project CLI in ${directory}: ${reason}.`);
  const packageRoot = await realpath(directory);
  const script = await realpath(path.resolve(packageRoot, manifest.bin.loadwise));
  const relative = path.relative(packageRoot, script);
  if (relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative))
    return void log(`Ignoring the project CLI in ${directory}: its executable is outside the package.`);
  if (!(await stat(script)).isFile()) return;
  if (await missingEngine(packageRoot, manifest))
    return void log(`Ignoring the project CLI in ${directory}: its platform engine is missing or incompatible.`);
  return script;
}

async function enclosingRepository(folder) {
  for (let directory = folder; ; directory = path.dirname(directory)) {
    try {
      const marker = await stat(path.join(directory, '.git'));
      return marker.isDirectory() || marker.isFile() ? directory : folder;
    } catch (error) {
      if (error.code !== 'ENOENT') return folder;
    }
    if (path.dirname(directory) === directory) return;
  }
}

async function workspaceMember(root, folder) {
  const bundled = new URL('./server/', import.meta.url);
  const packaged = await stat(bundled).catch((error) => {
    if (error.code !== 'ENOENT') throw error;
  });
  const server = packaged ? bundled : new URL('../', import.meta.url);
  const { isWorkspaceMember } = await import(new URL('dist/lib/shared/workspaces.js', server).href);
  return isWorkspaceMember(root, folder);
}

// `log` receives one line for each project CLI that was found but not used. `bundledVersion` and
// `bundledNodeRange` replace the packaged server's version and its engines.node range.
export async function projectCli(
  folder,
  isMember = workspaceMember,
  { log = () => {}, bundledVersion, bundledNodeRange } = {},
) {
  const project = await realpath(folder).catch(() => undefined);
  if (!project) return;
  const packaged = await bundledServer();
  const bundled = {
    version: bundledVersion ?? packaged?.version,
    nodeRange: bundledNodeRange ?? packaged?.nodeRange,
  };
  if (!semver.valid(bundled.version))
    return void log('Using the bundled checkers: the bundled server version could not be read.');
  const repository = await enclosingRepository(project);
  for (let root = project; ; root = path.dirname(root)) {
    const directory = path.join(root, 'node_modules', 'loadwise');
    let contents;
    try {
      contents = await readFile(path.join(directory, 'package.json'), 'utf8');
    } catch (error) {
      if (error.code !== 'ENOENT' || root === repository || path.dirname(root) === root) return;
      continue;
    }
    try {
      if (!repository && root !== project && !(await isMember(root, project))) {
        if (path.dirname(root) === root) return;
        continue;
      }
      return await checkerIn(directory, JSON.parse(contents), bundled, log);
    } catch (error) {
      // An incomplete install should use the bundled checkers until the next configuration request.
      log(`Ignoring the project CLI in ${directory}: it could not be read (${error.message}).`);
      return;
    }
  }
}
