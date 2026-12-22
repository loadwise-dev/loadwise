// Reads the repository's file listing and the blob ids Git already vouches for, so the scan cache can key a
// project by its inputs without hashing every unchanged file.
import { availableParallelism } from 'node:os';
import path from 'node:path';
import { hashWorkingTreeBatches, runGit } from '../system/git.js';
import { preflightWorkingTree } from '../system/git-inventory.js';

const gitListBuffer = 1 << 28;

function git(directory: string, gitArgs: readonly string[], input?: string): string | undefined {
  const run = runGit(directory, gitArgs, { input, maxBuffer: gitListBuffer });
  return run.status === 0 ? run.stdout : undefined;
}

// Checkers may read ancestor configs and repository-level files, so the whole repository is the
// input set. Undefined outside git, where no cache is used.
function gitFileListing(topLevel: string) {
  const preflight = preflightWorkingTree(topLevel);
  if (preflight !== undefined) {
    const parsed = parseFileListing(preflight);
    if (parsed) return parsed;
  }
  const listing = git(topLevel, ['ls-files', '-s', '-v', '-z', '--cached', '--others', '--exclude-standard']);
  return listing === undefined ? undefined : parseFileListing(listing);
}

function parseFileListing(
  listing: string,
): { names: Set<string>; tracked: Set<string>; indexed: string[] } | undefined {
  // Security uses tracked files even when identical working-tree bytes also exist untracked.
  const tracked = new Set<string>();
  const indexed: string[] = [];
  const paths: string[] = [];
  for (const entry of listing.split('\0')) {
    if (!entry) continue;
    if (entry[1] !== ' ') return undefined;
    if (entry[0] === '?') {
      paths.push(entry.slice(2));
      continue;
    }
    // Only tracked records have a stage header. Keep that snapshot for the clean-blob check.
    const separator = entry.indexOf('\t');
    if (separator < 0) return undefined;
    const name = entry.slice(separator + 1);
    indexed.push(entry);
    paths.push(name);
    tracked.add(name);
  }
  return { names: new Set(paths.sort((a, b) => (a < b ? -1 : a > b ? 1 : 0))), tracked, indexed };
}

// Git already compares its index with the working tree by stat data (and by content when timestamps are racy),
// so an ordinary tracked file it reports as unmodified is identified by its blob id without reading it again.
// Configs resolved by TypeScript, special modes and entries with assume-unchanged or skip-worktree flags still
// take the full path, because Git is not authoritative for them.
const indexedBlobEntry = /^H (100644|100755) ([0-9a-f]{40,64}) 0\t(.+)$/s;

// Clean filters, ident and re-encoding can hide local edits. Keep those files on the single-file path.
const contentConvertingAttributes = ['filter', 'ident', 'working-tree-encoding'];
const lineEndingAttributes = ['text', 'eol', 'crlf'];

type Conversions = { converted: Set<string>; lineEndingsMayConvert: boolean };

function convertedNames(topLevel: string, names: readonly string[]): Conversions | undefined {
  // --all omits unspecified attributes, avoiding six path copies per file on ordinary trees.
  const attributes = git(
    topLevel,
    ['--literal-pathspecs', 'check-attr', '-z', '--stdin', '--all'],
    names.map((name) => `${name}\0`).join(''),
  );
  if (attributes === undefined) return undefined;
  const converted = new Set<string>();
  let lineEndingsMayConvert = false;
  const fields = attributes.split('\0');
  if (fields.pop() !== '' || fields.length % 3 !== 0) return undefined;
  for (let index = 0; index < fields.length; index += 3) {
    const attribute = fields[index + 1];
    if (contentConvertingAttributes.includes(attribute)) converted.add(fields[index]);
    else if (lineEndingAttributes.includes(attribute)) lineEndingsMayConvert = true;
  }
  if (!lineEndingsMayConvert) {
    const autocrlf = git(topLevel, ['config', '--default', 'false', '--get', 'core.autocrlf']);
    if (autocrlf === undefined) return undefined;
    lineEndingsMayConvert = autocrlf.trim().toLowerCase() !== 'false';
  }
  return { converted, lineEndingsMayConvert };
}

// Pay the cost of another Git process only for large checkouts. Four readers
// kept disk throughput close to eight on the largest Windows corpus project.
const filesPerReader = 2048;
const maxReaders = 4;

// A clean index can represent multiple line endings. Hash the exact checkout
// bytes without applying filters or loading the indexed blobs.
async function workingTreeIds(topLevel: string, candidates: readonly string[]): Promise<Map<string, string>> {
  // --stdin-paths reads lines and treats a leading quote as a C-quoted name. Leave those to fileHash.
  const names = candidates.filter((name) => !/(?:^")|[\r\n]/.test(name));
  if (!names.length) return new Map();
  const readers = Math.max(1, Math.min(maxReaders, availableParallelism(), Math.floor(names.length / filesPerReader)));
  const batchSize = Math.ceil(names.length / readers);
  const inputs: string[] = [];
  for (let start = 0; start < names.length; start += batchSize)
    inputs.push(names.slice(start, start + batchSize).join('\n') + '\n');
  const outputs = await hashWorkingTreeBatches(topLevel, inputs, Math.floor(gitListBuffer / readers));
  if (!outputs) return new Map();
  const result = new Map<string, string>();
  for (const [batch, output] of outputs.entries()) {
    const hashes = output?.split(/\r?\n/);
    const first = batch * batchSize;
    const expected = Math.min(batchSize, names.length - first);
    if (!hashes || hashes.pop() !== '' || hashes.length !== expected) return new Map();
    for (const [index, digest] of hashes.entries()) {
      if (!/^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(digest)) return new Map();
      result.set(names[first + index], digest);
    }
  }
  return result;
}

async function unmodifiedBlobIds(topLevel: string, indexed: readonly string[]): Promise<Map<string, string>> {
  const blobIds = new Map<string, string>();
  if (indexed.length === 0) return blobIds;
  const modified = git(topLevel, ['diff-files', '--name-only', '-z']);
  // Staging between the two reads would pair an old blob id with a clean check of newer contents.
  const indexedAfter = git(topLevel, ['ls-files', '-s', '-v', '-z', '--cached']);
  if (modified === undefined || indexedAfter !== indexed.join('\0') + '\0') return blobIds;
  const modifiedNames = new Set(modified.split('\0'));
  const candidates: { name: string; blobId: string }[] = [];
  for (const entry of indexed) {
    const match = indexedBlobEntry.exec(entry);
    if (!match || /^0+$/.test(match[2])) continue;
    const name = match[3];
    if (modifiedNames.has(name) || /^[jt]sconfig(?:\..+)?\.json$/i.test(path.posix.basename(name))) continue;
    candidates.push({ name, blobId: match[2] });
  }
  if (candidates.length === 0) return blobIds;
  const conversions = convertedNames(
    topLevel,
    candidates.map(({ name }) => name),
  );
  if (conversions === undefined) return blobIds;
  if (conversions.lineEndingsMayConvert)
    return workingTreeIds(
      topLevel,
      candidates.map(({ name }) => name).filter((name) => !conversions.converted.has(name)),
    );
  for (const { name, blobId } of candidates) {
    if (!conversions.converted.has(name)) blobIds.set(name, blobId);
  }
  return blobIds;
}

export { git, gitFileListing, unmodifiedBlobIds };
