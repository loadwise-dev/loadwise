// `--staged` and `--changed-since <ref>` (which `--uncommitted` sets to HEAD) for every checker: the new-side
// line ranges git reports as changed. This module reads git output only; it never loads TypeScript, so an
// empty change set exits before the compiler loads.
import fs from 'node:fs';
import { isMarkupFile } from './frontend-detect.js';
import { runGit as spawnGit } from './system/git.js';
import type { GitResult } from './system/git.js';
import { unquoteGitPath } from './system/git-paths.js';
import { isSourceInput } from './system/source-input.js';
import { terminalSafe } from './system/terminal-safe.js';
import type { ChangedRanges, ChangeSelection, LineRange } from './types/changed-lines.js';

const hunkHeader = /^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@/;
const otherCheckedCode = /\.(?:prisma|py|go|java|cs|rs|php|rb|kts?|c|h|cc|cpp|cxx|hh|hpp|hxx)$/i;
const serverTemplate = /\.(?:ejs|eta|handlebars|hbs|jade|mustache|njk|nunjucks|pug)$/i;
const wholeFile: readonly LineRange[] = [[1, Infinity]];
const maximumDiffBytes = 256 * 1024 * 1024;
const gitTimeoutMs = 60_000;
const headRef = 'HEAD';

interface ChangeReadOptions {
  /** Pathspecs that limit the diff and the untracked listing to the files a checker reads. */
  pathspecs: readonly string[];
  /** Keep a 100%-similarity rename with no changed lines, for checks about the file rather than its lines. */
  keepUnchangedRenames: boolean;
}

const missingHistoryPattern =
  /bad revision|unknown revision|not a valid object name|invalid object name|bad object|ambiguous argument|no merge base|shallow/i;
const missingHistoryHint =
  'Fetch the ref and its history first (for example `git fetch origin main`); in GitHub Actions set `fetch-depth: 0` on actions/checkout.';
const noMergeBaseNoticedRefs = new Set<string>();

function failureReason(directory: string, result: GitResult): string | undefined {
  // With a working directory, a missing folder fails the spawn itself with the same ENOENT as a missing git.
  if (result.notFound) return fs.existsSync(directory) ? 'git must be on PATH.' : `directory not found: ${directory}`;
  if (result.error) return result.error.message;
  if (result.status === 0) return undefined;
  const reason = result.stderr.trim() || 'not a git repository?';
  return missingHistoryPattern.test(reason) ? `${reason} ${missingHistoryHint}` : reason;
}

function readGit(directory: string, args: readonly string[]): GitResult {
  return spawnGit(directory, args, { useCwd: true, maxBuffer: maximumDiffBytes, timeoutMs: gitTimeoutMs });
}

// Every git read here fails with the flag that asked for it, so the CLI error names the user's input.
function runGit(directory: string, args: readonly string[], flag: string, explain?: () => string | undefined): string {
  const result = readGit(directory, args);
  const reason = failureReason(directory, result);
  if (reason !== undefined) throw new Error(`${flag} could not read git changes: ${explain?.() ?? reason}`);
  return result.stdout;
}

// Git is asked by exit status, since its messages follow the user's language.
function unresolved(directory: string, revision: string): boolean {
  return readGit(directory, ['rev-parse', '--verify', '--quiet', revision]).status === 1;
}

// Why nothing can be compared before the first commit of a branch. HEAD alone still resolves where it names a
// commit the repository has lost, which is another problem.
function branchWithoutCommit(directory: string): string | undefined {
  if (!unresolved(directory, headRef)) return undefined;
  return 'the current branch has no commit yet. Make a first commit, or check the staged files with --staged.';
}

// Why a comparison with `ref` failed, when Git cannot find its commit or HEAD has none.
function missingCommit(directory: string, ref: string): string | undefined {
  const withoutCommit = branchWithoutCommit(directory);
  if (withoutCommit !== undefined) return withoutCommit;
  if (!unresolved(directory, `${ref}^{commit}`)) return undefined;
  return `Git cannot find the commit or branch \`${ref}\`. Check the name, or fetch it first (for example \`git fetch origin main\`); in GitHub Actions set \`fetch-depth: 0\` on actions/checkout.`;
}

// The commit the working tree is compared with: where the branch left `ref`, so lines the ref gained since
// then do not count as changed. Git exits 1 without output when the two share no history (a shallow clone or
// unrelated histories); the ref itself is then the best comparison left. Any other failure is reported.
function comparisonBase(directory: string, ref: string, flag: string): string {
  // `--uncommitted` compares with HEAD, which is its own merge base.
  if (ref === headRef) return headRef;
  const result = readGit(directory, ['merge-base', '--end-of-options', ref, 'HEAD']);
  const mergeBase = result.stdout.trim();
  if (result.ok && mergeBase) return mergeBase;
  if (result.status === 1 && !result.stderr.trim()) {
    if (!noMergeBaseNoticedRefs.has(ref)) {
      noMergeBaseNoticedRefs.add(ref);
      process.stderr.write(
        terminalSafe(`${flag}: no merge base between ${ref} and HEAD; comparing with ${ref} itself.`) + '\n',
      );
    }
    return ref;
  }
  const reason = missingCommit(directory, ref) ?? failureReason(directory, result) ?? 'no merge base found.';
  throw new Error(`${flag} could not read git changes: ${reason}`);
}

// Diff headers end a file's name with a tab when it contains spaces; a quoted name holds no raw tab.
function newSidePath(raw: string): string | undefined {
  const name = unquoteGitPath(raw.split('\t', 1)[0]);
  return name === '/dev/null' ? undefined : name.replace(/^b\//, '');
}

// A path can itself contain " and b/". The diff header repeats the two sides separated by a space.
function binaryNewSidePath(sides: string, diffHeader: string): string | undefined {
  if (sides.endsWith(' and /dev/null')) return;
  if (sides.startsWith('/dev/null and ')) return newSidePath(sides.slice('/dev/null and '.length));
  let destination: string | undefined;
  for (const separator of sides.matchAll(/ and (?="?b\/)/g)) {
    destination = sides.slice(separator.index + separator[0].length);
    if (sides.slice(0, separator.index) + ' ' + destination === diffHeader) break;
  }
  return destination && newSidePath(destination);
}

// The new-side path of `Binary files a/old and b/new differ`, where it names code. Git prints no hunks for UTF-16
// source or a file marked `-diff`, which the scan still reads; an image or another real binary stays left out.
function codeTakenForBinary(line: string, diffHeader: string, renameTarget?: string): string | undefined {
  if (!line.startsWith('Binary files ') || !line.endsWith(' differ')) return undefined;
  const file = renameTarget ?? binaryNewSidePath(line.slice('Binary files '.length, -' differ'.length), diffHeader);
  if (!file) return;
  return isSourceInput(file) || isMarkupFile(file) || serverTemplate.test(file) || otherCheckedCode.test(file)
    ? file
    : undefined;
}

// The new-side lines of a hunk header. A zero-length hunk only deleted lines; nothing on the new side changed.
function newSideRange(headerLine: string): LineRange | undefined {
  const match = hunkHeader.exec(headerLine);
  if (!match) return undefined;
  const start = Number(match[1]);
  const count = match[2] === undefined ? 1 : Number(match[2]);
  return count === 0 ? undefined : [start, start + count - 1];
}

// Reads `git diff -U0` text into a map of file -> [start, end] line ranges on the new side. A hunk body
// can hold a line that looks like a `--- ` or `+++ ` header, so headers are only read before the first
// hunk. An added file counts as wholly changed; a file whose hunks only deleted lines is left out.
function parseChangedRanges(diffText: string): ChangedRanges {
  const changes: ChangedRanges = new Map();
  let inHeader = true;
  let addedFile = false;
  let currentFile: string | undefined;
  let diffHeader = '';
  let renameTarget: string | undefined;
  for (const line of diffText.split(/\r?\n/)) {
    const binaryCode = inHeader ? codeTakenForBinary(line, diffHeader, renameTarget) : undefined;
    if (binaryCode) {
      changes.set(binaryCode, [...wholeFile]);
    } else if (line.startsWith('diff --git ')) {
      inHeader = true;
      addedFile = false;
      currentFile = undefined;
      diffHeader = line.slice('diff --git '.length);
      renameTarget = undefined;
    } else if (inHeader && (line === 'new file mode 120000' || line === 'new file mode 160000')) {
      // Type changes emit separate deletion and addition records. Only scan the new regular file.
      inHeader = false;
    } else if (inHeader && line === '--- /dev/null') {
      addedFile = true;
    } else if (inHeader && (line.startsWith('rename to ') || line.startsWith('copy to '))) {
      // A pure rename or copy has no new-side hunk; an empty list keeps its path for file-level checks.
      renameTarget = unquoteGitPath(line.slice(line.indexOf(' to ') + ' to '.length));
      if (renameTarget && !changes.has(renameTarget)) changes.set(renameTarget, []);
    } else if (inHeader && line.startsWith('+++ ')) {
      currentFile = newSidePath(line.slice('+++ '.length));
      if (currentFile && addedFile) changes.set(currentFile, [...wholeFile]);
    } else if (line.startsWith('@@')) {
      inHeader = false;
      const range = newSideRange(line);
      if (!range || !currentFile || addedFile) continue;
      const list = changes.get(currentFile);
      if (list) list.push(range);
      else changes.set(currentFile, [range]);
    }
  }
  return changes;
}

function validatedRef(since: string | undefined): string {
  if (since === undefined || since.length === 0 || since.startsWith('-')) {
    throw new Error('--changed-since needs a git ref such as origin/main; refs starting with "-" are rejected.');
  }
  return since;
}

// Returns a map of file -> changed new-side line ranges, with paths relative to `directory`. `--staged`
// reads the index; `--changed-since` compares the working tree with the merge base of the ref and HEAD and
// counts untracked files as wholly changed, since `git diff` does not list them.
function readChangedRanges(
  directory: string,
  { staged = false, since }: ChangeSelection,
  { pathspecs, keepUnchangedRenames }: ChangeReadOptions,
): ChangedRanges {
  const flag = staged ? '--staged' : '--changed-since';
  const target = staged ? ['--cached'] : ['--end-of-options', comparisonBase(directory, validatedRef(since), flag)];
  const diffText = runGit(
    directory,
    [
      '-c',
      'core.quotepath=false',
      '-c',
      'diff.noprefix=false',
      '-c',
      'diff.mnemonicPrefix=false',
      'diff',
      '-U0',
      // diff.interHunkContext would fuse nearby hunks and count the unchanged lines between them.
      '--inter-hunk-context=0',
      '--no-color',
      '--no-ext-diff',
      // A textconv filter would number lines of the converted text rather than of the file.
      '--no-textconv',
      '--src-prefix=a/',
      '--dst-prefix=b/',
      '--diff-filter=ACMRT',
      '--relative',
      ...target,
      '--',
      ...pathspecs,
    ],
    flag,
    // HEAD is compared with unchecked, so only its diff finds out that there is no commit yet.
    since === headRef ? () => branchWithoutCommit(directory) : undefined,
  );
  const changes = parseChangedRanges(diffText);
  if (!keepUnchangedRenames) {
    for (const [file, ranges] of changes) if (!ranges.length) changes.delete(file);
  }
  if (!staged) {
    const untracked = runGit(directory, ['ls-files', '--others', '--exclude-standard', '-z', '--', ...pathspecs], flag);
    for (const file of untracked.split('\0')) if (file) changes.set(file, [...wholeFile]);
  }
  return changes;
}

export { parseChangedRanges, readChangedRanges, runGit };
