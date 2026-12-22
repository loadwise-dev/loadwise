// Which files can change what a Next.js config publishes: the next.config files of the package that owns a folder.
import fs from 'node:fs';
import path from 'node:path';

const nextConfigNames = ['next.config.js', 'next.config.mjs', 'next.config.ts', 'next.config.mts'];

// Adds every manifest it looks for to `dependencies`.
function owningDirectory(directory: string, dependencies: Set<string>): string | undefined {
  const manifest = path.join(directory, 'package.json');
  dependencies.add(manifest);
  const boundary = fs.lstatSync(manifest, { throwIfNoEntry: false });
  if (boundary) return boundary.isFile() ? directory : undefined;
  const parent = path.dirname(directory);
  if (parent === directory || fs.lstatSync(path.join(directory, '.git'), { throwIfNoEntry: false })) return undefined;
  return owningDirectory(parent, dependencies);
}

function nextEnvAncestorDependencies(directory: string): readonly string[] {
  const dependencies = new Set<string>();
  try {
    const owner = owningDirectory(path.resolve(directory), dependencies);
    if (owner) for (const name of nextConfigNames) dependencies.add(path.join(owner, name));
  } catch {
    // The watcher still observes ordinary directory events when ancestry cannot be resolved.
  }
  return [...dependencies];
}

export { nextEnvAncestorDependencies };
