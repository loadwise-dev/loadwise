import fs from 'node:fs';
import path from 'node:path';
import { loadConfig } from '../../shared/config.js';
import { CliUsageError } from '../../shared/system/sentry.js';
import { inferredProjects, maximumNestedProjects } from '../../shared/conventional-projects.js';
import type { SourceCheckValues } from '../types/source-check-values.js';
import type { ScanSettings } from '../types/source-scan-values.js';
import * as ts from 'typescript';
import type { WorkspaceSourceOwnership } from '../analysis/source-inputs.js';
import { fileKey } from '../../shared/system/file-key.js';
import { resolveConfig } from '../analysis/source-inputs.js';
import { isSourceInput } from '../../shared/system/source-input.js';
import { excludedBy } from '../analysis/unscanned-javascript.js';
import { isPathInsideOrEqual } from '../../shared/system/path-inside.js';
import { validateQueryPolicy, loadQueryPolicy } from '../../shared/query-policy.js';
import {
  workspacePackageCoverage,
  configlessCoverage,
  discoverWorkspaces,
  projectConfig,
  requireCompleteConfiglessSources,
  requireCompleteWorkspaceSources,
  type WorkspaceDirectory,
  type WorkspacePackage,
  workspaceFileInventory,
  workspaceRootSources,
} from '../../shared/workspaces.js';
import { errorMessage } from '../../shared/cli-arguments.js';
import { terminalSafe } from '../../shared/system/terminal-safe.js';
import type { PolicySource, WorkspaceTarget } from './cli-types.js';
import { relativePosix } from '../../shared/system/posix-path.js';

// The folder holding loadwise.config.json: the project, or the working directory for files.
export function projectDirectory(config: string | undefined, files: readonly string[]): string {
  return files.length ? process.cwd() : path.dirname(resolveConfig(config ?? '.'));
}

// The "performance" section of loadwise.config.json holds the query policy.
function configPolicySource(filename: string): PolicySource {
  return {
    filename,
    read() {
      try {
        return validateQueryPolicy(loadConfig({ directory: process.cwd(), explicit: filename })?.config.performance);
      } catch (error) {
        throw new Error('Cannot load the "performance" section of ' + filename + ': ' + errorMessage(error));
      }
    },
  };
}

// The explicit --policy file wins, then the "performance" section of loadwise.config.json.
export function sourcePolicy(explicit: string | undefined, settings: ScanSettings): PolicySource {
  if (explicit === undefined && settings.performance && settings.filename !== undefined) {
    return configPolicySource(settings.filename);
  }
  const filename = explicit === undefined ? undefined : path.resolve(explicit);
  return {
    filename,
    read() {
      if (filename === undefined) return;
      try {
        return loadQueryPolicy(filename);
      } catch (error) {
        throw new Error('Cannot load query policy ' + filename + ': ' + errorMessage(error));
      }
    },
  };
}

function noteUncheckedWorkspaces(workspaces: readonly (WorkspaceDirectory & { container: boolean })[]): void {
  for (const { name, container } of workspaces) {
    const explanation = container
      ? 'it contains sources outside the outer workspace scan; skipped those sources. Check the nested workspace separately.'
      : "a sub-folder's own tsconfig.json or jsconfig.json holds some sources; skipped those sources. Add a tsconfig.json to the package to check them.";
    console.error(`Note: workspace ${name} has no tsconfig.json or jsconfig.json, and ${explanation}`);
  }
}

export function noteConfiglessCoverage(directory: string, skippedSources: readonly string[]): void {
  if (!skippedSources.length) return;
  console.error(
    `Note: ${directory} has no tsconfig.json or jsconfig.json, and a sub-folder's own tsconfig.json or jsconfig.json holds some sources; skipped those sources. Check the nested project separately.`,
  );
}

function noteInferredProjects(directory: string, scanned: readonly string[], omitted: readonly string[]): void {
  console.error(
    terminalSafe(
      `Note: ${directory} has no tsconfig.json or jsconfig.json; scanned ${scanned.length} nested project(s) with their own config: ${scanned.join(', ')}.`,
    ),
  );
  if (!omitted.length) return;
  console.error(
    terminalSafe(
      `Note: found ${scanned.length + omitted.length} nested projects in ${directory} and checked at most ${maximumNestedProjects}; skipped ${omitted.join(', ')}. Check those projects separately with -p <folder>.`,
    ),
  );
}

interface RootCoverage {
  jsconfigSources?: ReadonlySet<string>;
  // Whether a workspace holds none of the sources the root's tsconfig.json and jsconfig.json list.
  leavesOut(workspace: WorkspaceDirectory): boolean;
  // A root config that allows no JavaScript already checks the JavaScript it leaves out with the standalone
  // defaults, except the JavaScript its `exclude` names.
  sweepsJavaScript(file: string): boolean;
}

// A root config with project references names its packages itself, so it leaves none out.
function rootCoverage(directory: string): RootCoverage {
  const sources: string[] = [];
  const configs: string[] = [];
  let allowsJavaScript = false;
  for (const name of ['tsconfig.json', 'jsconfig.json']) {
    const config = path.join(directory, name);
    if (!fs.existsSync(config)) continue;
    const parsed = readSourceList(config);
    if (!parsed || parsed.projectReferences?.length) return { leavesOut: () => false, sweepsJavaScript: () => false };
    sources.push(...parsed.fileNames.filter(isSourceInput));
    configs.push(config);
    if (parsed.options.allowJs ?? parsed.options.checkJs) allowsJavaScript = true;
  }
  let exclusions: ((file: string) => boolean)[] | undefined;
  return {
    ...(configs.length === 1 &&
      path.basename(configs[0]) === 'jsconfig.json' && {
        jsconfigSources: new Set(sources.map(fileKey)),
      }),
    leavesOut: (workspace) => !sources.some((file) => isPathInsideOrEqual(workspace.directory, file)),
    sweepsJavaScript(file) {
      if (allowsJavaScript) return false;
      exclusions ??= configs.map(excludedBy);
      return !exclusions.some((isExcluded) => isExcluded(file));
    },
  };
}

function readSourceList(config: string) {
  // An uninstalled base config still leaves the include list readable.
  return ts.getParsedCommandLineOfConfigFile(config, {}, { ...ts.sys, onUnRecoverableConfigFileDiagnostic() {} });
}

// A left-out package config that lists no sources, such as one for a folder not checked out, adds nothing to check.
function listsSources({ config }: WorkspacePackage): boolean {
  const parsed = readSourceList(config);
  return Boolean(parsed?.projectReferences?.length || parsed?.fileNames.some(isSourceInput));
}

const javaScriptFile = /\.[cm]?jsx?$/i;

function workspaceOwnedRoots(workspace: WorkspacePackage): string[] {
  let parsed: ReturnType<typeof readSourceList>;
  try {
    parsed = readSourceList(workspace.config);
  } catch {
    // Some malformed configs throw during discovery. The root scan still owns their files.
    return [];
  }
  if (!parsed || parsed.errors.length || parsed.projectReferences?.length) return [];
  return parsed.fileNames
    .filter((file) => isSourceInput(file) && isPathInsideOrEqual(workspace.directory, file))
    .map(fileKey);
}

function reportUncheckedWorkspaces(unchecked: readonly (WorkspaceDirectory & { container: boolean })[], fix?: boolean) {
  if (fix) requireCompleteWorkspaceSources(unchecked);
  noteUncheckedWorkspaces(unchecked);
}

// Sources under a sub-folder's own config, which the swallowed-error sweep leaves to that config. Under a
// root config they stay swept, because the root config's own scan swept every file under it.
function sweepExclusions(
  unchecked: readonly { skippedSources: readonly string[] }[],
  rootSkipped: readonly string[] = [],
): string[] {
  return [...unchecked.flatMap(({ skippedSources }) => skippedSources), ...rootSkipped];
}

// The workspaces to check beside a root config, and which sources of a configless one it does not already check.
function workspacesToCheck(
  directory: string,
  rootConfig: string | undefined,
  discovered: ReturnType<typeof discoverWorkspaces>,
) {
  if (!rootConfig) return { ...discovered, keepsSource: () => true, ownership: undefined };
  if (!discovered.packages.length && !discovered.withoutConfig.length) return undefined;
  const coverage = rootCoverage(directory);
  const { jsconfigSources } = coverage;
  const rootExclusions = new Set<string>();
  const promotedScopes = new Map<string, string>();
  const packages = discovered.packages.filter((workspace) => {
    if (coverage.leavesOut(workspace)) return listsSources(workspace);
    if (!jsconfigSources || path.basename(workspace.config) !== 'tsconfig.json') return false;
    const ownedFiles = workspaceOwnedRoots(workspace);
    if (!ownedFiles.some((file) => !javaScriptFile.test(file) && jsconfigSources.has(file))) return false;
    for (const file of ownedFiles) rootExclusions.add(file);
    promotedScopes.set(fileKey(workspace.config), workspace.directory);
    return true;
  });
  const withoutConfig = discovered.withoutConfig.filter(coverage.leavesOut);
  if (!packages.length && !withoutConfig.length) return undefined;
  const ownership: WorkspaceSourceOwnership | undefined = promotedScopes.size
    ? { rootConfig: fileKey(rootConfig), rootExclusions, promotedScopes }
    : undefined;
  return {
    packages,
    withoutConfig,
    ownership,
    keepsSource: (file: string) => !javaScriptFile.test(file) || !coverage.sweepsJavaScript(file),
  };
}

// The root's own config, which a --workspace selection replaces. Watch mode follows that config alone.
function ownRootConfig(directory: string, values: Pick<SourceCheckValues, 'workspace' | 'watch'>) {
  const config = values.workspace.length ? undefined : projectConfig(directory);
  return { config, alone: Boolean(config && values.watch) };
}

type WorkspaceOptions = Pick<
  SourceCheckValues,
  'project' | 'workspace' | 'fix' | 'watch' | 'loadwise-config' | 'policy'
>;

function conventionalTarget(
  directory: string,
  values: WorkspaceOptions,
  rootConfig: string | undefined,
): WorkspaceTarget | undefined {
  if (rootConfig || values.watch || values.fix || values.policy || values['loadwise-config']) return;
  const inventory = workspaceFileInventory(directory, true);
  const { projects: packages, omitted } = inferredProjects(directory, inventory);
  if (!packages.length) return;
  const projectFolders = packages.map((project) => relativePosix(directory, project.directory));
  const loose = configlessCoverage(directory, (root, exclude = []) => inventory(root, [...exclude, ...projectFolders]));
  const skippedSources = loose?.skippedSources ?? [];
  noteInferredProjects(directory, projectFolders, omitted);
  noteConfiglessCoverage(directory, skippedSources);
  return {
    directory,
    readOnly: true,
    // Use scopes by directory so a conventional project can load outside types without reporting outside its folder.
    configs: packages.map((project) => project.directory),
    standaloneFiles: loose?.sources ?? [],
    skippedSources,
    standaloneScope: packages.map((project) => project.directory),
    packages: packages.map((project) => ({ name: project.name, directory: relativeToCwd(project.directory) })),
  };
}

// A directory without its own config, or an explicit --workspace, means a monorepo: one config per
// package, and the sources of each package without one, checked with the standalone defaults. A root
// config that leaves workspace packages out, such as one excluding `packages`, is checked beside them.
export function workspaceTarget(values: WorkspaceOptions, positionals: readonly string[]): WorkspaceTarget | undefined {
  const directory = path.resolve(values.project ?? '.');
  const isDirectory = fs.statSync(directory, { throwIfNoEntry: false })?.isDirectory();
  if (positionals.length || !isDirectory) {
    if (values.workspace.length) throw new CliUsageError('--workspace needs a monorepo directory.');
    return undefined;
  }
  const { config: rootConfig, alone } = ownRootConfig(directory, values);
  if (alone) return undefined;
  const discovered = discoverWorkspaces(directory, values.workspace);
  const toCheck = workspacesToCheck(directory, rootConfig, discovered);
  if (!toCheck) return undefined;
  const { packages, withoutConfig, keepsSource, ownership } = toCheck;
  const inventory = workspaceFileInventory(directory, withoutConfig.length > 1);
  const selectedPackages: (WorkspacePackage | WorkspaceDirectory)[] = [...packages, ...withoutConfig];
  const selectedDirectories = [...discovered.packages, ...discovered.withoutConfig].map(({ directory }) => directory);
  const selected = selectedPackages.flatMap((workspace) => {
    if ('config' in workspace) return [workspace];
    const { configs, ...packageCoverage } = workspacePackageCoverage(
      workspace.directory,
      selectedDirectories,
      inventory,
    );
    const nestedProjects = configs.map((config) => ({
      name: `${workspace.name}/${path.basename(path.dirname(config))}`,
      directory: path.dirname(config),
      config,
    }));
    return [
      { ...workspace, ...packageCoverage, sources: packageCoverage.sources.filter(keepsSource) },
      ...nestedProjects,
    ];
  });
  const unchecked = selected.flatMap((workspace) =>
    'skippedSources' in workspace && workspace.skippedSources.length ? [workspace] : [],
  );
  const chosen = selected.filter((workspace) => 'config' in workspace || workspace.sources.length);
  // A root config the scan falls back to keeps its single-project notes.
  if (!rootConfig || chosen.length) reportUncheckedWorkspaces(unchecked, values.fix);
  if (!chosen.length) {
    if (values.workspace.length)
      throw new CliUsageError('--workspace found no workspace package with JavaScript or TypeScript.');
    return conventionalTarget(directory, values, rootConfig);
  }
  // The root joins as its folder, so its config reports only the files inside the chosen project.
  if (rootConfig) chosen.unshift({ name: '.', directory, config: directory });
  // A publishing root joins the scan when no --workspace selector narrows it.
  const root = values.workspace.length || rootConfig ? undefined : workspaceRootSources(directory, inventory);
  if (root) {
    if (values.fix) requireCompleteConfiglessSources(directory, root.skippedSources);
    noteConfiglessCoverage(directory, root.skippedSources);
    if (root.sources.length) chosen.unshift({ ...root, container: false });
  }
  return {
    directory,
    configs: chosen.flatMap((workspace) => ('config' in workspace ? [workspace.config] : [])),
    ...(ownership && { ownership }),
    skippedSources: rootConfig ? [] : sweepExclusions(unchecked, root?.skippedSources),
    standaloneFiles: chosen.flatMap((workspace) => ('sources' in workspace ? workspace.sources : [])),
    packages: chosen.map(({ name, directory: packageDirectory }) => ({
      name,
      directory: relativeToCwd(packageDirectory),
    })),
  };
}

export function relativeToCwd(target: string): string {
  return relativePosix(process.cwd(), target) || '.';
}
