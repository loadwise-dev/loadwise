// `--staged` and `--changed-since <ref>` (which `--uncommitted` sets to HEAD) for every checker: the new-side
// line ranges git reports as changed. This module reads git output only; it never loads TypeScript, so an
// empty change set exits before the compiler loads.
import { runGit as spawnGit } from './system/git.js';
import { unquoteGitPath } from './system/git-paths.js';
import type { ChangedRanges, ChangeSelection, LineRange } from './types/changed-lines.js';

const hunkHeader = /^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@/;
const wholeFile: readonly LineRange[] = [[1, Infinity]];
const maximumDiffBytes = 256 * 1024 * 1024;
const gitTimeoutMs = 60_000;

interface ChangeReadOptions {
  /** Pathspecs that limit the diff and the untracked listing to the files a checker reads. */
  pathspecs: readonly string[];
  /** Keep a 100%-similarity rename with no changed lines, for checks about the file rather than its lines. */
  keepUnchangedRenames: boolean;
}

// Every git read here fails with the flag that asked for it, so the CLI error names the user's input.
function runGit(directory: string, args: readonly string[], flag: string): string {
  const result = spawnGit(directory, args, { useCwd: true, maxBuffer: maximumDiffBytes, timeoutMs: gitTimeoutMs });
  let reason: string | undefined;
  if (result.notFound) reason = 'git must be on PATH.';
  else if (result.error) reason = result.error.message;
  else if (result.status !== 0) reason = result.stderr.trim() || 'not a git repository?';
  if (reason !== undefined) throw new Error(`${flag} could not read git changes: ${reason}`);
  return result.stdout;
}

// Diff headers end a file's name with a tab when it contains spaces; a quoted name holds no raw tab.
function newSidePath(headerLine: string): string | undefined {
  const name = unquoteGitPath(headerLine.slice('+++ '.length).split('\t', 1)[0]);
  return name === '/dev/null' ? undefined : name.replace(/^b\//, '');
}

// Reads `git diff -U0` text into a map of file -> [start, end] line ranges on the new side. A hunk body
// can hold a line that looks like a `--- ` or `+++ ` header, so headers are only read before the first
// hunk. An added file counts as wholly changed; a file whose hunks only deleted lines is left out.
function parseChangedRanges(diffText: string): ChangedRanges {
  const changes: ChangedRanges = new Map();
  let inHeader = true;
  let addedFile = false;
  let currentFile: string | undefined;
  for (const line of diffText.split(/\r?\n/)) {
    if (line.startsWith('diff --git ')) {
      inHeader = true;
      addedFile = false;
      currentFile = undefined;
    } else if (inHeader && line === '--- /dev/null') {
      addedFile = true;
    } else if (inHeader && (line.startsWith('rename to ') || line.startsWith('copy to '))) {
      // A pure rename or copy has no new-side hunk; an empty list keeps its path for file-level checks.
      const destination = unquoteGitPath(line.slice(line.indexOf(' to ') + ' to '.length));
      if (destination && !changes.has(destination)) changes.set(destination, []);
    } else if (inHeader && line.startsWith('+++ ')) {
      currentFile = newSidePath(line);
      if (currentFile && addedFile) changes.set(currentFile, [...wholeFile]);
    } else if (line.startsWith('@@')) {
      inHeader = false;
      const match = hunkHeader.exec(line);
      if (!match || !currentFile || addedFile) continue;
      const start = Number(match[1]);
      const count = match[2] === undefined ? 1 : Number(match[2]);
      // A zero-length hunk only deleted lines; nothing on the new side changed.
      if (count === 0) continue;
      const range: LineRange = [start, start + count - 1];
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
// reads the index; `--changed-since` compares the working tree with the ref and counts untracked files as
// wholly changed, since `git diff` does not list them.
function readChangedRanges(
  directory: string,
  { staged = false, since }: ChangeSelection,
  { pathspecs, keepUnchangedRenames }: ChangeReadOptions,
): ChangedRanges {
  const flag = staged ? '--staged' : '--changed-since';
  const target = staged ? ['--cached'] : ['--end-of-options', validatedRef(since)];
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
      '--diff-filter=ACMR',
      '--relative',
      ...target,
      '--',
      ...pathspecs,
    ],
    flag,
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

function overlapsChangedRange(ranges: readonly LineRange[], firstLine: number, lastLine: number): boolean {
  return ranges.some(([start, end]) => firstLine <= end && lastLine >= start);
}

export { overlapsChangedRange, parseChangedRanges, readChangedRanges, runGit };
