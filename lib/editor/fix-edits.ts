// Builds the workspace edits that apply scanner fixes. A fix stores the exact original lines, so it
// applies only where they still exist in the editor's buffer (or the saved file when it is not
// open); code changed since the scan refuses the fix instead of guessing. The edit goes through the
// editor, so undo restores the original code.
import fs from 'node:fs';
import path from 'node:path';
import { currentText, readBoundedFixText } from '../shared/fix/read-fix-text.js';
import {
  boundedSnapshotReader,
  sourceSnapshotMatches,
  staleSourceSnapshot,
} from '../shared/fix/fix-source-snapshot.js';
import { resolvedPathInside } from './workspace-paths.js';
import { errorMessage } from '../shared/system/error-code.js';
import { combineNamedImportAdditions, isChangeApplied, locateChange } from './apply-fix.js';
import type { CreateFile, Range, TextDocumentEdit, TextEdit, WorkspaceEdit } from 'vscode-languageserver';
import type { EditorDocument } from './editor-document.js';
import type { PublishedFinding, WorkspaceFix } from './diagnostics.js';

/** How the server reads files and names them for the editor. */
export interface FixWorkspace {
  /** The current workspace folder owning this path, if still open. */
  rootFor(filename: string): string | undefined;
  /** The open buffer or the saved file; undefined when the file does not exist. */
  documentFor(filename: string, diskFile?: string): EditorDocument | undefined;
  snapshotText?(filename: string, maximumBytes: number, diskFile?: string): string | undefined;
  uriFor(filename: string): string;
  /** A key that is equal for two spellings of one file. */
  keyOf(filename: string): string;
  /** Whether the editor accepts document changes with created files. */
  canCreateFiles: boolean;
  /** Whether the editor accepts `documentChanges`; otherwise the edit uses `changes`. */
  supportsDocumentChanges: boolean;
  /** What the editor does when one operation of an edit fails (`workspaceEdit.failureHandling`). */
  failureHandling: string | undefined;
}

interface CreateOperation {
  filename: string;
  diskFile: string;
  key: string;
  text: string;
  create: true;
}

interface ReplaceOperation {
  filename: string;
  key: string;
  version: number | null;
  text: string;
  before: string;
  create?: undefined;
  firstRow: number;
  lastRow: number;
  range: Range;
}

type FixOperation = CreateOperation | ReplaceOperation;

type FixPlan = { operations: FixOperation[]; error?: undefined } | { error: string; operations?: undefined };

/** A workspace edit, with the files it creates so their missing folders can be made first. */
export interface FixEdit {
  edit: WorkspaceEdit;
  createdFiles: string[];
  targets: ReadonlyMap<string, string>;
}

type FixEditResult = (FixEdit & { error?: undefined }) | { error: string; edit?: undefined };

/** The rows a fix already claimed in one file. */
interface ClaimedFile {
  created: boolean;
  rows: ReplaceOperation[];
}

const staleFixMessage = 'The code changed since the last scan. Save the file to rescan, then try again.';
const noCreateMessage = 'This editor cannot create files through the language server, so the fix was not applied.';
const overlappingChangesMessage = 'This fix changes the same lines twice, so it was not applied.';

function normalizeNewlines(text: string): string {
  return text.replaceAll('\r\n', '\n');
}

function planCreate(
  change: WorkspaceFix['changes'][number],
  workspace: FixWorkspace,
  diskFile: string,
): FixPlan | 'applied' {
  const existing = workspace.documentFor(change.filename, diskFile);
  // Never overwrite: the file may hold work written since the scan. The same content means it is
  // already applied.
  if (existing === undefined) {
    if (!workspace.canCreateFiles) return { error: noCreateMessage };
    return {
      operations: [
        {
          filename: change.filename,
          diskFile,
          key: workspace.keyOf(change.filename),
          create: true,
          text: change.after,
        },
      ],
    };
  }
  if (normalizeNewlines(existing.getText()) !== normalizeNewlines(change.after))
    return { error: change.file + ' already exists, so the fix was not applied.' };
  return 'applied';
}

const maxFixTextBytes = 4 * 1024 * 1024;
const byteOrderMark = /^\uFEFF/;

function mappedDirtyLine(savedText: string, liveLines: readonly string[], line: number): number | undefined {
  const savedLines = savedText.replace(byteOrderMark, '').split(/\r?\n/);
  let prefix = 0;
  let savedEnd = savedLines.length;
  let liveEnd = liveLines.length;
  while (prefix < savedEnd && prefix < liveEnd && savedLines[prefix] === liveLines[prefix]) prefix++;
  while (savedEnd > 0 && liveEnd > 0 && savedLines[savedEnd - 1] === liveLines[liveEnd - 1]) {
    savedEnd--;
    liveEnd--;
  }
  const overlap = savedLines.length === liveLines.length ? 0 : Math.max(0, prefix - Math.min(savedEnd, liveEnd));
  const mappedPrefix = prefix - overlap;
  const mappedSavedEnd = savedEnd + overlap;
  const mappedLiveEnd = liveEnd + overlap;
  const targetText = savedLines[line - 1];
  if (targetText === undefined) return;
  if (line <= mappedPrefix) {
    for (let i = mappedPrefix; i < mappedLiveEnd; i++) {
      if (liveLines[i] === targetText) return;
    }
    return line;
  }
  if (line > mappedSavedEnd) {
    for (let i = mappedPrefix; i < mappedSavedEnd; i++) {
      if (savedLines[i] === targetText) return;
    }
    return line + mappedLiveEnd - mappedSavedEnd;
  }
  return undefined;
}

function planReplace(
  change: WorkspaceFix['changes'][number],
  workspace: FixWorkspace,
  diskFile: string,
): FixPlan | 'applied' {
  const document = workspace.documentFor(change.filename, diskFile);
  if (!document) return { error: staleFixMessage };
  const text = document.getText();
  // Some clients expose the signature. Match scanner text without it but leave it outside the edit.
  const visibleMark = byteOrderMark.test(text);
  const lines = text.replace(byteOrderMark, '').split(/\r?\n/);
  if (change.line === 1) {
    change = {
      ...change,
      before: change.before.replace(byteOrderMark, ''),
      after: change.after.replace(byteOrderMark, ''),
    };
  }
  let targetLine = change.line;
  if (document.isDirty) {
    let savedText: string | undefined;
    try {
      savedText = readBoundedFixText(diskFile, maxFixTextBytes);
    } catch {
      return { error: staleFixMessage };
    }
    if (savedText === undefined) return { error: staleFixMessage };
    const mapped = mappedDirtyLine(savedText, lines, change.line);
    if (mapped === undefined) return { error: staleFixMessage };
    targetLine = mapped;
  }
  const row = locateChange(lines, { ...change, line: targetLine }, true);
  // The code moved or changed since the scan; applying the stored rewrite could clobber the new
  // code.
  if (row === -1) return { error: staleFixMessage };
  if (isChangeApplied(lines, row, change)) return 'applied';
  const lastRow = row + change.before.split(/\r?\n/).length - 1;
  const range = {
    start: { line: row, character: visibleMark && row === 0 ? 1 : 0 },
    end: { line: lastRow, character: lines[lastRow].length + (visibleMark && lastRow === 0 ? 1 : 0) },
  };
  const operation: ReplaceOperation = {
    filename: change.filename,
    key: workspace.keyOf(change.filename),
    version: document.version,
    firstRow: row,
    lastRow,
    range,
    text: change.after.split(/\r?\n/).join(document.eol),
    before: change.before,
  };
  return { operations: [operation] };
}

// Resolves every change of one fix against the current files. Any stale change, existing file to
// create or pair of changes to the same lines rejects the whole fix, so a multi-file fix applies
// all-or-nothing.
function planFix(fix: WorkspaceFix, workspace: FixWorkspace, targets: ReadonlyMap<string, string>): FixPlan {
  function snapshotPath(filename: string) {
    const root = workspace.rootFor(filename);
    return root && resolvedPathInside(root, filename);
  }
  function read(filename: string, maximumBytes: number) {
    const diskFile = targets.get(filename) ?? snapshotPath(filename);
    if (!diskFile) return;
    return workspace.snapshotText
      ? workspace.snapshotText(filename, maximumBytes, diskFile)
      : readBoundedFixText(diskFile, maximumBytes);
  }
  if (!sourceSnapshotMatches(fix.sourceSnapshot, boundedSnapshotReader(read), snapshotPath))
    return { error: staleSourceSnapshot };
  const operations: FixOperation[] = [];
  const claimed = new Map<string, ClaimedFile>();
  let alreadyApplied = 0;
  for (const change of fix.changes) {
    const diskFile = targets.get(change.filename);
    if (!diskFile) return { error: staleFixMessage };
    const plan = change.create ? planCreate(change, workspace, diskFile) : planReplace(change, workspace, diskFile);
    if (plan === 'applied') {
      alreadyApplied++;
      continue;
    }
    if (plan.operations === undefined) return plan;
    // Each change is planned against the unchanged file, so two of them on one line would both apply.
    if (plan.operations.some((operation) => overlaps(claimed, operation))) return { error: overlappingChangesMessage };
    for (const operation of plan.operations) claim(claimed, operation);
    operations.push(...plan.operations);
  }
  if (!operations.length && alreadyApplied) return { error: 'This fix is already applied.' };
  return { operations };
}

// New files come first. An editor that aborts on a failed operation keeps the ones before it, and a
// created file is easier to spot and delete than a half-rewritten existing one.
function documentChanges(
  operations: readonly FixOperation[],
  workspace: FixWorkspace,
): (TextDocumentEdit | CreateFile)[] {
  const changes: (TextDocumentEdit | CreateFile)[] = [];
  const editsByFile = new Map<string, TextEdit[]>();
  const ordered = [...operations.filter(({ create }) => create), ...operations.filter(({ create }) => !create)];
  for (const operation of ordered) {
    const uri = workspace.uriFor(operation.filename);
    if (operation.create) {
      changes.push({ kind: 'create', uri, options: { overwrite: false, ignoreIfExists: false } });
      const start = { line: 0, character: 0 };
      changes.push({
        textDocument: { uri, version: null },
        edits: [{ range: { start, end: start }, newText: operation.text }],
      });
      continue;
    }
    const edit = { range: operation.range, newText: operation.text };
    const edits = editsByFile.get(operation.key);
    if (edits) {
      edits.push(edit);
      continue;
    }
    const fileEdits = [edit];
    editsByFile.set(operation.key, fileEdits);
    changes.push({ textDocument: { uri, version: operation.version }, edits: fileEdits });
  }
  return changes;
}

function plainChanges(operations: readonly FixOperation[], workspace: FixWorkspace): Record<string, TextEdit[]> {
  const changes: Record<string, TextEdit[]> = {};
  for (const operation of operations) {
    if (operation.create) continue;
    const uri = workspace.uriFor(operation.filename);
    (changes[uri] ??= []).push({ range: operation.range, newText: operation.text });
  }
  return changes;
}

function workspaceEdit(
  operations: readonly FixOperation[],
  workspace: FixWorkspace,
  targets: ReadonlyMap<string, string>,
): FixEdit {
  const createdFiles = operations.flatMap((operation) => (operation.create ? [operation.diskFile] : []));
  if (workspace.supportsDocumentChanges) {
    return { edit: { documentChanges: documentChanges(operations, workspace) }, createdFiles, targets };
  }
  return { edit: { changes: plainChanges(operations, workspace) }, createdFiles, targets };
}

// The editor may supply a decoded buffer even if the original bytes cannot be saved as UTF-8.
function resolveTargets(fixes: readonly WorkspaceFix[], workspace: FixWorkspace): Map<string, string> | string {
  const targets = new Map<string, string>();
  const files = new Set(fixes.flatMap((fix) => fix.changes.map((change) => change.filename)));
  try {
    // A report can outlive a folder or a symlink target. Check each distinct path again before reading it.
    for (const file of files) {
      const root = workspace.rootFor(file);
      const target = root && resolvedPathInside(root, file);
      if (!target) return 'The fix target is outside the workspace. Rescan before applying the fix.';
      currentText(target);
      targets.set(file, target);
    }
    return targets;
  } catch (error) {
    return errorMessage(error);
  }
}

// Keep the editor's original URIs for unsaved buffers, but reject links that moved while planning.
function targetError({ targets }: FixEdit, workspace: FixWorkspace): string | undefined {
  for (const [filename, target] of targets) {
    const root = workspace.rootFor(filename);
    if (!root || resolvedPathInside(root, filename) !== target)
      return 'The fix target changed. Rescan before applying the fix.';
  }
}

/** The edit applying one fix, or why it cannot apply. */
function fixEdit(fix: WorkspaceFix, workspace: FixWorkspace, expectedRow?: number): FixEditResult {
  const targets = resolveTargets([fix], workspace);
  if (typeof targets === 'string') return { error: targets };
  const plan = planFix(fix, workspace, targets);
  if (plan.operations === undefined) return plan;
  if (expectedRow !== undefined) {
    const [operation] = plan.operations;
    if (plan.operations.length !== 1 || operation.create || operation.firstRow !== expectedRow)
      return { error: staleFixMessage };
  }
  const result = workspaceEdit(plan.operations, workspace, targets);
  const error = targetError(result, workspace);
  return error ? { error } : result;
}

function overlaps(claimed: ReadonlyMap<string, ClaimedFile>, operation: FixOperation): boolean {
  const taken = claimed.get(operation.key);
  if (!taken) return false;
  if (operation.create || taken.created) return true;
  return taken.rows.some(
    (previous) => operation.firstRow <= previous.lastRow && previous.firstRow <= operation.lastRow,
  );
}

function claim(claimed: Map<string, ClaimedFile>, operation: FixOperation): void {
  let taken = claimed.get(operation.key);
  if (!taken) {
    taken = { created: false, rows: [] };
    claimed.set(operation.key, taken);
  }
  if (operation.create) taken.created = true;
  else taken.rows.push(operation);
}

function sharedImport(claimed: ReadonlyMap<string, ClaimedFile>, operation: FixOperation) {
  if (operation.create || operation.firstRow !== operation.lastRow) return;
  const previous = claimed
    .get(operation.key)
    ?.rows.find(
      (row) =>
        row.firstRow === operation.firstRow && row.lastRow === operation.lastRow && row.before === operation.before,
    );
  if (!previous) return;
  const text = combineNamedImportAdditions(operation.before, previous.text, operation.text);
  if (text !== undefined) return { previous, text };
}

// Identical rewrites can come from several findings. Any request for review applies to the shared
// rewrite.
function bulkFixesFor(entries: readonly PublishedFinding[]): { eligible: WorkspaceFix[]; reviewCount: number } {
  const unique = new Map<string, WorkspaceFix>();
  for (const { anchor } of entries) {
    const fix = anchor.fix;
    if (!fix) continue;
    const key = JSON.stringify(fix.changes);
    if (!unique.has(key) || fix.requiresReview) unique.set(key, fix);
  }
  const eligible = [...unique.values()].filter((fix) => !fix.requiresReview);
  return { eligible, reviewCount: unique.size - eligible.length };
}

// Every applicable fix in one edit, so one undo reverts them all. Stale fixes, fixes that would
// create an existing file, and fixes overlapping an earlier one are skipped whole.
function fixAllEdit(
  fixes: readonly WorkspaceFix[],
  workspace: FixWorkspace,
): FixEdit & { applied: number; skipped: number; error?: string } {
  function rejected(error: string) {
    return { ...workspaceEdit([], workspace, new Map()), applied: 0, skipped: fixes.length, error };
  }
  const targets = resolveTargets(fixes, workspace);
  if (typeof targets === 'string') return rejected(targets);
  const claimed = new Map<string, ClaimedFile>();
  const operations: FixOperation[] = [];
  let applied = 0;
  for (const fix of fixes) {
    const plan = planFix(fix, workspace, targets);
    if (plan.operations === undefined) continue;
    const additions: FixOperation[] = [];
    const merged = new Map<ReplaceOperation, string>();
    for (const operation of plan.operations) {
      if (!overlaps(claimed, operation)) {
        additions.push(operation);
        continue;
      }
      const update = sharedImport(claimed, operation);
      if (!update) break;
      merged.set(update.previous, update.text);
    }
    // A later statement conflict must also discard the tentative import addition.
    if (additions.length + merged.size !== plan.operations.length) continue;
    for (const [previous, text] of merged) previous.text = text;
    for (const operation of additions) claim(claimed, operation);
    operations.push(...additions);
    applied++;
  }
  const result = workspaceEdit(operations, workspace, targets);
  const error = targetError(result, workspace);
  return error ? rejected(error) : { ...result, applied, skipped: fixes.length - applied };
}

// A workspace edit can create a file but not a folder, and editors differ on whether they make the
// missing ones, so the server makes them before it sends such an edit.
/** The folders of the new files that do not exist yet, outermost first. */
function missingFolders(createdFiles: readonly string[]): string[] {
  const missing = new Set<string>();
  for (const filename of createdFiles) {
    for (let folder = path.dirname(filename); !fs.existsSync(folder); folder = path.dirname(folder)) {
      if (path.dirname(folder) === folder) break;
      missing.add(folder);
    }
  }
  return [...missing].sort((left, right) => left.length - right.length);
}

export { bulkFixesFor, fixAllEdit, fixEdit, missingFolders, targetError };
