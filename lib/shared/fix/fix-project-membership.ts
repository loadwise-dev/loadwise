import fs from 'node:fs';
import path from 'node:path';
import { createHash } from 'node:crypto';
import { readBoundedFixText } from './read-fix-text.js';

const inventoryEntryLimit = 16_384;
const inventoryConfigByteLimit = 1024 * 1024;
const sourceFile = /\.[cm]?[jt]sx?$/i;
const configFile = /^(?:package\.json|(?:ts|js)config(?:[.-].*)?\.jsonc?)$/i;
const ignoredFolders = new Set(['.git', 'node_modules']);

function isProjectConfigurationFile(file: string): boolean {
  return configFile.test(path.basename(file)) || /\.d\.[cm]?ts$/i.test(file);
}

function isProjectMembershipFile(file: string): boolean {
  return sourceFile.test(file) || isProjectConfigurationFile(file);
}

type DirectoryEntries = { files: string[]; directories: string[] };

function projectInventory(root: string, storeDirectories = false) {
  const directories = new Map<string, DirectoryEntries>();
  const entries: string[] = [];
  let remaining = inventoryEntryLimit;
  let configBytes = inventoryConfigByteLimit;
  function record(filename: string): boolean {
    const relative = path.relative(root, filename);
    if (!isProjectConfigurationFile(filename)) {
      entries.push(relative);
      return true;
    }
    const text = readBoundedFixText(filename, configBytes);
    if (text === undefined) return false;
    configBytes -= Buffer.byteLength(text);
    entries.push(relative + ':' + createHash('sha256').update(text).digest('hex'));
    return true;
  }
  function visit(directory: string): boolean {
    const listing = fs.opendirSync(directory);
    const contents: DirectoryEntries | undefined = storeDirectories ? { files: [], directories: [] } : undefined;
    if (contents) directories.set(path.resolve(directory), contents);
    try {
      for (let entry = listing.readSync(); entry; entry = listing.readSync()) {
        if (--remaining < 0) return false;
        if (ignoredFolders.has(entry.name.toLowerCase())) continue;
        const filename = path.join(directory, entry.name);
        if (entry.isDirectory()) {
          contents?.directories.push(entry.name);
          if (!visit(filename)) return false;
        } else if (entry.isFile()) {
          contents?.files.push(entry.name);
        }
        // A link can admit source from outside the inventory or conceal new entries.
        if (entry.isSymbolicLink()) return false;
        if (entry.isFile() && isProjectMembershipFile(entry.name) && !record(filename)) return false;
      }
      return true;
    } finally {
      listing.closeSync();
    }
  }
  try {
    if (visit(root)) {
      const hash = createHash('sha256')
        .update(JSON.stringify(entries.sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))))
        .digest('hex');
      return { hash, directories };
    }
  } catch {
    // A disappearing or unreadable entry leaves the inventory unverified.
  }
}

function projectMembership(root: string): string | undefined {
  return projectInventory(root)?.hash;
}

export { isProjectConfigurationFile, isProjectMembershipFile, projectInventory, projectMembership };
export type { DirectoryEntries };
