import fs from 'node:fs';
import path from 'node:path';
import { noteUnreadable } from '../../shared/reporting/coverage-notes.js';
import { findPrismaSchemaFiles } from './prisma-schema.js';

interface PrismaDelegateInventory {
  delegatesByDirectory: Map<string, Map<string, string>>;
  delegatesByOwner: Map<string, Map<string, string>>;
}

interface PrismaOwnerInventory extends PrismaDelegateInventory {
  packagesByRepository: Map<string, string[]>;
  ownersBySourceDirectory: Map<string, ReadonlySet<string>>;
}

const SCHEMA_MODEL_BLOCK = /^[ \t]*(?:model|view)[ \t]+(\w+)[ \t]*\{/gm;
const unreadableConsequence = 'its Prisma schema models were skipped';
let inventory: PrismaOwnerInventory | undefined;

// Outside a scan nothing is cached: a module-level cache would never see a schema edit in a long-lived
// process.
function delegateInventory(): PrismaDelegateInventory {
  return inventory ?? { delegatesByDirectory: new Map(), delegatesByOwner: new Map() };
}

function withPrismaPackageInventory<Result>(scan: () => Result): Result {
  // A source scan can call several program and file analyzers. A direct program or file analysis
  // starts its own inventory.
  if (inventory) return scan();
  inventory = {
    packagesByRepository: new Map(),
    ownersBySourceDirectory: new Map(),
    delegatesByDirectory: new Map(),
    delegatesByOwner: new Map(),
  };
  try {
    return scan();
  } finally {
    inventory = undefined;
  }
}

function hasManifest(directory: string): boolean {
  return fs.existsSync(path.join(directory, 'package.json'));
}

function isRepositoryRoot(directory: string): boolean {
  return fs.existsSync(path.join(directory, '.git')) || fs.existsSync(path.join(directory, 'pnpm-workspace.yaml'));
}

function childDirectories(directory: string): string[] {
  try {
    return fs
      .readdirSync(directory, { withFileTypes: true })
      .filter((entry) => entry.isDirectory() && entry.name !== 'node_modules' && !entry.name.startsWith('.'))
      .map((entry) => path.join(directory, entry.name));
  } catch (error) {
    if (error instanceof Error) {
      noteUnreadable({ error, location: directory, consequence: unreadableConsequence });
    }
    return [];
  }
}

function repositoryPackages(root: string): string[] {
  const cached = inventory?.packagesByRepository.get(root);
  if (cached) return cached;
  const topLevel = childDirectories(root);
  const packages = [...topLevel, ...topLevel.flatMap(childDirectories)].filter(hasManifest);
  inventory?.packagesByRepository.set(root, packages);
  return packages;
}

// Client wrappers can live in the source's own package, an ancestor, or a nearby workspace
// package. The nearest repository marker bounds the search.
function schemaOwnerDirectories(sourceDirectory: string): ReadonlySet<string> {
  // Native and JS source filenames may use different separators on Windows.
  const directory = path.resolve(sourceDirectory);
  const cached = inventory?.ownersBySourceDirectory.get(directory);
  if (cached) return cached;
  const owners = new Set<string>();
  for (let current = directory; ; current = path.dirname(current)) {
    if (hasManifest(current)) owners.add(current);
    if (isRepositoryRoot(current)) {
      for (const workspacePackage of repositoryPackages(current)) owners.add(workspacePackage);
      break;
    }
    if (path.dirname(current) === current) break;
  }
  inventory?.ownersBySourceDirectory.set(directory, owners);
  return owners;
}

function readText(filename: string) {
  try {
    return fs.readFileSync(filename, 'utf8');
  } catch (error) {
    if (error instanceof Error) noteUnreadable({ error, location: filename, consequence: unreadableConsequence });
    return undefined;
  }
}

function ownerDelegates(owner: string): ReadonlyMap<string, string> {
  const { delegatesByOwner } = delegateInventory();
  let delegates = delegatesByOwner.get(owner);
  if (!delegates) {
    delegates = new Map<string, string>();
    for (const schemaFile of findPrismaSchemaFiles(owner)) {
      for (const [, modelName] of (readText(schemaFile) ?? '').matchAll(SCHEMA_MODEL_BLOCK)) {
        delegates.set(modelName[0].toLowerCase() + modelName.slice(1), modelName);
      }
    }
    delegatesByOwner.set(owner, delegates);
  }
  return delegates;
}

// Maps each client delegate property (`eventType`) to its model name (`EventType`).
function schemaDelegates(directory: string): ReadonlyMap<string, string> {
  const sourceDirectory = path.resolve(directory);
  const { delegatesByDirectory } = delegateInventory();
  let delegates = delegatesByDirectory.get(sourceDirectory);
  if (!delegates) {
    delegates = new Map<string, string>();
    for (const owner of schemaOwnerDirectories(sourceDirectory)) {
      for (const [delegate, modelName] of ownerDelegates(owner)) delegates.set(delegate, modelName);
    }
    delegatesByDirectory.set(sourceDirectory, delegates);
  }
  return delegates;
}

// Maps each client delegate property (`eventType`) to its model name (`EventType`) within the
// owning package of `fileName` (without pulling in sibling workspace packages).
function packageSchemaDelegates(fileName: string): ReadonlyMap<string, string> {
  const resolved = path.resolve(fileName);
  const marker = `${path.sep}node_modules${path.sep}`;
  const markerIndex = resolved.indexOf(marker);
  const start = markerIndex >= 0 ? resolved.slice(0, markerIndex) : path.dirname(resolved);
  for (let current = start; ; current = path.dirname(current)) {
    if (hasManifest(current)) return ownerDelegates(current);
    if (isRepositoryRoot(current) || path.dirname(current) === current) return ownerDelegates(start);
  }
}

export { packageSchemaDelegates, schemaDelegates, schemaOwnerDirectories, withPrismaPackageInventory };
