import fs from 'node:fs';
import path from 'node:path';
import { normalizeSlashes } from '../../../shared/system/posix-path.js';
import { parseJsonFile } from '../../../shared/system/read-json.js';

const DEPENDENCY_FIELDS = ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies'];

interface SeoPackageInventory {
  roots: Map<string, string | undefined>;
  dependencies: Map<string, ReadonlySet<string>>;
  lastPath?: { fileName: string; scoped: string };
}

// Values a rule derives from project files, kept per scan so a later scan sees edits made in between.
type ScanMemo<Value> = WeakMap<SeoPackageInventory, Map<string, { value: Value }>>;

let inventory: SeoPackageInventory | undefined;

// Each scan gets one snapshot, including synchronous re-scans that use a changed package manifest.
function withSeoPackageInventory<Result>(scan: () => Result): Result {
  const previous = inventory;
  inventory = { roots: new Map(), dependencies: new Map() };
  try {
    return scan();
  } finally {
    inventory = previous;
  }
}

// The project analyzer already owns an inventory. A standalone file shares one just for its rules.
function withSeoFileInventory<Result>(scan: () => Result): Result {
  return inventory ? scan() : withSeoPackageInventory(scan);
}

/** The value computed once for `key` in the current scan; outside a scan it is computed on every call. */
function memoizeForScan<Value>(memo: ScanMemo<Value>, key: string, compute: () => Value): Value {
  if (!inventory) return compute();
  let values = memo.get(inventory);
  if (!values) {
    values = new Map();
    memo.set(inventory, values);
  }
  const cached = values.get(key);
  if (cached) return cached.value;
  const value = compute();
  values.set(key, { value });
  return value;
}

function nearestPackageRoot(directory: string): string | undefined {
  if (inventory?.roots.has(directory)) return inventory.roots.get(directory);
  const parent = path.dirname(directory);
  const root = fs.existsSync(path.join(directory, 'package.json'))
    ? directory
    : parent === directory
      ? undefined
      : nearestPackageRoot(parent);
  inventory?.roots.set(directory, root);
  return root;
}

// Route paths are relative to the package that owns each file rather than the workspace.
function packagePath(fileName: string): string {
  if (inventory?.lastPath?.fileName === fileName) return inventory.lastPath.scoped;
  const resolved = path.resolve(fileName);
  const root = nearestPackageRoot(path.dirname(resolved));
  const scoped = normalizeSlashes(root ? path.relative(root, resolved) : path.basename(resolved));
  if (inventory) inventory.lastPath = { fileName, scoped };
  return scoped;
}

function addDependencyField(names: Set<string>, section: unknown): void {
  if (!section || typeof section !== 'object') return;
  for (const name of Object.keys(section)) names.add(name);
}

function manifestDependencies(root: string): ReadonlySet<string> {
  const cached = inventory?.dependencies.get(root);
  if (cached) return cached;
  const names = new Set<string>();
  try {
    const manifestPath = path.join(root, 'package.json');
    if (fs.statSync(manifestPath).isFile()) {
      const manifest = parseJsonFile<Record<string, unknown>>(manifestPath);
      for (const field of DEPENDENCY_FIELDS) addDependencyField(names, manifest?.[field]);
    }
  } catch {
    // An unreadable manifest declares nothing.
  }
  inventory?.dependencies.set(root, names);
  return names;
}

export {
  manifestDependencies,
  memoizeForScan,
  nearestPackageRoot,
  packagePath,
  withSeoFileInventory,
  withSeoPackageInventory,
};
export type { ScanMemo };
