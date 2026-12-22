// Which tsconfig.json a folder is checked with, kept apart from workspace discovery so that finding packages does not
// read any config.
import fs from 'node:fs';
import path from 'node:path';
import { readTsconfig } from './tsconfig-reading.js';
import { isPathInsideOrEqual } from './system/path-inside.js';
import { CliUsageError } from './system/sentry.js';
import { isFile, projectConfig, projectConfigs } from './workspaces.js';

function isPackageRoot(directory: string): boolean {
  return isFile(path.join(directory, 'package.json')) || fs.existsSync(path.join(directory, '.git'));
}

function includesSourceUnder(config: string, directory: string): boolean {
  return (readTsconfig(config).files ?? []).some(
    (file) => /\.[cm]?[jt]sx?$/i.test(file) && !/\.d\.[cm]?ts$/i.test(file) && isPathInsideOrEqual(directory, file),
  );
}

// A folder inside a package is checked with the nearest ancestor config whose program includes
// files under it, searching no higher than the package or repository root. A folder that is itself
// that root has no ancestor config.
function coveringConfig(directory: string): string | undefined {
  let current = path.resolve(directory);
  while (!isPackageRoot(current)) {
    const parent = path.dirname(current);
    if (parent === current) return undefined;
    current = parent;
    const config = projectConfigs
      .map((name) => path.join(current, name))
      .find((candidate) => isFile(candidate) && includesSourceUnder(candidate, directory));
    if (config) return config;
  }
  return undefined;
}

// Empty changed-line scans still need project rule packs, even without a compiler program.
function sourceSettingsDirectory(project: string | undefined): string {
  const input = path.resolve(project ?? '.');
  if (isFile(input)) return path.dirname(input);
  const config = projectConfig(input) ?? coveringConfig(input);
  return config ? path.dirname(config) : input;
}

/** The config a `-p` input names: the file itself, the folder's own, or the ancestor's that covers the folder. */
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

export { coveringConfig, resolveConfig, sourceSettingsDirectory };
