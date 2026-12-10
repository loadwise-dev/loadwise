// Which packages make up Loadwise's own install, for the scan cache's key and its source watch.
import fs from 'node:fs';
import path from 'node:path';

// Captured before the wrappers replace it, so finding Loadwise's own packages is not itself watched.
const readUnwatched = fs.readFileSync;

type Manifest = { version?: unknown; dependencies?: object; optionalDependencies?: object; peerDependencies?: object };

function manifestOf(packageFolder: string): Manifest | undefined {
  try {
    const manifest: unknown = JSON.parse(readUnwatched(path.join(packageFolder, 'package.json'), 'utf8'));
    return manifest !== null && typeof manifest === 'object' ? manifest : undefined;
  } catch {
    // A package without a readable manifest adds no dependencies of its own.
    return undefined;
  }
}

function dependencyNames(packageFolder: string): string[] {
  const manifest = manifestOf(packageFolder);
  return Object.keys({ ...manifest?.dependencies, ...manifest?.optionalDependencies, ...manifest?.peerDependencies });
}

function installedPackage(from: string, name: string): string | undefined {
  for (let folder = from; ; folder = path.dirname(folder)) {
    try {
      return fs.realpathSync.native(path.join(folder, 'node_modules', name));
    } catch {
      if (path.dirname(folder) === folder) return undefined;
    }
  }
}

// Package managers can keep Loadwise's dependencies apart from it, as pnpm, hoisted and linked installs do. Only the
// packages Loadwise itself depends on count as its install; other packages beside them are not keyed.
function loadwisePackages(loadwiseRoot: string): string[] {
  const found = new Set<string>();
  const pending = [loadwiseRoot];
  for (let current = pending.pop(); current !== undefined; current = pending.pop()) {
    for (const name of dependencyNames(current)) {
      const located = installedPackage(current, name);
      if (located === undefined || found.has(located)) continue;
      found.add(located);
      pending.push(located);
    }
  }
  return [...found];
}

/** Where each of Loadwise's packages is installed and at which version, so replacing one changes the cache key. */
function loadwisePackageVersions(loadwiseRoot: string): string {
  return loadwisePackages(loadwiseRoot)
    .map((folder) => `${folder}\0${String(manifestOf(folder)?.version)}`)
    .sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))
    .join('\n');
}

export { loadwisePackages, loadwisePackageVersions };
