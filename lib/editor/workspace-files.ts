// Which files of a workspace folder feed the checkers, and so which changes trigger a rescan.
import fs from 'node:fs/promises';
import { existsSync, readdirSync } from 'node:fs';
import path from 'node:path';
import { isMarkupFile, isPerfMarkupFile, markupSuffixes } from '../shared/frontend-detect.js';
import {
  performanceExtensions,
  reliabilityExtensions,
  sharedExtensions,
} from '../shared/analysis/polyglot-extensions.js';
import { dismissalsPath } from './dismissals.js';
import { fileKey, samePathSpelling } from './workspace-paths.js';
import { loadwiseConfigFileNames } from './project-policy.js';
import { isNamedConfigFile, yamlFile } from '../shared/config-file-names.js';
import { isPathInside } from '../shared/system/path-inside.js';
import { toPosixPath } from '../shared/system/posix-path.js';
import { implementationSource } from '../shared/workspaces.js';
import { buildOutputNames, isBuildOutputFolder } from '../shared/system/build-output.js';

/** What a changed file means for the folder's scans. */
type FileChangeKind = 'source' | 'config' | 'dismissals' | 'ignored';

const sourceSuffixes = new Set([
  ...'js jsx ts tsx mjs mts cjs cts c h cc cpp cxx hpp hh hxx'.split(' '),
  ...[...performanceExtensions, ...reliabilityExtensions].map((extension) => extension.slice(1)),
]);
const ignoredFolders = new Set(
  '.git node_modules dist build coverage .next .nuxt .venv venv __pycache__ target vendor'.split(' '),
);
// Inputs besides source files that change findings. A change also restarts the scan session.
const configPatterns = [
  /^schema\.prisma$/,
  /^package\.json$/,
  /^tsconfig.*\.json$/,
  /^jsconfig.*\.json$/,
  /\.loadwise-rules\.json$/i,
  /^\.(?:gitignore|ignore)$/,
  /\.sql$/,
];

// A case-sensitive client must watch the same spellings as the workspace probe and startup search.
function caseInsensitiveGlob(glob: string): string {
  return glob.replaceAll(/[a-z]/gi, (letter) => `[${letter.toLowerCase()}${letter.toUpperCase()}]`);
}

const caseInsensitiveInputs = [
  '**/*.{' + [...sourceSuffixes, ...markupSuffixes].join(',') + '}',
  '**/*.{html,htm}.{jinja,jinja2,j2}',
  '**/*.loadwise-rules.json',
  '**/.env*',
  '**/*Dockerfile*',
  // A Kubernetes workload is recognized by content, regardless of its YAML filename.
  '**/*.{yml,yaml}',
  '**/*.tf',
  '**/{Jenkinsfile,Jenkinsfile.*,*.jenkinsfile,.htaccess}',
  '**/{nginx,httpd,apache,apache2}.{conf,conf.template,*.conf,*.conf.template}',
  '**/{nginx,httpd,apache,apache2,conf.d,sites-available,sites-enabled}/**/*.{conf,conf.template}',
].map(caseInsensitiveGlob);

/** The globs the server asks the editor to watch. */
const watchedGlobs = [
  ...caseInsensitiveInputs,
  '**/schema.prisma',
  '**/*.sql',
  '**/migrations/**',
  '**/package.json',
  '**/tsconfig*.json',
  '**/jsconfig*.json',
  '**/{' + loadwiseConfigFileNames.join(',') + '}',
  '**/{.gitignore,.ignore}',
  '**/{vercel.json,netlify.toml,_headers,_redirects}',
  '**/' + toPosixPath(dismissalsPath),
];

// Eglot rejects the entire registration if a brace alternative contains a character class
// or wildcard. Expand just those groups and keep the compact literal lists.
function eglotPatterns(glob: string): string[] {
  for (const [group, options] of glob.matchAll(/\{([^{}]+)\}/g)) {
    if (options.includes('[') || options.includes('*'))
      return options.split(',').flatMap((option) => eglotPatterns(glob.replace(group, option)));
  }
  return [glob];
}

function watchPatternsFor(clientName?: string): readonly string[] {
  if (clientName !== 'Eglot') return watchedGlobs;
  // Eglot 30.2 requires a single star to consume at least one character.
  return [
    ...watchedGlobs.flatMap(eglotPatterns),
    '**/{tsconfig.json,jsconfig.json}',
    ...['**/.env', '**/.loadwise-rules.json', '**/Dockerfile', '**/Dockerfile*', '**/*Dockerfile'].map(
      caseInsensitiveGlob,
    ),
  ];
}

function suffixOf(filename: string): string {
  return path.extname(filename).slice(1).toLowerCase();
}

// An entry inside the directory with letters in its name shows whether lookups there fold case. A
// case-sensitive directory can sit inside a case-insensitive parent, so the parent proves nothing.
function foldsCase(directory: string): boolean {
  let names: string[];
  try {
    names = readdirSync(directory);
  } catch {
    return false;
  }
  const listed = new Set(names);
  for (const base of names) {
    const swapped = base === base.toLowerCase() ? base.toUpperCase() : base.toLowerCase();
    // Both spellings listed means two separate entries (an alias symlink), not one folded name.
    if (swapped !== base && !listed.has(swapped))
      return samePathSpelling(path.join(directory, base), path.join(directory, swapped));
  }
  return false;
}

function matchesPathName(parent: string, name: string, matches: (name: string) => boolean): boolean {
  if (matches(name)) return true;
  const lower = name.toLowerCase();
  return name !== lower && matches(lower) && samePathSpelling(path.join(parent, name), path.join(parent, lower));
}

// As the engine reads them: src/build or src/vendor holds the project's own source.
function isIgnoredFolder(root: string, parent: string, name: string): boolean {
  return matchesPathName(parent, name, (candidate) => {
    if (!ignoredFolders.has(candidate)) return false;
    if (!buildOutputNames.has(candidate)) return true;
    return isBuildOutputFolder(root, toPosixPath(path.relative(root, path.join(parent, candidate))));
  });
}

function configName(name: string): boolean {
  return loadwiseConfigFileNames.includes(name) || configPatterns.some((pattern) => pattern.test(name));
}

// `project` is the folder's loadwise.project setting, which can name a config of any file name.
function classifyChange(root: string, filename: string, project = '', deleted = false): FileChangeKind {
  const relative = path.relative(root, filename);
  const lower = relative.toLowerCase();
  const isDismissalsSpelling = lower === dismissalsPath || lower.endsWith(path.sep + dismissalsPath);
  const store = isDismissalsSpelling ? path.join(path.dirname(path.dirname(filename)), dismissalsPath) : '';
  if (isDismissalsSpelling && samePathSpelling(store, filename)) return 'dismissals';
  if (project.trim()) {
    const configured = path.resolve(root, project.trim());
    if (samePathSpelling(configured, filename)) return 'config';
    if (deleted && configured.toLowerCase() === filename.toLowerCase() && !existsSync(configured)) return 'config';
  }
  // After deletion neither spelling exists to compare. Reloading the absent store clears stale decisions.
  if (isDismissalsSpelling && !existsSync(filename) && !existsSync(store)) return 'dismissals';
  const segments = relative.split(path.sep);
  let parent = root;
  let migration = false;
  for (const segment of segments.slice(0, -1)) {
    if (isIgnoredFolder(root, parent, segment)) return 'ignored';
    migration ||= matchesPathName(parent, segment, (name) => name === 'migrations');
    parent = path.join(parent, segment);
  }
  const name = path.basename(filename);
  if (matchesPathName(parent, name, configName) || migration) return 'config';
  // A removed file can no longer establish its identity. On a case-folding filesystem a missing
  // lower-case config is the same path; a surviving one is distinct.
  if (
    deleted &&
    configName(name.toLowerCase()) &&
    foldsCase(parent) &&
    !existsSync(path.join(parent, name.toLowerCase()))
  ) {
    return 'config';
  }
  const suffix = suffixOf(filename);
  if (sourceSuffixes.has(suffix) || isMarkupFile(name) || yamlFile.test(name)) return 'source';
  return isNamedConfigFile(filename) ? 'source' : 'ignored';
}

/** Which source groups have inputs under a workspace root. */
interface FolderInputs {
  directoryKeys: Set<string>;
  hasFiles: boolean;
  hasSource: boolean;
  hasScript: boolean;
  hasPerformancePolyglot: boolean;
  hasSecurityPolyglot: boolean;
  hasReliabilityPolyglot: boolean;
  hasPerformanceMarkup: boolean;
}

// A creation event can name a directory, or arrive through a link the full probe never follows.
async function probeFileDirectories(root: string, filename: string): Promise<string[] | undefined> {
  if (!isPathInside(root, filename)) return;
  const segments = path.relative(root, filename).split(path.sep);
  let directory = root;
  const directories: string[] = [];
  try {
    for (const name of segments.slice(0, -1)) {
      if (isIgnoredFolder(root, directory, name)) return;
      directory = path.join(directory, name);
      if (!(await fs.lstat(directory)).isDirectory()) return;
      directories.push(directory);
    }
    if ((await fs.lstat(filename)).isFile()) return directories;
  } catch {
    // The entry may already have disappeared.
    return;
  }
}

/** Turns on the source groups that one input file belongs to. */
function recordInputFile(inputs: FolderInputs, directory: string, name: string, includeKotlin: boolean): void {
  const suffix = suffixOf(name);
  inputs.hasFiles = true;
  inputs.hasSource ||= sourceSuffixes.has(suffix);
  inputs.hasScript ||= implementationSource.test(name);
  const extension = '.' + suffix;
  inputs.hasSecurityPolyglot ||= sharedExtensions.has(extension);
  inputs.hasPerformancePolyglot ||= performanceExtensions.has(extension);
  inputs.hasReliabilityPolyglot ||=
    inputs.hasSecurityPolyglot || (includeKotlin && reliabilityExtensions.has(extension));
  if (!inputs.hasPerformanceMarkup && isMarkupFile(name)) {
    inputs.hasPerformanceMarkup = isPerfMarkupFile(path.join(directory, name));
  }
}

// Breadth first, so we can stop when each source group has a match.
async function probeWorkspaceFiles(root: string, includeKotlin: boolean, signal: AbortSignal): Promise<FolderInputs> {
  const inputs: FolderInputs = {
    directoryKeys: new Set(),
    hasFiles: false,
    hasSource: false,
    hasScript: false,
    hasPerformancePolyglot: false,
    hasSecurityPolyglot: false,
    hasReliabilityPolyglot: false,
    hasPerformanceMarkup: false,
  };
  const pending = [root];
  for (let index = 0; index < pending.length; index++) {
    signal.throwIfAborted();
    inputs.directoryKeys.add(fileKey(pending[index]));
    let entries;
    try {
      entries = await fs.readdir(pending[index], { withFileTypes: true });
    } catch {
      continue;
    }
    signal.throwIfAborted();
    for (const entry of entries) {
      if (entry.isDirectory() && !isIgnoredFolder(root, pending[index], entry.name))
        pending.push(path.join(pending[index], entry.name));
      if (!entry.isFile()) continue;
      recordInputFile(inputs, pending[index], entry.name, includeKotlin);
      // Every security language supports all three scans, and performance markup is a subset
      // of accessibility markup.
      if (inputs.hasSecurityPolyglot && inputs.hasPerformanceMarkup && inputs.hasScript) return inputs;
    }
  }
  signal.throwIfAborted();
  return inputs;
}

export {
  classifyChange,
  ignoredFolders,
  probeFileDirectories,
  probeWorkspaceFiles,
  recordInputFile,
  sourceSuffixes,
  watchedGlobs,
  watchPatternsFor,
};
export type { FolderInputs };
