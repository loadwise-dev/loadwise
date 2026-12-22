// What changed since the comparison base, and the base's version of a file. Read-only git, no
// network.
import { git, mergeBaseSince } from '../../shared/system/git-merge-base.js';
import { gitBytes } from '../../shared/system/git.js';
import { listNonLinkFiles } from '../../shared/system/git-inventory.js';

class OpenApiSymlinkError extends Error {
  constructor(file: string) {
    super(`symbolic links are unsupported: ${file}`);
  }
}

function splitNul(output: string) {
  return output.split('\0').filter(Boolean);
}

// Changed paths under `cwd`, relative to it with forward slashes. Renames count as a removal plus
// an addition.
function changedSince(ref: string, cwd: string) {
  const { base } = mergeBaseSince(ref, cwd);
  const entries = splitNul(
    git(['diff', '--name-status', '-z', '--no-renames', '--relative', '--end-of-options', base, '--', '.'], cwd),
  );
  const changed = new Set<string>();
  const deleted = new Set<string>();
  for (let index = 0; index + 1 < entries.length; index += 2) {
    (entries[index] === 'D' ? deleted : changed).add(entries[index + 1]);
  }
  for (const file of splitNul(git(['ls-files', '--others', '--exclude-standard', '-z'], cwd))) {
    changed.add(file);
    deleted.delete(file);
  }
  return { base, changed, deleted };
}

// Every tracked or untracked, not ignored, file under `cwd`, except those Git records as symbolic links.
function listProjectFiles(cwd: string) {
  const files = listNonLinkFiles(cwd);
  if (!files) throw new Error(`Cannot list the files Git tracks under ${cwd}`);
  return files;
}

function listBaselineFiles(base: string, cwd: string): Set<string> {
  return new Set(splitNul(git(['ls-tree', '-r', '--name-only', '-z', base, '--', '.'], cwd)));
}

function trpcBaselineCandidates(base: string, cwd: string): string[] | undefined {
  // A proven factory traces to initTRPC from @trpc/server. Include escaped identifier spellings.
  try {
    const matched = git(
      [
        'grep',
        '-l',
        '-z',
        '-F',
        '-e',
        '@trpc/server',
        '-e',
        'initTRPC',
        '-e',
        '\\u',
        base,
        '--',
        '*.ts',
        ':(exclude,glob,icase)**/node_modules/**',
      ],
      cwd,
    );
    return splitNul(matched).map((match) => match.slice(base.length + 1));
  } catch (error) {
    // grep exits 1 for no matches. A Git failure must not be treated as proof of absence.
    if (error instanceof Error && 'status' in error && error.status === 1 && 'stderr' in error && error.stderr === '')
      return [];
  }
}

// The file's text at the base commit, or null when it did not exist there.
function readAtBase(base: string, file: string, cwd: string) {
  try {
    return git(['show', `${base}:./${file}`], cwd);
  } catch {
    return null;
  }
}

// One `git cat-file --batch` per chunk replaces a `git show` process per file; spawning git dominated
// changed-line scans of large repositories. Each text matches readAtBase, null for a missing file.
const batchReadChunk = 64;
const batchOutputLimit = 64 * 1024 * 1024;

function* readManyAtBase(base: string, files: readonly string[], cwd: string): Generator<[string, string | null]> {
  for (let start = 0; start < files.length; start += batchReadChunk) {
    const chunk = files.slice(start, start + batchReadChunk);
    const texts = batchBlobTexts(base, chunk, cwd);
    for (const [index, file] of chunk.entries()) {
      // null is the batch's answer that the file is missing at the base; only undefined needs `git show`.
      const text = texts?.[index];
      yield [file, text === undefined ? readAtBase(base, file, cwd) : text];
    }
  }
}

// Texts in request order. An entry is undefined where the batch cannot stand in for `git show` (a name with a
// line break, or an object other than a blob), and the whole result is undefined when git fails.
function batchBlobTexts(
  base: string,
  files: readonly string[],
  cwd: string,
): (string | null | undefined)[] | undefined {
  const requested = files.filter((file) => !/[\r\n]/.test(file));
  if (!requested.length) return files.map(() => undefined);
  const input = requested.map((file) => `${base}:./${file}\n`).join('');
  const output = gitBytes(cwd, ['cat-file', '--batch'], { input, useCwd: true, maxBuffer: batchOutputLimit });
  if (!output) return undefined;
  const texts = new Map<string, string | null | undefined>();
  let offset = 0;
  for (const file of requested) {
    const headerEnd = output.indexOf(0x0a, offset);
    if (headerEnd < 0) return undefined;
    const header = output.toString('utf8', offset, headerEnd);
    offset = headerEnd + 1;
    const object = /^[0-9a-f]+ (\w+) (\d+)$/.exec(header);
    if (!object) {
      texts.set(file, header.endsWith(' missing') ? null : undefined);
      continue;
    }
    const size = Number(object[2]);
    texts.set(file, object[1] === 'blob' ? output.toString('utf8', offset, offset + size) : undefined);
    offset += size + 1;
  }
  return files.map((file) => texts.get(file));
}

function readOpenApiAtBase(base: string, file: string, cwd: string) {
  const treeEntry = git(['--literal-pathspecs', 'ls-tree', '-z', base, '--', file], cwd);
  if (!treeEntry) return null;
  if (treeEntry.startsWith('120000 ')) throw new OpenApiSymlinkError(file);
  if (!/^100(?:644|755) blob /.test(treeEntry))
    throw new Error(`OpenAPI document is not a regular file at the base: ${file}`);
  try {
    return git(['show', `${base}:./${file}`], cwd);
  } catch (cause) {
    throw new Error(`could not read OpenAPI document at the base: ${file}`, { cause });
  }
}

function insideNodeModules(file: string) {
  return file.split('/').includes('node_modules');
}

export {
  OpenApiSymlinkError,
  changedSince,
  insideNodeModules,
  listBaselineFiles,
  listProjectFiles,
  readAtBase,
  readManyAtBase,
  readOpenApiAtBase,
  trpcBaselineCandidates,
};
