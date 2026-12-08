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

type PrefixMatch = 'matches' | 'excludes' | 'unknown';
const literalPrefix = /^[A-Za-z0-9_]*$/;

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

function optionPrefixes(options: unknown): unknown[] {
  if (!isRecord(options) || !isRecord(options.ngxEnv) || !Object.hasOwn(options.ngxEnv, 'prefix')) return [];
  const prefix = options.ngxEnv.prefix;
  return Array.isArray(prefix) ? prefix : [prefix];
}

function buildPrefixes(project: unknown): unknown[] {
  if (!isRecord(project)) return [];
  const targets = project.architect ?? project.targets;
  if (!isRecord(targets) || !isRecord(targets.build)) return [];
  const { options, configurations } = targets.build;
  return [
    ...optionPrefixes(options),
    ...(isRecord(configurations) ? Object.values(configurations).flatMap(optionPrefixes) : []),
  ];
}

function workspacePrefixes(workspace: Workspace): unknown[] {
  const projects = isRecord(workspace.config) ? workspace.config.projects : undefined;
  return isRecord(projects) ? Object.values(projects).flatMap(buildPrefixes) : buildPrefixes(workspace.config);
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

// Match literals, flat alternatives and one group of flat alternatives without evaluating regex code.
// Other regex constructs require more coverage than this rule can prove from the configuration.
function matchesPrefix(name: string, prefix: unknown): PrefixMatch {
  if (typeof prefix !== 'string') return 'unknown';
  const pattern = prefix.startsWith('^') ? prefix.slice(1) : prefix;
  const open = pattern.indexOf('(');
  const close = pattern.lastIndexOf(')');
  const leading = open < 0 ? '' : pattern.slice(0, open);
  const trailing = open < 0 ? '' : pattern.slice(close + 1);
  const start = pattern.startsWith('(?:', open) ? open + 3 : open + 1;
  const alternatives = (open < 0 ? pattern : pattern.slice(start, close)).split('|');
  if (
    (open >= 0 && close < start) ||
    !literalPrefix.test(leading) ||
    !literalPrefix.test(trailing) ||
    !alternatives.every((alternative) => literalPrefix.test(alternative))
  )
    return 'unknown';
  const matches =
    name.startsWith(leading) &&
    alternatives.some(
      (alternative) =>
        name.startsWith(alternative, leading.length) && name.startsWith(trailing, leading.length + alternative.length),
    );
  return matches ? 'matches' : 'excludes';
}

function ngxEnvPrefixMatch(fileName: string, name: string): PrefixMatch {
  const workspace = readAngularWorkspace(fileName);
  if (!workspace) return 'matches';
  const project = owningProject(workspace, fileName);
  const prefixes = project === undefined ? workspacePrefixes(workspace) : buildPrefixes(project);
  if (prefixes.length === 0) return 'matches';
  const outcomes = prefixes.map((prefix) => matchesPrefix(name, prefix));
  if (project !== undefined && outcomes.includes('matches')) return 'matches';
  if (project === undefined && outcomes.includes('excludes')) return 'excludes';
  if (outcomes.includes('unknown')) return 'unknown';
  return project === undefined ? 'matches' : 'excludes';
}

export { ngxEnvPrefixMatch };
