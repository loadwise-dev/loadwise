// Code actions and code lenses for the published findings of one file.
import { CodeActionKind } from 'vscode-languageserver';
import type { CodeAction, CodeActionParams, CodeLens, Command, Diagnostic, Range } from 'vscode-languageserver';
import { documentHash, samePosition } from './editor-document.js';
import { fileKey } from './workspace-paths.js';
import { canDismiss } from '../shared/system/can-dismiss.js';
import { bulkFixesFor, fixAllEdit, fixEdit, missingFolders } from './fix-edits.js';
import type { FixWorkspace } from './fix-edits.js';
import { currentIssueRange, mayHaveMovedToLine, type PublishedFinding, type WorkspaceFix } from './diagnostics.js';
import type { EditorDocument } from './editor-document.js';
import type { DismissalEntry } from './types/dismissal.js';

const commands = {
  scan: 'loadwise.scan',
  applyFix: 'loadwise.applyFix',
  applyAllFixes: 'loadwise.applyAllFixes',
  dismiss: 'loadwise.dismiss',
  showDismissed: 'loadwise.showDismissed',
  restoreDismissed: 'loadwise.restoreDismissed',
} as const;

const fixAllKind = CodeActionKind.SourceFixAll + '.loadwise';
const applyAllTitle = 'Apply all Loadwise fixes in this file';
const movedFixMessage = 'Save and rescan to verify the edit target for this moved finding.';

// `only` asks for a kind and everything below it, except that Loadwise fix-all answers only when it is
// named: a generic source.fixAll on save, often set up for a linter, must not apply Loadwise rewrites.
function kindRequested(only: readonly string[] | undefined, kind: string): boolean {
  if (kind === fixAllKind) return only?.includes(fixAllKind) === true;
  if (!only) return true;
  return only.some((requested) => kind === requested || kind.startsWith(requested + '.'));
}

// The lightbulb appears with the cursor anywhere on a flagged line, not only on the reported token.
function onLines(flagged: Range, range: Range): boolean {
  const endsBeforeLine = range.end.character === 0 && range.end.line > range.start.line;
  const lastSelectedLine = endsBeforeLine ? range.end.line - 1 : range.end.line;
  return flagged.start.line <= lastSelectedLine && flagged.end.line >= range.start.line;
}

function command(title: string, name: string, argument: WorkspaceFix | DismissalEntry | string): Command {
  return { title, command: name, arguments: [argument] };
}

function individualFixTitle(ruleId: string, fix: WorkspaceFix): string {
  return (fix.requiresExplicitSelection ? 'Review fix: ' : 'Apply fix: ') + ruleId;
}

function applyFixAction(entry: PublishedFinding, fix: WorkspaceFix, workspace: FixWorkspace): CodeAction {
  const title = individualFixTitle(entry.anchor.ruleId, fix);
  const action: CodeAction = {
    title,
    kind: CodeActionKind.QuickFix,
    diagnostics: [entry.diagnostic],
    isPreferred: !fix.requiresReview,
  };
  // Snapshot-bearing fixes read the project only when the user invokes the command.
  if (fix.sourceSnapshot) return { ...action, command: command(title, commands.applyFix, fix) };
  const shiftedLine = entry.diagnostic.range.start.line;
  let expectedRow: number | undefined;
  if (shiftedLine !== entry.anchor.line - 1) {
    const [change] = fix.changes;
    const relativeLine = change ? entry.anchor.line - change.line : -1;
    if (
      fix.changes.length !== 1 ||
      change.create ||
      workspace.keyOf(change.filename) !== workspace.keyOf(entry.filename) ||
      relativeLine < 0 ||
      relativeLine >= change.before.split(/\r?\n/).length
    ) {
      return { ...action, disabled: { reason: movedFixMessage } };
    }
    expectedRow = shiftedLine - relativeLine;
  }
  const result = fixEdit(fix, workspace, expectedRow);
  if (result.edit === undefined)
    action.disabled = { reason: expectedRow === undefined ? result.error : movedFixMessage };
  // The command handles individual confirmation and creates any missing parent folders.
  else if (fix.requiresExplicitSelection || missingFolders(result.createdFiles).length)
    action.command = command(title, commands.applyFix, fix);
  else action.edit = result.edit;
  return action;
}

function dismissAction(entry: PublishedFinding, title: string, dismissal: DismissalEntry): CodeAction {
  return {
    title,
    kind: CodeActionKind.QuickFix,
    diagnostics: [entry.diagnostic],
    command: command(title, commands.dismiss, dismissal),
  };
}

function quickFixes(
  entries: readonly PublishedFinding[],
  selected: readonly PublishedFinding[],
  uri: string,
  workspace: FixWorkspace,
): CodeAction[] {
  const actions: CodeAction[] = [];
  const fileWide = new Set<string>();
  for (const entry of selected) {
    const { fix, dismissal, ruleId } = entry.anchor;
    if (fix) actions.push(applyFixAction(entry, fix, workspace));
    if (!canDismiss(ruleId)) continue;
    actions.push(dismissAction(entry, 'Dismiss this finding (' + ruleId + ')', dismissal));
    if (fileWide.has(ruleId)) continue;
    fileWide.add(ruleId);
    actions.push(
      dismissAction(entry, 'Dismiss ' + ruleId + ' in this file', { file: dismissal.file, ruleId: dismissal.ruleId }),
    );
  }
  if (actions.length && !actions.some((action) => action.disabled) && bulkFixesFor(entries).eligible.length > 1) {
    actions.push({
      title: applyAllTitle,
      kind: CodeActionKind.QuickFix,
      command: command(applyAllTitle, commands.applyAllFixes, uri),
    });
  }
  return actions;
}

// Runs for "Fix All" and code actions on save, so it carries the edit itself instead of a command.
function fixAllActions(entries: readonly PublishedFinding[], uri: string, workspace: FixWorkspace): CodeAction[] {
  const { eligible } = bulkFixesFor(entries);
  if (!eligible.length) return [];
  const { edit, applied, createdFiles } = fixAllEdit(eligible, workspace);
  if (!applied) return [];
  if (missingFolders(createdFiles).length) {
    return [{ title: applyAllTitle, kind: fixAllKind, command: command(applyAllTitle, commands.applyAllFixes, uri) }];
  }
  return [{ title: applyAllTitle, kind: fixAllKind, edit }];
}

// Without diagnostics from the editor, a finding that unsaved edits moved is offered on its current
// line. One whose line changed stays on its published line, where its fix explains why it is disabled.
function entriesOnLines(
  entries: readonly PublishedFinding[],
  range: Range,
  workspace: FixWorkspace,
  root: string,
): PublishedFinding[] {
  const document = entries.length ? workspace.documentFor(entries[0].filename) : undefined;
  return entries.flatMap((entry) => {
    const current = (document && currentIssueRange(document, entry, root)) ?? entry.diagnostic.range;
    if (!onLines(current, range)) return [];
    return current === entry.diagnostic.range
      ? [entry]
      : [{ ...entry, diagnostic: { ...entry.diagnostic, range: current } }];
  });
}

function findingsForAction(
  entries: readonly PublishedFinding[],
  range: Range,
  diagnostics: readonly Diagnostic[],
  workspace: FixWorkspace,
  root: string,
): PublishedFinding[] {
  if (!diagnostics.length) return entriesOnLines(entries, range, workspace, root);
  const selected = new Map<PublishedFinding, PublishedFinding>();
  for (const diagnostic of diagnostics) {
    if (!onLines(diagnostic.range, range)) continue;
    const matches = entries.filter(
      ({ diagnostic: saved }) =>
        saved.source === diagnostic.source &&
        saved.code === diagnostic.code &&
        (diagnostic.data !== undefined ? diagnostic.data === saved.data : diagnostic.message === saved.message),
    );
    const candidates =
      diagnostic.data !== undefined
        ? matches
        : matches.filter(
            ({ diagnostic: saved }) =>
              samePosition(saved.range.start, diagnostic.range.start) &&
              samePosition(saved.range.end, diagnostic.range.end),
          );
    if (candidates.length !== 1) continue;
    const [entry] = candidates;
    // An edit can move one occurrence onto another's published range, even after the buffer is saved.
    if (matches.length > 1) {
      const document = workspace.documentFor(entry.filename);
      if (matches.some((other) => other !== entry && mayHaveMovedToLine(other, document, diagnostic.range.start.line)))
        continue;
    }
    selected.set(entry, { ...entry, diagnostic: { ...entry.diagnostic, range: diagnostic.range } });
  }
  return [...selected.values()];
}

function codeActions(
  entries: readonly PublishedFinding[],
  { range, context: { only, diagnostics }, textDocument: { uri } }: CodeActionParams,
  workspace: FixWorkspace,
  root: string,
): CodeAction[] {
  const actions: CodeAction[] = [];
  if (kindRequested(only, CodeActionKind.QuickFix)) {
    const selected = findingsForAction(entries, range, diagnostics, workspace, root);
    actions.push(...quickFixes(entries, selected, uri, workspace));
  }
  // Building the fix-all edit reads files, so it runs only when the editor asks for that kind.
  if (kindRequested(only, fixAllKind)) actions.push(...fixAllActions(entries, uri, workspace));
  return actions;
}

// Buttons above each fixable line provide the same individual fix commands as the code action menu.
// In an unsaved buffer they follow the flagged line, and disappear while its text differs.
function codeLenses(
  entries: readonly PublishedFinding[],
  uri: string,
  document: EditorDocument,
  root: string,
): CodeLens[] {
  const lenses: CodeLens[] = [];
  let hasStaleFix = false;
  for (const entry of entries) {
    const { anchor } = entry;
    if (!anchor.fix) continue;
    const current = currentIssueRange(document, entry, root);
    const expectedHash = anchor.fix.savedHashes?.[fileKey(entry.filename)];
    if (!current || (!document.isDirty && expectedHash !== undefined && expectedHash !== documentHash(document))) {
      hasStaleFix = true;
      continue;
    }
    const line = current.start.line;
    const range = { start: { line, character: 0 }, end: { line, character: 0 } };
    lenses.push({
      range,
      command: command(individualFixTitle(anchor.ruleId, anchor.fix), commands.applyFix, anchor.fix),
    });
    if (canDismiss(anchor.ruleId))
      lenses.push({ range, command: command('Dismiss', commands.dismiss, anchor.dismissal) });
  }
  // The command takes a URI, so it cannot be restricted to just the still-visible fixes.
  const bulkCount = hasStaleFix ? 0 : bulkFixesFor(entries).eligible.length;
  if (bulkCount > 1) {
    const title = 'Apply all ' + bulkCount + ' Loadwise fixes in this file';
    const top = { start: { line: 0, character: 0 }, end: { line: 0, character: 0 } };
    lenses.unshift({ range: top, command: command(title, commands.applyAllFixes, uri) });
  }
  return lenses;
}

export { codeActions, codeLenses, commands, fixAllKind };
