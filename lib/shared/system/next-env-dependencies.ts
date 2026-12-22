// Which files can change what a Next.js config publishes: the next.config files of the package that owns a folder.
// The watcher asks here without loading the compiler.
import fs from 'node:fs';
import path from 'node:path';

const nextConfigNames = ['next.config.js', 'next.config.mjs', 'next.config.ts', 'next.config.mts'];

interface Inventory {
  keys: Map<string, ReadonlySet<string>>;
  owners: Map<string, string | undefined>;
  dependencies?: Set<string>;
}

function owningDirectory(directory: string, state?: Inventory): string | undefined {
  if (state?.owners.has(directory)) return state.owners.get(directory);
  const manifest = path.join(directory, 'package.json');
  state?.dependencies?.add(manifest);
  const boundary = fs.lstatSync(manifest, { throwIfNoEntry: false });
  const parent = path.dirname(directory);
  const owner = boundary
    ? boundary.isFile()
      ? directory
      : undefined
    : parent === directory || fs.lstatSync(path.join(directory, '.git'), { throwIfNoEntry: false })
      ? undefined
      : owningDirectory(parent, state);
  state?.owners.set(directory, owner);
  return owner;
}

function nextEnvAncestorDependencies(directory: string): readonly string[] {
  const dependencies = new Set<string>();
  try {
    const owner = owningDirectory(path.resolve(directory), { owners: new Map(), keys: new Map(), dependencies });
    if (owner) for (const name of nextConfigNames) dependencies.add(path.join(owner, name));
  } catch {
    // The watcher still observes ordinary directory events when ancestry cannot be resolved.
  }
  return [...dependencies];
}

export { nextConfigNames, nextEnvAncestorDependencies, owningDirectory };
export type { Inventory };
