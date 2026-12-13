import fs from 'node:fs';
import path from 'node:path';
import { fileKey } from '../../shared/system/file-key.js';
import { CliUsageError } from '../../shared/system/sentry.js';
import type { Finding } from '../../shared/types.js';
import { coveringConfig } from '../../shared/workspaces.js';
import { isPathInsideOrEqual } from '../../shared/system/path-inside.js';

/**
 * One config to scan; `scope` is the folder whose files it reports, `companion` marks a jsconfig
 * that only adds files.
 */
export interface ScanEntry {
  config: string;
  scope?: string;
  companion?: boolean;
  excludedRoots?: ReadonlySet<string>;
  // A config file named on the command line is scanned exactly as it lists its files.
  explicit?: boolean;
}

export interface WorkspaceSourceOwnership {
  rootConfig: string;
  rootExclusions: ReadonlySet<string>;
  promotedScopes: ReadonlyMap<string, string>;
}

const declarationFile = /\.d\.[cm]?ts$/i;

function isSourceInput(filename: string): boolean {
  return /\.[cm]?[jt]sx?$/i.test(filename) && !declarationFile.test(filename);
}

// Unimported declarations can contribute globals and module augmentations to selected sources.
function scopedProjectRoots(roots: string[], onlyFiles?: (filename: string) => boolean): string[] {
  return onlyFiles ? roots.filter((file) => declarationFile.test(file) || onlyFiles(file)) : roots;
}

function compareFindings(left: Finding, right: Finding): number {
  return (
    (left.file ?? '').localeCompare(right.file ?? '') ||
    (left.line ?? 0) - (right.line ?? 0) ||
    (left.column ?? 0) - (right.column ?? 0) ||
    left.ruleId.localeCompare(right.ruleId)
  );
}

// A shared source can be a test callback under one config and a request handler under another.
function mergeFinding(byKey: Map<string, Finding>, key: string, finding: Finding): void {
  const existing = byKey.get(key);
  if (
    !existing ||
    (existing.contextualReason && (!finding.contextualReason || finding.contextualReason < existing.contextualReason))
  ) {
    byKey.set(key, finding);
  }
}

// A folder where a source file belongs is most likely a project to scan with -p.
function sourceFileInputError(filename: string): CliUsageError {
  if (fs.statSync(filename, { throwIfNoEntry: false })?.isDirectory()) {
    return new CliUsageError(`${filename} is a directory; pass it with -p ${filename} to scan a project.`);
  }
  return new CliUsageError('Expected an existing JS or TS source file: ' + filename);
}

function resolveConfig(input: string): string {
  const absolute = path.resolve(input);
  const info = fs.statSync(absolute, { throwIfNoEntry: false });
  if (info?.isFile()) return absolute;
  if (!info?.isDirectory()) throw new CliUsageError('Project config does not exist: ' + input);
  for (const filename of ['tsconfig.json', 'jsconfig.json']) {
    const candidate = path.join(absolute, filename);
    if (fs.statSync(candidate, { throwIfNoEntry: false })?.isFile()) return candidate;
  }
  const ancestor = coveringConfig(absolute);
  if (ancestor) return ancestor;
  throw new CliUsageError('No tsconfig.json or jsconfig.json in ' + input + '. Pass source files explicitly.');
}

// The configs to scan for one `-p` input, each with the folder whose files it reports: the input
// folder, or the config's own folder. Files a config pulls in from outside that folder still load
// for types.
// A folder whose tsconfig.json leaves out the JavaScript a sibling jsconfig.json covers is scanned with both;
// `companion` marks the jsconfig, which only adds the files the tsconfig did not already scan.
function projectConfigs(input: string): ScanEntry[] {
  const config = resolveConfig(input);
  const isFolder = fs.statSync(path.resolve(input)).isDirectory();
  const scope = isFolder ? path.resolve(input) : path.dirname(config);
  const configs: ScanEntry[] = [{ config, scope, ...(!isFolder && { explicit: true }) }];
  const companion = companionOf(config);
  if (isFolder && companion) configs.push({ config: companion, scope, companion: true });
  return configs;
}

function companionOf(config: string): string | undefined {
  const jsconfig = path.join(path.dirname(config), 'jsconfig.json');
  return path.basename(config) === 'tsconfig.json' && fs.existsSync(jsconfig) ? jsconfig : undefined;
}

// A workspace package's tsconfig gets its sibling jsconfig as a companion too, keeping the
// workspace's cross-package scope. A folder is the workspace root's own project, which reports only
// the files inside it, as a single-project scan of that folder does.
function workspaceEntries(configs: string[], ownership?: WorkspaceSourceOwnership): ScanEntry[] {
  return configs.flatMap((input) => {
    if (fs.statSync(path.resolve(input), { throwIfNoEntry: false })?.isDirectory()) {
      return projectConfigs(input).map((entry) =>
        fileKey(entry.config) === ownership?.rootConfig ? { ...entry, excludedRoots: ownership.rootExclusions } : entry,
      );
    }
    const config = resolveConfig(input);
    const ownedScope = ownership?.promotedScopes.get(fileKey(config));
    // Promoted configs report only their own package's roots. Root jsconfig owns the other inputs.
    if (ownedScope) return [{ config, scope: ownedScope, explicit: true }];
    const companion = companionOf(config);
    return companion ? [{ config }, { config: companion, companion: true }] : [{ config }];
  });
}

// `project` is one `-p` input, or the configs of the selected packages of a monorepo. Those report
// every file they
// include: the workspace root that was scanned contains them, and a file shared by two packages
// reports once.
function scanEntries(project: string | string[] | undefined, ownership?: WorkspaceSourceOwnership): ScanEntry[] {
  if (Array.isArray(project)) return workspaceEntries(project, ownership);
  return projectConfigs(project ?? '.');
}

function isInScope(scope: string | undefined, filename: string): boolean {
  return !scope || isPathInsideOrEqual(scope, filename);
}

export {
  compareFindings,
  isInScope,
  isSourceInput,
  scopedProjectRoots,
  mergeFinding,
  resolveConfig,
  scanEntries,
  sourceFileInputError,
};
