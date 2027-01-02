// Shared by the formats that point at source: levels and repo-relative paths.
import fs from 'node:fs';
import path from 'node:path';
import { contractRules } from './contract-rules.js';
import { realTarget } from '../system/real-target.js';
import type { Finding } from '../types.js';
import type { FindingLevel, FormatPillar, RepositoryPath } from '../types/report-formats.js';

function findingLevel(pillar: FormatPillar, finding: Finding): FindingLevel {
  if (finding.level === 'warn') return 'warning';
  if (finding.level === 'error') return 'error';
  if (contractRules[pillar].has(finding.ruleId)) return 'error';
  return finding.contextualReason ? 'note' : 'warning';
}

// Reports need paths relative to the repository root, while findings are relative to the scanned
// project.
function findRepositoryRoot(start: string, fallback: string = start): string {
  for (let directory = path.resolve(start); ; directory = path.dirname(directory)) {
    if (fs.existsSync(path.join(directory, '.git'))) return directory;
    if (path.dirname(directory) === directory) return path.resolve(fallback);
  }
}

// Both sides are resolved: a checker may report from a resolved working directory while the
// repository was found through a symlinked parent (macOS /var -> /private/var), which would turn the
// path into a chain of "../". A report names the same files many times, so each one is resolved once.
function repositoryPathFor(findingRoot: string, repositoryDirectory = findingRoot, workspace?: string): RepositoryPath {
  const repository = realTarget(findRepositoryRoot(repositoryDirectory, workspace));
  const relativeTo = (target: string): string => path.relative(repository, target).split(path.sep).join('/');
  const resolvedPaths = new Map<string, string>();
  return (file, mode) => {
    if (mode === 'canonical' && file !== undefined) return relativeTo(file);
    const key = file ?? '';
    let relative = resolvedPaths.get(key);
    if (relative === undefined) {
      relative = relativeTo(realTarget(path.resolve(findingRoot, key)));
      resolvedPaths.set(key, relative);
    }
    return relative;
  };
}

// A repository-relative path that names a place inside the repository: not the root itself, not above it
// and not on another drive.
function localPath(relative: string): string | undefined {
  if (relative && relative !== '..' && !relative.startsWith('../') && !/^(?:[A-Za-z]:)?\//.test(relative)) {
    return relative;
  }
}

// File-less findings and files outside the repository have no location a CI consumer can point at.
function repositoryFilePath(repositoryPath: RepositoryPath, file: string | undefined): string | undefined {
  // A lone surrogate cannot form a URI and may resolve to a different file after UTF-8 conversion.
  if (typeof file !== 'string' || !file || !file.isWellFormed()) return;
  try {
    return localPath(repositoryPath(file));
  } catch {
    // A failed resolution may be the very reason this file was skipped.
    return;
  }
}

// Keep existing anchors stable when a repository has several project manifests.
const scanRootFallbackFiles = [
  'package.json',
  'Gemfile',
  'loadwise.config.json',
  'pyproject.toml',
  'requirements.txt',
  'go.mod',
  'Cargo.toml',
  'pom.xml',
  'build.gradle',
  'build.gradle.kts',
  'composer.json',
  'Package.swift',
  'mix.exs',
  'global.json',
  'Directory.Build.props',
  'main.tf',
  'Dockerfile',
  'README.md',
];

// throwIfNoEntry only covers ENOENT; a symlink loop or unreadable candidate must not abort the lookup.
function isFile(file: string): boolean {
  try {
    return fs.statSync(file, { throwIfNoEntry: false })?.isFile() ?? false;
  } catch {
    return false;
  }
}

// GitHub code scanning drops a result without a location, so a finding with no file in the repository
// is attached to a real project file instead: the scanned project's manifest or Loadwise config, then
// the repository's package.json.
function fallbackFilePath(repositoryPath: RepositoryPath, scanRoot: string, workspace?: string): string | undefined {
  const candidates = [
    ...scanRootFallbackFiles.map((name) => path.join(scanRoot, name)),
    path.join(findRepositoryRoot(scanRoot, workspace), 'package.json'),
  ];
  for (const candidate of candidates) {
    if (!isFile(candidate)) continue;
    const relative = repositoryFilePath(repositoryPath, candidate);
    if (relative !== undefined) return relative;
  }
}

interface FindingFile {
  path: string;
  fallback: boolean;
}

type FindingFileLookup = (file: string | undefined) => FindingFile | undefined;

// The fallback file is looked up once per report and only when a finding needs it.
function findingFileFor(repositoryPath: RepositoryPath, scanRoot: string, workspace?: string): FindingFileLookup {
  let fallback: { path: string | undefined } | undefined;
  return (file) => {
    const local = repositoryFilePath(repositoryPath, file);
    if (local !== undefined) return { path: local, fallback: false };
    fallback ??= { path: fallbackFilePath(repositoryPath, path.resolve(scanRoot), workspace) };
    return fallback.path === undefined ? undefined : { path: fallback.path, fallback: true };
  };
}

function positivePosition(value: number | undefined): number {
  return typeof value === 'number' && Number.isFinite(value) && value >= 1 ? Math.trunc(value) : 1;
}

export {
  findingFileFor,
  findingLevel,
  findRepositoryRoot,
  localPath,
  positivePosition,
  repositoryFilePath,
  repositoryPathFor,
};
export type { FindingFileLookup };
