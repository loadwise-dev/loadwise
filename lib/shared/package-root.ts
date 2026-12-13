import fs from 'node:fs';
import path from 'node:path';

interface LoadwiseManifest {
  name: string;
  version: string;
  homepage: string;
  engines: { node: string };
}

// The build emits into dist/, but the manifest, polyglot rules, schema and vendored compiler stay at
// the package root, so they are found from the nearest folder above this module that has a
// package.json, both in a checkout and in node_modules/loadwise.
function findPackageRoot(directory: string): string {
  for (let folder = directory; ; folder = path.dirname(folder)) {
    if (fs.existsSync(path.join(folder, 'package.json'))) return folder;
    if (folder === path.dirname(folder)) throw new Error('No package.json above ' + directory);
  }
}

export const packageRoot = findPackageRoot(import.meta.dirname);

export function packagePath(...segments: string[]): string {
  return path.join(packageRoot, ...segments);
}

// The built CLI entry point, which every command that runs loadwise in a child process starts.
export const cliEntryPath = packagePath('dist/bin/loadwise.js');

export const packageManifest: LoadwiseManifest = JSON.parse(fs.readFileSync(packagePath('package.json'), 'utf8'));
