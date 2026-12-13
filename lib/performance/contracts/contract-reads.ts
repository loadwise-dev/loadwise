// Reads of contract documents for `rel contracts`: a working-tree read that refuses links, and a
// bounded cache shared across entry comparisons.
import fs from 'node:fs';
import path from 'node:path';
import { OpenApiSymlinkError } from './git-files.js';
import { isPathInsideOrEqual } from '../../shared/system/path-inside.js';
import type { ContractSide } from '../types/contract-findings.js';

function readProjectDocument(root: string, file: string) {
  const requested = path.join(root, file);
  if (fs.lstatSync(requested).isSymbolicLink()) throw new OpenApiSymlinkError(file);
  const actual = fs.realpathSync.native(requested);
  if (path.relative(requested, actual)) throw new OpenApiSymlinkError(file);
  if (!isPathInsideOrEqual(root, actual) || !fs.statSync(actual).isFile()) return null;
  return fs.readFileSync(actual, 'utf8');
}

// Cache small dependency snapshots across entry comparisons without retaining the entire project.
function cacheContractReads(read: (side: ContractSide, file: string) => string | null) {
  const documents = { old: new Map<string, string | null>(), new: new Map<string, string | null>() };
  const maxCachedCharacters = 4 * 1024 * 1024;
  const maxFilesPerSide = 256;
  let cachedCharacters = 0;
  // Texts read elsewhere, such as by a batched base read, are remembered under the same limits.
  const remember = (side: ContractSide, file: string, text: string | null) => {
    const snapshot = documents[side];
    const characters = text?.length ?? 0;
    if (snapshot.size < maxFilesPerSide && cachedCharacters + characters <= maxCachedCharacters) {
      snapshot.set(file, text);
      cachedCharacters += characters;
    }
  };
  const lookup = (side: ContractSide, file: string) => {
    const saved = documents[side].get(file);
    if (saved !== undefined) return saved;
    const text = read(side, file);
    remember(side, file, text);
    return text;
  };
  return Object.assign(lookup, { remember });
}

export { cacheContractReads, readProjectDocument };
