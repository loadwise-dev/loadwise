import { constants } from 'node:fs';
import type { BigIntStats, Stats } from 'node:fs';
import fs from 'node:fs/promises';
import path from 'node:path';
import { findProjectRoot } from '../fix/history-store.js';
import { historyCandidates, pendingReviewStorage } from '../fix/fix-history.js';
import { isRecord } from '../system/is-record.js';
import type { HistoryStorage } from '../types/review-history.js';
import type { ReviewEvent } from '../types/review-event.js';

interface PendingReceipt {
  receipt: string;
  event: ReviewEvent & { directory: string };
}

const ignorableReceiptCodes = ['ENOENT', 'ELOOP', 'ENOTDIR'];

const maxReportBytes = 16 * 1024 * 1024;

async function savePendingReview(directory: string, document: string): Promise<string> {
  if (Buffer.byteLength(document) > maxReportBytes) throw new Error('Loadwise report exceeds the size limit.');
  const inbox = pendingReviewStorage(directory, true);
  const envelope = await fs.mkdtemp(path.join(inbox.directory, 'run-' + Date.now() + '-'));
  const temporary = path.join(envelope, 'writing');
  const receipt = path.join(envelope, 'report.json');
  try {
    await fs.writeFile(temporary, document, { flag: 'wx', mode: 0o600 });
    // Readers can enumerate the inbox while another terminal is writing the same project's report.
    await fs.rename(temporary, receipt);
  } catch (error) {
    await fs.rm(temporary, { force: true }).catch(() => {});
    await fs.rmdir(envelope).catch(() => {});
    throw error;
  }
  return receipt;
}

function isPrivate(stat: Stats | BigIntStats): boolean {
  return (
    !stat.isSymbolicLink() &&
    (!process.getuid || (Number(stat.uid) === process.getuid() && !(Number(stat.mode) & 0o077)))
  );
}

const receiptIdPattern = /^run-\d+-[a-zA-Z0-9]{6}$/;

// The agent can remove a reviewed receipt between enumeration and opening. Malformed data is
// ignored too.
function isIgnorableReceiptError(error: unknown): boolean {
  if (error instanceof SyntaxError) return true;
  return (
    error instanceof Error &&
    'code' in error &&
    typeof error.code === 'string' &&
    ignorableReceiptCodes.includes(error.code)
  );
}

function isReviewEvent(
  event: unknown,
): event is ReviewEvent & { command: 'check' | 'fix'; directory: string; report: Record<string, unknown> } {
  return (
    isRecord(event) &&
    event.version === 1 &&
    (event.command === 'check' || event.command === 'fix') &&
    typeof event.directory === 'string' &&
    !event.directory.includes('\0') &&
    path.isAbsolute(event.directory) &&
    !event.directory.split(process.platform === 'win32' ? /[\\/]/ : '/').includes('..') &&
    (event.cwd === undefined ||
      (typeof event.cwd === 'string' && !event.cwd.includes('\0') && path.isAbsolute(event.cwd))) &&
    isRecord(event.report)
  );
}

async function readReceipt(inbox: HistoryStorage, name: string): Promise<PendingReceipt | undefined> {
  const envelope = path.join(inbox.directory, name);
  const receipt = path.join(envelope, 'report.json');
  const parent = await fs.lstat(envelope);
  if (!parent.isDirectory() || !isPrivate(parent)) return;
  // Bigint stats keep NTFS file ids exact for the identity check below.
  const stat = await fs.lstat(receipt, { bigint: true });
  if (!stat.isFile() || !isPrivate(stat) || Number(stat.nlink) !== 1 || stat.size > maxReportBytes) return;
  const handle = await fs.open(receipt, constants.O_RDONLY | (constants.O_NOFOLLOW ?? 0));
  try {
    const opened = await handle.stat({ bigint: true });
    if (stat.ino !== opened.ino || stat.dev !== opened.dev) return;
    const event: unknown = JSON.parse(await handle.readFile('utf8'));
    if (!isReviewEvent(event)) return;
    const reportRoot = findProjectRoot(await fs.realpath(event.directory));
    // Workspace packages can share the repository inbox, but never cross a nested Git root.
    if (!historyCandidates(reportRoot).includes(inbox.root)) return;
    return { receipt, event };
  } finally {
    await handle.close();
  }
}

async function availableReceipt(inbox: HistoryStorage, name: string): Promise<PendingReceipt | undefined> {
  try {
    return await readReceipt(inbox, name);
  } catch (error) {
    if (!isIgnorableReceiptError(error)) throw error;
  }
}

async function pendingReviews(directory: string): Promise<string[]> {
  const receipts: string[] = [];
  for (const inbox of pendingReviewStorage(directory, false)) {
    for (const name of (await fs.readdir(inbox.directory)).sort()) {
      if (!receiptIdPattern.test(name)) continue;
      const entry = await availableReceipt(inbox, name);
      if (entry) receipts.push(entry.receipt);
    }
  }
  return receipts.sort((left, right) =>
    path.basename(path.dirname(left)).localeCompare(path.basename(path.dirname(right))),
  );
}

async function readPendingReview(directory: string, id: unknown): Promise<ReviewEvent | undefined> {
  if (typeof id !== 'string' || !receiptIdPattern.test(id)) return;
  for (const inbox of pendingReviewStorage(directory, false)) {
    const receipt = await availableReceipt(inbox, id);
    if (receipt) return receipt.event;
  }
}

export { savePendingReview, pendingReviews, readPendingReview, maxReportBytes, isReviewEvent };
