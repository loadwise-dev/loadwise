import fs from 'node:fs';
import path from 'node:path';
import { parseJsonFile } from '../shared/system/read-json.js';

const maxManifestBytes = 1 << 20;
let inventory: Map<string, unknown> | undefined;
// Counts scans, so a cache made by `createScanCache` drops what an earlier scan stored.
let scanGeneration = 0;

// Each synchronous scan gets its own view, including watch refreshes that reuse a compiler program.
function withManifestInventory<Result>(scan: () => Result): Result {
  if (inventory) return scan();
  inventory = new Map();
  scanGeneration++;
  try {
    return scan();
  } finally {
    inventory = undefined;
  }
}

// The scanned file is the evidence, so the result depends only on the files being scanned, not on Git state.
function readManifest(filename: string): unknown {
  if (path.basename(filename) !== 'package.json') return;
  try {
    const metadata = fs.statSync(filename);
    if (!metadata.isFile() || metadata.size > maxManifestBytes) return;
    return parseJsonFile(filename);
  } catch {
    // A missing, unreadable or invalid manifest provides no evidence about the runtime shape.
  }
}

function createManifestReader() {
  const manifests = inventory ?? new Map<string, unknown>();
  return (filename: string): unknown => {
    if (!manifests.has(filename)) manifests.set(filename, readManifest(filename));
    return manifests.get(filename);
  };
}

// Remembers a value per key for the rest of the current scan, such as a project config every source file reads.
// Outside a scan each call computes afresh, so the editor never serves a config the user has since changed.
function createScanCache<Value>(): (key: string, compute: () => Value) => Value {
  const entries = new Map<string, { value: Value }>();
  let generation = scanGeneration;
  return (key, compute) => {
    if (!inventory) return compute();
    if (generation !== scanGeneration) {
      entries.clear();
      generation = scanGeneration;
    }
    const entry = entries.get(key) ?? { value: compute() };
    entries.set(key, entry);
    return entry.value;
  };
}

export { createManifestReader, createScanCache, withManifestInventory };
