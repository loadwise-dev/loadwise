import { createRequire, syncBuiltinESMExports } from 'node:module';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

export const maxDiskFileBytes = 256 * 1024;
const skippedDirectories = new Set(['node_modules', '.git']);
const slash = (name) => name.replaceAll('\\', '/');

// Every file of a project, whatever its kind: rules read manifests, schemas and lockfiles beside the sources.
export function treeOf(root, skipped = new Set(), maxBytes = Infinity, directory = root, files = {}) {
  if (!fs.existsSync(directory)) return files;
  const entries = fs
    .readdirSync(directory, { withFileTypes: true })
    .sort((left, right) => (left.name < right.name ? -1 : 1));
  for (const entry of entries) {
    const filename = path.join(directory, entry.name);
    if (entry.isDirectory() && !skipped.has(entry.name)) treeOf(root, skipped, maxBytes, filename, files);
    else if (entry.isFile() && fs.statSync(filename).size <= maxBytes)
      files[slash(path.relative(root, filename))] = fs.readFileSync(filename, 'utf8');
  }
  return files;
}

const belowTests = (project, folder) => path.resolve(folder).startsWith(path.join(project, 'test') + path.sep);

// The files of a fixture project that lives in the checkout, without those already in `known`.
export function diskSnapshot(project, root, known) {
  if (!path.isAbsolute(root) || !belowTests(project, root)) return {};
  const files = treeOf(root, skippedDirectories, maxDiskFileBytes);
  return Object.fromEntries(Object.entries(files).filter(([name]) => !Object.hasOwn(known, name)));
}

// The nearest folder of a checkout file that has a package.json, below the tests.
export function markedFolder(project, filename) {
  if (!belowTests(project, filename)) return undefined;
  for (let folder = path.dirname(filename); belowTests(project, folder); folder = path.dirname(folder))
    if (fs.existsSync(path.join(folder, 'package.json'))) return folder;
  return path.dirname(filename);
}

// Rule id to the checker whose report it belongs to.
export async function knownRulesByChecker(dist) {
  const owners = new Map();
  const checkers = {
    performance: 'perf',
    reliability: 'rel',
    security: 'sec',
    accessibility: 'a11y',
    maintainability: 'maint',
  };
  for (const [folder, checker] of Object.entries(checkers)) {
    const { impactByRule } = await import(
      pathToFileURL(path.join(dist, 'lib/shared/rules', folder, 'rule-ids.js')).href
    );
    for (const id of Object.keys(impactByRule)) owners.set(id, checker);
  }
  return owners;
}

// The Go replay knows the temporary directory by one fixed device spelling, `//./nul/vfs/1`, whatever folder the
// recording used.
// A test run from the checkout also sees the temporary directory relative to it. A path inside JSON nested in JSON has
// more backslashes per level, so the separator found is the one written back.
export function neutralTempPaths(json, tempRoot, replacement) {
  const literal = (segments) => segments.map((segment) => segment.replaceAll(/[.*+?^${}()|[\]]/g, '\\$&'));
  const absolute = literal(tempRoot.split(/[\\/]+/));
  const relative = path.relative(process.cwd(), tempRoot).split(/[\\/]+/);
  return [absolute, literal(relative)].reduce((text, segments) => {
    const spelled = new RegExp(segments[0] + '(\\\\+|/)' + segments.slice(1).join('\\1'), 'gi');
    return text.replaceAll(
      spelled,
      (_match, separator) => replacement ?? [separator + separator + '.', 'nul', 'vfs', '1'].join(separator),
    );
  }, json);
}

// Tests set up their fixtures with git. Every other program, the Loadwise CLI included, records nothing and only
// makes the recording slow, so starting one fails as it would under a worker without child processes.
export function allowOnlyGit() {
  const childProcess = createRequire(import.meta.url)('node:child_process');
  for (const name of ['spawn', 'spawnSync', 'execFile', 'execFileSync', 'exec', 'execSync', 'fork']) {
    const start = childProcess[name];
    childProcess[name] = function startGitOnly(command, ...rest) {
      if (!/^git(\.exe)?(\s|$)/i.test(path.basename(String(command))))
        throw Object.assign(new Error('Only git may be started while recording'), { code: 'ERR_ACCESS_DENIED' });
      return start.call(this, command, ...rest);
    };
  }
  syncBuiltinESMExports();
}
