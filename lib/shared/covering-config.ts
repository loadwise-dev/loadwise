// Which tsconfig.json a folder is checked with, kept apart from workspace discovery so that finding packages does not
// read any config.
import fs from 'node:fs';
import path from 'node:path';
import { readTsconfig } from './tsconfig-reading.js';
import { isPathInsideOrEqual } from './system/path-inside.js';
import { CliUsageError } from './system/sentry.js';
import { isFile, projectConfigs } from './workspaces.js';

function isPackageRoot(directory: string): boolean {
  return isFile(path.join(directory, 'package.json')) || fs.existsSync(path.join(directory, '.git'));
}

function includesSourceUnder(files: readonly string[] | null, directory: string): boolean {
  return (files ?? []).some(
    (file) => /\.[cm]?[jt]sx?$/i.test(file) && !/\.d\.[cm]?ts$/i.test(file) && isPathInsideOrEqual(directory, file),
  );
}

// A folder inside a package is checked with the nearest ancestor config whose program includes
// files under it, searching no higher than the package or repository root. A folder that is itself
// that root has no ancestor config.
function coveringConfig(directory: string, dependencies?: string[]): string | undefined {
  let current = path.resolve(directory);
  while (!isPackageRoot(current)) {
    const parent = path.dirname(current);
    if (parent === current) return undefined;
    current = parent;
    for (const name of projectConfigs) {
      const candidate = path.join(current, name);
      // Creating or editing a nearer config can change which project covers the source folder.
      dependencies?.push(candidate);
      if (!isFile(candidate)) continue;
      const { files, extendedFiles } = readTsconfig(candidate);
      dependencies?.push(...extendedFiles);
      if (includesSourceUnder(files, directory)) return candidate;
    }
  }
  return undefined;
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

export { coveringConfig, resolveConfig };
