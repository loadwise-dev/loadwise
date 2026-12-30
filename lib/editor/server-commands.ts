// The workspace/executeCommand handlers. Arguments come back from the editor, so each one is checked
// again before it touches a file.
import fs from 'node:fs';
import path from 'node:path';
import { commands } from './actions.js';
import { bulkFixesFor, fixAllEdit, fixEdit, missingFolders, targetError } from './fix-edits.js';
import { isPathInside } from '../shared/system/path-inside.js';
import { fileKey, isRealPathInside, realPathChecker, samePathSpelling } from './workspace-paths.js';
import { editorSnapshotFileLimit, resolveSourceSnapshot } from '../shared/fix/fix-source-snapshot.js';
import { errorCode, errorMessage } from '../shared/system/error-code.js';
import { isRecord } from '../shared/system/is-record.js';
import type { WorkspaceEdit } from 'vscode-languageserver';
import type { FixEdit } from './fix-edits.js';
import type { FolderState, ServerContext } from './language-server.js';
import type { WorkspaceChange, WorkspaceFix } from './diagnostics.js';
import type { DismissalEntry, Dismissals } from './types/dismissal.js';
import { relativePosix } from '../shared/system/posix-path.js';

interface FolderDismissal {
  folder: FolderState;
  store: Dismissals;
  entry: DismissalEntry;
}

// A message request shows one button per entry, so long lists offer Restore all and the first few.
const maxRestoreButtons = 10;

function changeArgument(context: ServerContext, value: unknown): WorkspaceChange | undefined {
  if (!isRecord(value)) return;
  const { file, filename, line, before, after, create } = value;
  if (typeof file !== 'string' || typeof filename !== 'string' || !path.isAbsolute(filename)) return;
  if (typeof before !== 'string' || typeof after !== 'string') return;
  if (typeof line !== 'number' || !Number.isSafeInteger(line) || line < 1) return;
  const folder = context.folderFor(filename);
  if (!folder || !isRealPathInside(folder.root, filename)) return;
  return { file, filename, line, before, after, ...(create === true ? { create: true } : {}) };
}

function workspaceSnapshot(context: ServerContext, changes: readonly WorkspaceChange[], snapshot: unknown) {
  if (snapshot === undefined) return;
  // A parent folder can own the scan even when a nested folder owns the first edit.
  for (const folder of context.folders()) {
    const inside = realPathChecker(folder.root);
    if (!changes.every((change) => inside(change.filename))) continue;
    const resolved = resolveSourceSnapshot(
      snapshot,
      (file) => (path.isAbsolute(file) && inside(file) ? file : undefined),
      editorSnapshotFileLimit,
    );
    if (resolved) return resolved;
  }
}

function fixArgument(context: ServerContext, value: unknown): WorkspaceFix | undefined {
  if (!isRecord(value) || !Array.isArray(value.changes) || !value.changes.length) return;
  const changes: WorkspaceChange[] = [];
  for (const item of value.changes) {
    const change = changeArgument(context, item);
    if (!change) return;
    changes.push(change);
  }
  const sourceSnapshot = workspaceSnapshot(context, changes, value.sourceSnapshot);
  if (value.sourceSnapshot !== undefined && !sourceSnapshot) return;
  let savedHashes: Record<string, string> | undefined;
  if (value.savedHashes !== undefined) {
    if (!isRecord(value.savedHashes)) return;
    savedHashes = {};
    for (const change of changes) {
      if (change.create) continue;
      const key = fileKey(change.filename);
      const hash = value.savedHashes[key];
      if (typeof hash !== 'string') return;
      savedHashes[key] = hash;
    }
  }
  return {
    changes,
    ...(sourceSnapshot && { sourceSnapshot }),
    ...(savedHashes && { savedHashes }),
    note: typeof value.note === 'string' ? value.note : undefined,
    requiresReview: value.requiresReview === true || value.requiresExplicitSelection === true,
    ...(value.requiresExplicitSelection === true && { requiresExplicitSelection: true }),
  };
}

function dismissalArgument(context: ServerContext, value: unknown): FolderDismissal | undefined {
  if (!isRecord(value) || typeof value.file !== 'string' || typeof value.ruleId !== 'string') return;
  if (value.file.includes('\0') || !path.isAbsolute(value.file)) return;
  const folder = context.folderFor(value.file);
  if (!folder || !isPathInside(folder.root, value.file)) return;
  const entry: DismissalEntry = { file: value.file, ruleId: value.ruleId };
  if (typeof value.lineText === 'string') entry.lineText = value.lineText;
  if (typeof value.occurrence === 'string' && typeof value.lineText === 'string') entry.occurrence = value.occurrence;
  return { folder, entry, store: folder.dismissals };
}

// Returns the folders it made, so a rejected edit leaves none behind.
function makeFolders(folders: readonly string[]): string[] {
  const made: string[] = [];
  try {
    for (const folder of folders) {
      try {
        fs.mkdirSync(folder);
        made.push(folder);
      } catch (error) {
        if (errorCode(error) !== 'EEXIST') throw error;
      }
    }
  } catch (error) {
    removeEmptyFolders(made);
    throw error;
  }
  return made;
}

function removeEmptyFolders(folders: readonly string[]): void {
  for (const folder of folders.toReversed()) {
    try {
      fs.rmdirSync(folder);
    } catch {
      // The editor wrote into it after all; the folder stays with its files.
    }
  }
}

// Only a transactional editor guarantees a rollback; `undo` is an attempt. A failure at the first
// operation ran nothing before it, while a missing index says nothing either way.
function mayBePartlyApplied(context: ServerContext, edit: WorkspaceEdit, failedChange: number | undefined): boolean {
  const operations = edit.documentChanges?.length ?? Object.keys(edit.changes ?? {}).length;
  if (operations < 2 || failedChange === 0) return false;
  const createsFiles = edit.documentChanges?.some((change) => 'kind' in change) ?? false;
  const { failureHandling } = context.fixWorkspace();
  if (failureHandling === 'transactional') return false;
  return failureHandling !== 'textOnlyTransactional' || createsFiles;
}

async function applyEdit(context: ServerContext, plan: FixEdit, failure: string): Promise<boolean> {
  const { window } = context.connection;
  let made: string[];
  try {
    made = makeFolders(missingFolders(plan.createdFiles));
  } catch (error) {
    window.showWarningMessage(failure + ' ' + errorMessage(error));
    return false;
  }
  let result: { applied: boolean; failedChange?: number } = { applied: false };
  try {
    const error = targetError(plan, context.fixWorkspace());
    if (error) {
      window.showWarningMessage(error);
      return false;
    }
    result = await context.connection.workspace.applyEdit({ label: 'Loadwise', edit: plan.edit });
  } finally {
    if (!result.applied) removeEmptyFolders(made);
  }
  if (result.applied) return true;
  const partial = mayBePartlyApplied(context, plan.edit, result.failedChange)
    ? ' The editor may have kept changes made before the failure; undo them or check the files the fix names.'
    : '';
  window.showWarningMessage(failure + partial);
  return false;
}

async function applyFix(context: ServerContext, value: unknown): Promise<void> {
  const fix = fixArgument(context, value);
  const { window } = context.connection;
  if (!fix) return window.showWarningMessage('Loadwise could not read this fix.');
  if (fix.requiresExplicitSelection) {
    const apply = { title: 'Apply fix' };
    const choice = await window.showWarningMessage(fix.note ?? 'Review this Loadwise edit before applying it.', apply);
    if (choice?.title !== apply.title) return;
  }
  const result = fixEdit(fix, context.fixWorkspace());
  if (result.edit === undefined) return window.showWarningMessage(result.error);
  await applyEdit(context, result, 'Loadwise could not apply the fix.');
}

async function applyAllFixes(context: ServerContext, value: unknown): Promise<void> {
  const { window } = context.connection;
  const { eligible, reviewCount } = bulkFixesFor(typeof value === 'string' ? context.entriesFor(value) : []);
  if (!eligible.length && !reviewCount) return window.showInformationMessage('Loadwise has no fixes for this file.');
  const planned = fixAllEdit(eligible, context.fixWorkspace());
  if (planned.error) return window.showWarningMessage(planned.error);
  const { applied, skipped } = planned;
  if (applied && !(await applyEdit(context, planned, 'Loadwise could not apply the selected fixes.'))) return;
  const summary = 'Loadwise applied ' + applied + ' fix(es)';
  const reviewNote = reviewCount ? ' ' + reviewCount + ' fix(es) require individual review.' : '';
  if (!skipped) window.showInformationMessage(summary + '.' + reviewNote);
  else
    window.showWarningMessage(
      summary + '; skipped ' + skipped + ' stale, overlapping or existing-file fix(es).' + reviewNote,
    );
}

// A dismissal file that cannot be read or written is left alone, and the editor says why.
async function saveDismissals(context: ServerContext, save: () => Promise<void>): Promise<boolean> {
  try {
    await save();
    return true;
  } catch (error) {
    context.connection.window.showErrorMessage(
      'Loadwise could not update the dismissed findings: ' + errorMessage(error),
    );
    return false;
  }
}

async function dismiss(context: ServerContext, value: unknown): Promise<void> {
  const target = dismissalArgument(context, value);
  if (!target) return;
  if (await saveDismissals(context, () => target.folder.dismissals.add(target.entry))) context.republishAll();
}

function allDismissed(context: ServerContext): FolderDismissal[] {
  return [...context.dismissalStores()].flatMap(({ folder, store }) =>
    store.entries().map((entry) => ({ folder, store, entry })),
  );
}

async function restore(context: ServerContext, restored: readonly FolderDismissal[]): Promise<void> {
  let changed = false;
  for (const [store, items] of Map.groupBy(restored, (item) => item.store)) {
    if (!context.hasFolder(items[0].folder)) continue;
    if (await saveDismissals(context, () => store.remove(items.map((item) => item.entry)))) changed = true;
  }
  if (changed) context.republishAll();
}

function describe({ folder, entry }: FolderDismissal, index: number): string {
  const file = relativePosix(folder.root, entry.file);
  const line = typeof entry.lineText === 'string' ? entry.lineText || '(blank line)' : 'Whole file';
  return (
    index +
    1 +
    '. ' +
    entry.ruleId +
    ' — ' +
    file +
    ' — ' +
    line +
    (entry.occurrence && entry.occurrence !== '1/1' ? ' (' + entry.occurrence.split('#')[0] + ')' : '')
  );
}

async function showDismissed(context: ServerContext): Promise<void> {
  const { window } = context.connection;
  const dismissed = allDismissed(context);
  if (!dismissed.length) return window.showInformationMessage('No Loadwise findings are dismissed.');
  const restoreAll = { title: 'Restore all (' + dismissed.length + ')' };
  let offset = 0;
  for (;;) {
    const page = dismissed.slice(offset, offset + maxRestoreButtons);
    // Editors truncate long notifications, so each page lists only the entries its buttons restore.
    const message = ['Dismissed Loadwise findings:', ...page.map((item, index) => describe(item, offset + index))].join(
      '\n',
    );
    const restoreOne = page.map((_item, index) => ({ title: 'Restore ' + (offset + index + 1) }));
    const navButtons = [
      ...(offset > 0 ? [{ title: 'Previous' }] : []),
      ...(offset + maxRestoreButtons < dismissed.length ? [{ title: 'Next' }] : []),
    ];
    const picked = await window.showInformationMessage(message, restoreAll, ...restoreOne, ...navButtons);
    if (!picked) return;
    if (picked === restoreAll || picked.title === restoreAll.title) return restore(context, dismissed);
    if (picked.title === 'Next') {
      offset += maxRestoreButtons;
      continue;
    }
    if (picked.title === 'Previous') {
      offset = Math.max(0, offset - maxRestoreButtons);
      continue;
    }
    const index = restoreOne.findIndex((action) => action.title === picked.title);
    if (index !== -1) return restore(context, [dismissed[offset + index]]);
    return;
  }
}

// With a dismissal entry it restores that one; without arguments it restores every dismissal.
async function restoreDismissed(context: ServerContext, value: unknown): Promise<void> {
  if (value === undefined) return restore(context, allDismissed(context));
  const target = dismissalArgument(context, value);
  if (!target) return;
  const { file, ruleId, lineText, occurrence } = target.entry;
  const matching = allDismissed(context).filter(
    ({ entry }) =>
      entry.ruleId === ruleId &&
      entry.lineText === lineText &&
      entry.occurrence === occurrence &&
      samePathSpelling(entry.file, file),
  );
  if (matching.length) await restore(context, matching);
}

function runCommand(context: ServerContext, command: string, commandArguments: readonly unknown[]): Promise<void> {
  const [argument] = commandArguments;
  switch (command) {
    case commands.scan:
      return context.scanWorkspace();
    case commands.applyFix:
      return applyFix(context, argument);
    case commands.applyAllFixes:
      return applyAllFixes(context, argument);
    case commands.dismiss:
      return dismiss(context, argument);
    case commands.showDismissed:
      return showDismissed(context);
    case commands.restoreDismissed:
      return restoreDismissed(context, argument);
  }
  return Promise.reject(new Error('Unknown Loadwise command: ' + command));
}

export { runCommand };
