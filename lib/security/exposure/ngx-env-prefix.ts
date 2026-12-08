// Whether @ngx-env/builder still embeds an `NG_APP_` variable. A custom `ngxEnv.prefix` in angular.json
// is a regular expression that replaces the default, so `NG_APP_` reads count only when it matches them.
// Any configured build of the project that owns the file can expose the value. A file outside
// every project root is held to every prefix in the workspace.
import path from 'node:path';
import { parseJsonFile } from '../../shared/system/read-json.js';
import { normalizeSlashes } from '../../shared/system/posix-path.js';

interface Workspace {
  config: unknown;
  directory: string;
}

const maximumDepth = 12;
// A longer pattern is not evaluated: it confirms nothing, and a hand-written regex can backtrack badly.
const maximumPrefixLength = 100;

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value);
}

function readAngularWorkspace(fileName: string): Workspace | undefined {
  let directory = path.dirname(path.resolve(fileName));
  for (;;) {
    try {
      return { config: parseJsonFile(path.join(directory, 'angular.json')), directory };
    } catch {
      // No readable angular.json here; the workspace may sit higher up.
    }
    const parent = path.dirname(directory);
    if (parent === directory) return undefined;
    directory = parent;
  }
}

// Every `ngxEnv.prefix` value in the workspace, or undefined when one is not a string or string list.
function configuredPrefixes(value: unknown, depth = 0): string[] | undefined {
  if (value === null || typeof value !== 'object' || depth > maximumDepth) return [];
  const found: string[] = [];
  for (const [key, child] of Object.entries(value)) {
    if (key === 'ngxEnv' && child !== null && typeof child === 'object' && 'prefix' in child) {
      const prefix: unknown = child.prefix;
      const list: unknown[] = Array.isArray(prefix) ? prefix : [prefix];
      if (!list.every((item) => typeof item === 'string')) return undefined;
      found.push(...list);
      continue;
    }
    const nested = configuredPrefixes(child, depth + 1);
    if (!nested) return undefined;
    found.push(...nested);
  }
  return found;
}

// The project whose `root` holds the file, the deepest one when roots nest.
function owningProject(workspace: Workspace, fileName: string): unknown {
  const projects = isRecord(workspace.config) ? workspace.config.projects : undefined;
  if (!isRecord(projects)) return;
  const relative = normalizeSlashes(path.relative(workspace.directory, path.resolve(fileName)));
  let owner: unknown;
  let ownerRootLength = -1;
  for (const project of Object.values(projects)) {
    if (!isRecord(project) || typeof project.root !== 'string') continue;
    const root = normalizeSlashes(project.root).replace(/^\.\//, '').replace(/\/+$/, '');
    const holdsFile = root === '' || root === '.' || relative.startsWith(`${root}/`);
    if (holdsFile && root.length > ownerRootLength) {
      owner = project;
      ownerRootLength = root.length;
    }
  }
  return owner;
}

function matchesPrefix(name: string, prefix: string): boolean {
  if (prefix.length > maximumPrefixLength) return false;
  try {
    return new RegExp(`^(?:${prefix})`).test(name);
  } catch {
    // An invalid pattern names nothing the rule can confirm.
    return false;
  }
}

function ngxEnvEmbeds(fileName: string, name: string): boolean {
  const workspace = readAngularWorkspace(fileName);
  if (!workspace) return true;
  const project = owningProject(workspace, fileName);
  const prefixes = configuredPrefixes(project ?? workspace.config);
  if (!prefixes) return false;
  if (prefixes.length === 0) return true;
  const matches = (prefix: string) => matchesPrefix(name, prefix);
  return project === undefined ? prefixes.every(matches) : prefixes.some(matches);
}

export { ngxEnvEmbeds };
