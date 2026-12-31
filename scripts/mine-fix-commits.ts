// Lists candidate bug-fix commits from a repository's history so recall can be measured against bugs that real
// projects fixed, rather than against labels sampled from Loadwise's own findings. Candidates still need manual triage.
import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { gitExecutable } from '../lib/shared/system/git.js';

export type Pillar = 'performance' | 'reliability' | 'maintainability' | 'security' | 'accessibility';

export interface RuleFamily {
  pillar: Pillar;
  patterns: string[];
}

export type RuleFamilyMap = Record<string, RuleFamily>;

export interface LineRange {
  start: number;
  end: number;
  // An insertion adds lines after `start` without removing any; the pre-fix side has no removed line there.
  kind: 'removed' | 'insertion';
}

export interface FileChange {
  file: string;
  ranges: LineRange[];
}

export interface CommitRecord {
  sha: string;
  parents: string[];
  subject: string;
  body: string;
  date: string;
}

export interface Candidate {
  fixCommit: string;
  commit: string;
  date: string;
  subject: string;
  families: string[];
  pillars: Pillar[];
  files: FileChange[];
}

export const defaultRuleFamilies: RuleFamilyMap = {
  'n-plus-one': {
    pillar: 'performance',
    patterns: ['\\bn\\s?\\+\\s?1\\b', '\\bin a loop\\b', '\\bper[- ]item quer', '\\bbatch(?:ed)? (?:quer|load|fetch)'],
  },
  'memory-leak': { pillar: 'performance', patterns: ['\\bmemory leak', '\\bleak(?:ing|s|ed)?\\b'] },
  'event-listener': {
    pillar: 'performance',
    patterns: ['\\bevent ?listener', '\\bremoveEventListener\\b', '\\bunsubscribe\\b', '\\bclearInterval\\b'],
  },
  timeout: {
    pillar: 'reliability',
    patterns: ['\\badd(?:ed|s)? (?:a )?timeout', '\\bmissing timeout', '\\bhang(?:s|ing)?\\b'],
  },
  'unhandled-rejection': {
    pillar: 'reliability',
    patterns: ['\\bunhandled (?:promise )?rejection', '\\bunhandled (?:promise|error|exception)'],
  },
  'missing-await': {
    pillar: 'reliability',
    patterns: [
      '\\bmissing await\\b',
      '\\badd(?:ed|s)? (?:missing )?await\\b',
      '\\bfloating promise',
      '\\bnot awaited\\b',
    ],
  },
  'rate-limit': { pillar: 'security', patterns: ['\\brate[- ]?limit'] },
  'path-traversal': { pillar: 'security', patterns: ['\\bpath traversal', '\\bdirectory traversal', '\\.\\./'] },
  'open-redirect': { pillar: 'security', patterns: ['\\bopen redirect'] },
  ssrf: { pillar: 'security', patterns: ['\\bssrf\\b', 'server[- ]side request forgery'] },
  csrf: { pillar: 'security', patterns: ['\\bcsrf\\b', '\\bxsrf\\b'] },
  xss: {
    pillar: 'security',
    patterns: ['\\bxss\\b', 'cross[- ]site scripting', '\\bescap(?:e|ing)\\b', '\\bsaniti[sz]'],
  },
  advisory: {
    pillar: 'security',
    patterns: ['\\bCVE-\\d{4}-\\d+', '\\bGHSA-[\\w-]+', '\\bsecurity (?:fix|issue|vulnerability)'],
  },
  accessibility: {
    pillar: 'accessibility',
    patterns: [
      '\\ba11y\\b',
      '\\baria\\b',
      '\\balt text\\b',
      '\\balt attribute',
      '\\baccessib',
      '\\bscreen ?reader',
      '\\blabel\\b',
    ],
  },
};

const SOURCE_EXTENSIONS = ['.js', '.jsx', '.mjs', '.cjs', '.ts', '.tsx', '.mts', '.cts', '.vue', '.svelte', '.html'];
const TEST_PATH_PATTERN =
  /(?:^|\/)(?:__tests__|__mocks__|tests?|e2e|fixtures?|spec)\/|\.(?:test|spec|e2e|stories)\.[cm]?[jt]sx?$|\.d\.ts$/i;
const GIT_TIMEOUT_MS = 5 * 60 * 1000;
const GIT_MAX_BUFFER = 512 * 1024 * 1024;
const FIELD_SEPARATOR = '\x1f';
const RECORD_SEPARATOR = '\x1e';

export function compileRuleFamilies(families: RuleFamilyMap): Map<string, RegExp[]> {
  return new Map(
    Object.entries(families).map(([name, family]) => [
      name,
      family.patterns.map((pattern) => new RegExp(pattern, 'i')),
    ]),
  );
}

export function classifyCommitMessage(message: string, compiled: Map<string, RegExp[]>): string[] {
  return [...compiled]
    .filter(([, patterns]) => patterns.some((pattern) => pattern.test(message)))
    .map(([name]) => name);
}

export function isSourcePath(file: string): boolean {
  const extension = path.posix.extname(file).toLowerCase();
  return SOURCE_EXTENSIONS.includes(extension) && !TEST_PATH_PATTERN.test(file);
}

const HUNK_HEADER = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@/;

function rangesFromHunk(lines: readonly string[], oldStart: number): LineRange[] {
  const ranges: LineRange[] = [];
  let oldLine = oldStart;
  let removedStart = 0;
  let insertionPending = false;
  const closeRemoved = () => {
    if (removedStart) ranges.push({ start: removedStart, end: oldLine - 1, kind: 'removed' });
    removedStart = 0;
  };
  for (const line of lines) {
    if (line.startsWith('-')) {
      if (!removedStart) removedStart = oldLine;
      oldLine++;
      continue;
    }
    if (line.startsWith('+')) {
      // An addition right after a removal is a replacement, already covered by the removed range.
      if (!removedStart && !insertionPending) {
        ranges.push({ start: Math.max(oldLine - 1, 1), end: Math.max(oldLine - 1, 1), kind: 'insertion' });
        insertionPending = true;
      }
      continue;
    }
    if (line.startsWith('\\')) continue;
    closeRemoved();
    insertionPending = false;
    oldLine++;
  }
  closeRemoved();
  return ranges;
}

// Parses `git diff` output and returns, per file, the line ranges of the pre-fix side that the fix removed or changed.
export function parseUnifiedDiff(diffText: string): FileChange[] {
  const changes: FileChange[] = [];
  let current: FileChange | undefined;
  let hunkLines: string[] = [];
  let hunkOldStart = 0;
  const flushHunk = () => {
    if (current && hunkOldStart) current.ranges.push(...rangesFromHunk(hunkLines, hunkOldStart));
    hunkLines = [];
    hunkOldStart = 0;
  };
  for (const line of diffText.split(/\r?\n/)) {
    if (line.startsWith('diff --git ')) {
      flushHunk();
      current = undefined;
      continue;
    }
    // Inside a hunk, "--- " and "+++ " are changed lines that begin with "-- " or "++ " (an SQL comment, say).
    // Every file starts with "diff --git", which ends the hunk, so file headers are only read outside one.
    if (!hunkOldStart && line.startsWith('--- ')) {
      // Git ends a header path that contains a space with a tab.
      const oldPath = line.slice(4).replace(/\t$/, '').replace(/^a\//, '');
      current = oldPath === '/dev/null' ? undefined : { file: oldPath, ranges: [] };
      if (current) changes.push(current);
      continue;
    }
    if (!hunkOldStart && line.startsWith('+++ ')) continue;
    const header = HUNK_HEADER.exec(line);
    if (header) {
      flushHunk();
      // A zero-length old side (`-12,0`) names the line before the insertion, so the first old line is one later.
      hunkOldStart = header[2] === '0' ? Number(header[1]) + 1 : Number(header[1]);
      continue;
    }
    if (hunkOldStart) hunkLines.push(line);
  }
  flushHunk();
  return changes.filter((change) => change.ranges.length > 0);
}

export function parseGitLog(output: string): CommitRecord[] {
  return output
    .split(RECORD_SEPARATOR)
    .map((record) => record.replace(/^\s+/, ''))
    .filter(Boolean)
    .map((record) => {
      const [sha, parents, date, subject, body = ''] = record.split(FIELD_SEPARATOR);
      return { sha, parents: parents.split(' ').filter(Boolean), date, subject, body: body.trim() };
    });
}

function git(repository: string, args: readonly string[]): string {
  const executable = gitExecutable(repository);
  if (executable === undefined) throw new Error('git was not found');
  return execFileSync(executable, ['-C', repository, ...args], {
    encoding: 'utf8',
    maxBuffer: GIT_MAX_BUFFER,
    timeout: GIT_TIMEOUT_MS,
    windowsHide: true,
  });
}

function sourceDiff(repository: string, commit: CommitRecord): FileChange[] {
  const diff = git(repository, ['diff', '--no-color', '--no-renames', '--unified=0', commit.parents[0], commit.sha]);
  return parseUnifiedDiff(diff).filter((change) => isSourcePath(change.file));
}

export function mineRepository(repository: string, since: string, families: RuleFamilyMap): Candidate[] {
  const compiled = compileRuleFamilies(families);
  const format = ['%H', '%P', '%cs', '%s', '%b'].join('%x1f') + '%x1e';
  const commits = parseGitLog(git(repository, ['log', '--no-merges', `--since=${since}`, `--format=${format}`]));
  const candidates: Candidate[] = [];
  for (const commit of commits) {
    if (commit.parents.length !== 1) continue;
    const matched = classifyCommitMessage(`${commit.subject}\n${commit.body}`, compiled);
    if (matched.length === 0) continue;
    const files = sourceDiff(repository, commit);
    if (files.length === 0) continue;
    const pillars = [...new Set(matched.map((name) => families[name].pillar))];
    candidates.push({
      fixCommit: commit.sha,
      commit: commit.parents[0],
      date: commit.date,
      subject: commit.subject,
      families: matched,
      pillars,
      files,
    });
  }
  return candidates;
}

function readOption(argv: readonly string[], name: string): string | undefined {
  const index = argv.indexOf(name);
  return index >= 0 ? argv[index + 1] : undefined;
}

function main(argv: readonly string[]): number {
  const repository = readOption(argv, '--repo');
  if (!repository) {
    process.stderr.write(
      'Usage: mine-fix-commits --repo <clone> [--since <date>] [--keywords <families.json>] [--out <file>]\n',
    );
    return 2;
  }
  const keywordsFile = readOption(argv, '--keywords');
  const families: RuleFamilyMap = keywordsFile
    ? JSON.parse(fs.readFileSync(keywordsFile, 'utf8'))
    : defaultRuleFamilies;
  const candidates = mineRepository(repository, readOption(argv, '--since') ?? '3 years ago', families);
  const json = `${JSON.stringify({ repository: path.resolve(repository), candidates }, null, 2)}\n`;
  const outFile = readOption(argv, '--out');
  if (outFile) fs.writeFileSync(outFile, json);
  else process.stdout.write(json);
  process.stderr.write(`${candidates.length} candidate fix commits\n`);
  return 0;
}

if (process.argv[1] && path.resolve(process.argv[1]) === import.meta.filename)
  process.exitCode = main(process.argv.slice(2));
