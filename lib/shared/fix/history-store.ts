// Where review history lives and how its records are read. Kept free of the fix and agent command modules so the
// config loader can read remembered review verdicts without pulling the whole fix pipeline into every scan.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createHash } from 'node:crypto';
import type { HistoryStorage, ReviewOutcome } from '../types/review-history.js';
import { isTempRoot, realDirectory, safeExists } from '../project-root.js';
import { isRecord } from '../system/is-record.js';
import { snapshotRoot } from '../system/probe-snapshot.js';
import type { ReversalProof } from './fix-reversal-proof.js';

type ReversalState = 'applying' | 'applied' | 'reversing' | 'reversed';

/** One finding or outcome inside a stored history record. */
interface StoredEntry {
  id?: string;
  checker?: string;
  [detail: string]: unknown;
}

/** A history receipt and its public projection. */
interface HistoryRecord {
  at?: string;
  directory?: string;
  reversal?: ReversalProof;
  reversalId?: string;
  reversalState?: ReversalState;
  applied?: StoredEntry[];
  planned?: StoredEntry[];
  manual?: StoredEntry[];
  pendingReview?: StoredEntry[];
  alreadyApplied?: StoredEntry[];
  failed?: StoredEntry[];
  outcomes?: ReviewOutcome[];
}

const runFile = /^\d{13}-\d{20}-[0-9a-f-]{36}\.json$/;
const reviewFile = /^\d{13}-\d{20}-[0-9a-f-]{36}\.review\.json$/;
const pendingSuffix = '.pending';
// The original directory means the user explicitly enabled recording for manual CLI fixes.
const agentOnlySuffix = '.agent';
// Holds the receipts of `fix --record-reversal` runs outside an agent session in a project that never opted
// in, so a one-off reversal does not turn history on.
const reversalOnlySuffix = '.reversal';

// The nearest package.json or Git work-tree root. The repository is the outer boundary, and the home folder is never
// a project: some users keep a package.json there for personal npm tools. Real paths, because the start folder can
// be reached through a link or a Windows 8.3 short name.
function findProjectRoot(start: string): string {
  return snapshotRoot(start, () => walkToProjectRoot(start));
}

function walkToProjectRoot(start: string): string {
  const directory = path.resolve(start);
  const home = realDirectory(os.homedir());
  let configRoot: string | undefined;
  for (let candidate = directory; ; candidate = path.dirname(candidate)) {
    if (isTempRoot(candidate)) return configRoot ?? directory;
    if (realDirectory(candidate) === home) return configRoot ?? directory;
    if (safeExists(path.join(candidate, 'package.json')) || safeExists(path.join(candidate, '.git'))) return candidate;
    if (!configRoot && ['tsconfig.json', 'jsconfig.json'].some((name) => safeExists(path.join(candidate, name))))
      configRoot = candidate;
    if (path.dirname(candidate) === candidate) return configRoot ?? directory;
  }
}

function stateHome(): string {
  const home = os.homedir();
  const windows = process.platform === 'win32';
  const configured = windows ? process.env.LOCALAPPDATA : process.env.XDG_STATE_HOME;
  if (configured && path.isAbsolute(configured)) return configured;
  return windows ? path.join(home, 'AppData', 'Local') : path.join(home, '.local', 'state');
}

function within(root: string, target: string): boolean {
  const relative = path.relative(root, target);
  return relative !== '..' && !relative.startsWith('..' + path.sep) && !path.isAbsolute(relative);
}

function privateEntry(file: string, stat: fs.Stats | fs.BigIntStats): void {
  if (
    stat.isSymbolicLink() ||
    (process.getuid && (Number(stat.uid) !== process.getuid() || Number(stat.mode) & 0o077))
  ) {
    throw new Error('Expected a private, user-owned Loadwise history path: ' + file);
  }
}

// The folders from the project root up to the Git top level. Outside Git, or when the walk reaches the home folder
// (a dotfiles repository) or a folder holding the Loadwise state, only the project root: history there would sit
// inside the checkout it describes.
function historyCandidates(projectRoot: string): string[] {
  const home = realDirectory(os.homedir());
  const base = stateHome();
  const stateFolders = [base, realDirectory(base)].map((folder) => path.join(folder, 'loadwise'));
  const candidates: string[] = [];
  for (let current = projectRoot; ; current = path.dirname(current)) {
    if (current === home || stateFolders.some((folder) => within(current, folder))) return [projectRoot];
    candidates.push(current);
    if (fs.existsSync(path.join(current, '.git'))) return candidates;
    if (path.dirname(current) === current) return [projectRoot];
  }
}

// History belongs to the repository, so a fix run in a workspace package is recorded where `agent history` at the
// root reads it. New storage goes to the outermost candidate that already has history, then the Git top level.
// That write root comes first; the other candidates follow so reads still find history earlier releases stored
// per workspace package.
function historyRoots(project: string): string[] {
  const candidates = historyCandidates(fs.realpathSync.native(findProjectRoot(project)));
  const suffixes = ['', agentOnlySuffix, reversalOnlySuffix, pendingSuffix];
  const hasHistory = (directory: string) => suffixes.some((suffix) => storageAt(directory, false, suffix));
  const writeRoot = candidates.findLast(hasHistory) ?? candidates[candidates.length - 1];
  return [writeRoot, ...candidates.filter((candidate) => candidate !== writeRoot).reverse()];
}

// Creates, or opens, the store new history goes to.
function storage(project: string, suffix = ''): HistoryStorage {
  return storageAt(historyRoots(project)[0], true, suffix);
}

// Every existing store of this kind, the write root's first.
function existingStorages(project: string, suffix = ''): HistoryStorage[] {
  return historyRoots(project)
    .map((root) => storageAt(root, false, suffix))
    .filter(isHistoryStorage);
}

function storageAt(root: string, create: true, suffix?: string): HistoryStorage;
function storageAt(root: string, create: boolean, suffix?: string): HistoryStorage | undefined;
function storageAt(root: string, create: boolean, suffix = ''): HistoryStorage | undefined {
  const parts = ['loadwise', 'review-history', createHash('sha256').update(root).digest('hex') + suffix];
  const base = stateHome();
  const destination = path.join(base, ...parts);
  if (within(root, destination)) throw new Error('Loadwise review history must be outside the project.');
  if (create) fs.mkdirSync(base, { recursive: true, mode: 0o700 });
  const baseStat = fs.lstatSync(base, { throwIfNoEntry: false });
  if (!baseStat) return;
  if (baseStat.isSymbolicLink()) {
    const setting = process.platform === 'win32' ? 'LOCALAPPDATA' : 'XDG_STATE_HOME';
    throw new Error(
      `Linked Loadwise state base. Set ${setting} to an absolute user-owned state directory outside this project.`,
    );
  }
  if (!baseStat.isDirectory() || (process.getuid && (baseStat.uid !== process.getuid() || baseStat.mode & 0o022))) {
    throw new Error('Expected a user-owned local state directory: ' + base);
  }
  let directory = fs.realpathSync.native(base);
  if (within(root, path.join(directory, ...parts)))
    throw new Error('Loadwise review history must be outside the project.');
  for (const part of parts) {
    directory = path.join(directory, part);
    if (create) fs.mkdirSync(directory, { recursive: true, mode: 0o700 });
    const stat = fs.lstatSync(directory, { throwIfNoEntry: false });
    if (!stat) return;
    privateEntry(directory, stat);
    if (!stat.isDirectory()) throw new Error('Expected a review history directory: ' + directory);
  }
  return { root, directory };
}

function isHistoryStorage(history: HistoryStorage | undefined): history is HistoryStorage {
  return history !== undefined;
}

// The storages an opt-in or an agent session created; their existence means history is on.
function recordingHistory(project: string): HistoryStorage[] {
  return [...existingStorages(project), ...existingStorages(project, agentOnlySuffix)];
}

function readableHistory(project: string): HistoryStorage[] {
  return [...recordingHistory(project), ...existingStorages(project, reversalOnlySuffix)];
}

function parseReceipt(text: string, file: string): HistoryRecord {
  let parsed: unknown;
  try {
    parsed = JSON.parse(text);
  } catch {
    throw new Error('Invalid Loadwise history file: ' + file);
  }
  if (!isRecord(parsed)) throw new Error('Invalid Loadwise history file: ' + file);
  return parsed;
}

function readReceipt(directory: string, name: string): HistoryRecord {
  const file = path.join(directory, name);
  // Bigint stats keep NTFS file ids exact for the identity check below.
  const stat = fs.lstatSync(file, { bigint: true });
  privateEntry(file, stat);
  if (!stat.isFile() || Number(stat.nlink) !== 1) throw new Error('Invalid Loadwise history file: ' + file);
  const fd = fs.openSync(file, fs.constants.O_RDONLY | (fs.constants.O_NOFOLLOW ?? 0));
  try {
    const opened = fs.fstatSync(fd, { bigint: true });
    if (stat.dev !== opened.dev || stat.ino !== opened.ino)
      throw new Error('Review history changed while opening: ' + file);
    return parseReceipt(fs.readFileSync(fd, 'utf8'), file);
  } finally {
    fs.closeSync(fd);
  }
}

// Every record file matching the pattern, oldest first, so later decisions replace earlier ones.
function* storedRecords(
  histories: readonly HistoryStorage[],
  pattern: RegExp,
): Generator<{ name: string; receipt: HistoryRecord }> {
  const files = histories.flatMap(({ directory }) =>
    fs
      .readdirSync(directory)
      .filter((name: string) => pattern.test(name))
      .map((name: string) => ({ directory, name })),
  );
  for (const { directory, name } of files.sort((first, second) => first.name.localeCompare(second.name))) {
    yield { name, receipt: readReceipt(directory, name) };
  }
}

function reviewKey(outcome: Pick<ReviewOutcome, 'checker' | 'id'>): string {
  return outcome.checker + '/' + outcome.id;
}

function latestReviews(histories: readonly HistoryStorage[]): Map<string, ReviewOutcome> {
  const entries = new Map<string, ReviewOutcome>();
  for (const { receipt } of storedRecords(histories, reviewFile)) {
    for (const outcome of receipt.outcomes ?? []) entries.set(reviewKey(outcome), outcome);
  }
  return entries;
}

export {
  findProjectRoot,
  within,
  historyCandidates,
  storage,
  existingStorages,
  recordingHistory,
  readableHistory,
  readReceipt,
  storedRecords,
  reviewKey,
  latestReviews,
  runFile,
  reviewFile,
  pendingSuffix,
  agentOnlySuffix,
  reversalOnlySuffix,
};
export type { HistoryRecord, StoredEntry, ReversalState };
