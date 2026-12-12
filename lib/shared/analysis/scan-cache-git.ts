// Reads the repository's file listing and the blob ids Git already vouches for, so the scan cache can key a
// project by its inputs without hashing every unchanged file.
import path from 'node:path';
import { runGit } from '../system/git.js';

const gitListBuffer = 1 << 28;

function git(directory: string, gitArgs: readonly string[], input?: string): string | undefined {
  const run = runGit(directory, gitArgs, { input, maxBuffer: gitListBuffer });
  return run.status === 0 ? run.stdout : undefined;
}

// Checkers may read ancestor configs and repository-level files, so the whole repository is the
// input set. Undefined outside git, where no cache is used.
function gitFileListing(topLevel: string): { names: Set<string>; tracked: Set<string>; indexed: string[] } | undefined {
  const listing = git(topLevel, ['ls-files', '-s', '-v', '-z', '--cached', '--others', '--exclude-standard']);
  if (listing === undefined) return undefined;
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

// A clean filter, ident or re-encoding can leave the blob id unchanged while the working-tree bytes differ,
// and a line-ending conversion makes the two differ by design. Those files must be hashed from disk, except a
// checkout whose only conversion is LF to CRLF (see crlfCheckouts).
const contentConvertingAttributes = ['filter', 'ident', 'working-tree-encoding'];
const lineEndingAttributes = ['text', 'eol', 'crlf'];

type Conversions = { converted: Set<string>; crlfCheckouts: Set<string> };

function convertedNames(topLevel: string, names: readonly string[]): Conversions | undefined {
  const attributes = git(
    topLevel,
    ['--literal-pathspecs', 'check-attr', '-z', '--stdin', ...contentConvertingAttributes, ...lineEndingAttributes],
    names.map((name) => `${name}\0`).join(''),
  );
  if (attributes === undefined) return undefined;
  const converted = new Set<string>();
  const crlfCheckouts = new Set<string>();
  let lineEndingsMayConvert = false;
  const fields = attributes.split('\0');
  for (let index = 0; index + 2 < fields.length; index += 3) {
    if (fields[index + 2] === 'unspecified') continue;
    if (contentConvertingAttributes.includes(fields[index + 1])) converted.add(fields[index]);
    else lineEndingsMayConvert = true;
  }
  // Line-ending conversion needs a text, eol or crlf attribute or core.autocrlf, all of which are metadata.
  // Only then is the per-file line-ending listing, which makes Git read every tracked file, worth running.
  // An unset key makes a plain --get exit 1, so --default keeps an unconfigured clone on the fast path.
  if (!lineEndingsMayConvert) {
    const autocrlf = git(topLevel, ['config', '--default', 'false', '--get', 'core.autocrlf']);
    if (autocrlf === undefined) return undefined;
    if (autocrlf.trim().toLowerCase() === 'false') return { converted, crlfCheckouts };
  }
  const endings = git(topLevel, ['ls-files', '--eol', '-z', '--cached']);
  if (endings === undefined) return undefined;
  for (const entry of endings.split('\0')) {
    const match = /^i\/(\S*)\s+w\/(\S*)\s+attr\/[^\t]*\t(.+)$/s.exec(entry);
    if (!match || converted.has(match[3])) continue;
    // Git classes a blob with any lone CR as -text, so i/lf has no CR at all, and w/crlf has every line ending as
    // CRLF. Git calling such a file unmodified means stripping its CRs gives the blob, so its bytes are exactly the
    // blob with each LF written as CRLF: the blob id and that class identify them without reading the file.
    if (match[1] === 'lf' && match[2] === 'crlf') crlfCheckouts.add(match[3]);
    // A -text file keeps equal classes even when only its CR or CRLF endings changed.
    else if (match[1] !== match[2] || match[1] === '-text') converted.add(match[3]);
  }
  return { converted, crlfCheckouts };
}

// Values are blob ids, suffixed with :crlf for a checkout that differs from its blob only by CRLF line endings.
function unmodifiedBlobIds(topLevel: string, indexed: readonly string[]): Map<string, string> {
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
  for (const { name, blobId } of candidates) {
    if (conversions.crlfCheckouts.has(name)) blobIds.set(name, `${blobId}:crlf`);
    else if (!conversions.converted.has(name)) blobIds.set(name, blobId);
  }
  return blobIds;
}

export { git, gitFileListing, unmodifiedBlobIds };
