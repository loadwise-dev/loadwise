// Turns checker reports into language server diagnostics and hovers. Each published diagnostic keeps
// an anchor with what the code actions, code lenses and hovers need: the reported site, the
// scanner's fix and the dismissal entry.
import { createHash } from 'node:crypto';
import { pathToFileURL } from 'node:url';
import { DiagnosticSeverity } from 'vscode-languageserver';
import type { Diagnostic, DiagnosticRelatedInformation, Position, Range } from 'vscode-languageserver';
import { exampleFor as reliabilityExample } from './reliability-examples.js';
import { exampleFor as maintainabilityExample } from './maintainability-examples.js';
import { exampleFor as securityExample } from './security-examples.js';
import { exampleFor as accessibilityExample } from './accessibility-examples.js';
import { getFindingComparison } from './finding-comparison.js';
import { applyChangesToText } from './apply-fix.js';
import {
  alignEditorLines,
  documentHash,
  isLocatedSite,
  rangeContains,
  readDiskDocument,
  samePosition,
  validateRange,
  wordRangeAt,
} from './editor-document.js';
import { fileKey, insideRoot, isRealPathInside, realPathChecker } from './workspace-paths.js';
import { editorSnapshotFileLimit, resolveSourceSnapshot } from '../shared/fix/fix-source-snapshot.js';
import { canDismiss } from '../shared/system/can-dismiss.js';
import { syntaxBatch } from '../shared/system/syntax-engine.js';
import { ruleDocUrl } from '../shared/reporting/rule-docs.js';
import { hoverMarkdown, readable } from './hover-markdown.js';
import type { EditorDocument, LocatedSite } from './editor-document.js';
import type { Finding, FindingFix } from '../shared/types.js';
import type { Comparison, CodeComparison } from './types/comparison.js';
import type { DismissalEntry } from './types/dismissal.js';
import type { FixExample } from './types/fix-example.js';
import type { WorkspaceChange, WorkspaceFix } from './types/workspace-fix.js';
export type { WorkspaceChange, WorkspaceFix } from './types/workspace-fix.js';

/** What the server remembers of a published finding. */
interface DiagnosticAnchor {
  source: string;
  ruleId: string;
  line: number;
  column: number;
  message: string;
  suggestion: unknown;
  comparison: unknown;
  fix: WorkspaceFix | undefined;
  suggestedRecipe?: string;
  dismissal: DismissalEntry;
}

/** A diagnostic as sent to the editor, with the file it belongs to and its anchor. */
export interface PublishedFinding {
  filename: string;
  uri: string;
  diagnostic: Diagnostic;
  anchor: DiagnosticAnchor;
}

interface PublishOptions {
  logError?(message: string): void;
  isDismissed?(entry: DismissalEntry): boolean;
  /** The loadwise.severity setting: one level for every finding, or 'default'. */
  severity?: string;
  /** Resolves loadwise.severity for a specific file when nested workspace folders override it. */
  severityFor?(filename: string): string | undefined;
  /** The open buffer or the file on disk; undefined when the file does not exist. */
  documentFor(filename: string): EditorDocument | undefined;
  /** Reads the current saved text once when assigning new report sites to a dirty buffer. */
  savedDocumentFor?(filename: string): EditorDocument | undefined;
  /** The URI the editor uses for a file, so an open buffer gets its own diagnostics. */
  uriFor?(filename: string): string;
}

interface FileLocation {
  filename: string;
  uri: string;
  range: Range;
  original?: SavedSource;
}

const maintainabilitySource = 'loadwise maint';
const severityNames: Readonly<Record<string, DiagnosticSeverity>> = {
  error: DiagnosticSeverity.Error,
  warning: DiagnosticSeverity.Warning,
  information: DiagnosticSeverity.Information,
  hint: DiagnosticSeverity.Hint,
};
const polyglotLanguages = new Set(['python', 'go', 'java', 'csharp', 'rust', 'php', 'ruby', 'kotlin', 'c', 'cpp']);

const contracts = new Set([
  'pg-transaction-on-pool',
  'folder-boundary',
  'file-placement',
  'query-mutates-state',
  'data-access-boundary',
]);

const advice = new Map([
  [
    'dependency-cycle',
    'Follow the imports in the reported cycle. Move a shared dependency into a module that both sides can import, or pass it to the caller explicitly.',
  ],
  [
    'folder-boundary',
    'Use an API the importing layer is allowed to call, or move the code that needs this dependency into the layer that owns it.',
  ],
  ['file-placement', 'Move the file to one of the configured folders and update its imports.'],
]);

function sourceExample(ruleId: string, languageId: string, message: string): FixExample | undefined {
  // Reliability examples fall back to the performance ones, so one lookup covers the shared source pass.
  return (
    reliabilityExample(ruleId, languageId, message) ??
    securityExample(ruleId, languageId) ??
    accessibilityExample(ruleId, languageId)
  );
}

// ast-grep counts Unicode code points; editor positions and TypeScript use UTF-16.
function utf16Column(document: EditorDocument, line: number, codePoints: number): number {
  let remaining = codePoints;
  let column = 0;
  for (const character of document.lineAt(line).text) {
    if (remaining === 0) break;
    column += character.length;
    remaining--;
  }
  return column;
}

function sourceRange(site: Pick<LocatedSite, 'line' | 'column'>, document: EditorDocument | undefined): Range {
  const line = site.line - 1;
  let column = site.column - 1;
  if (document && polyglotLanguages.has(document.languageId) && line < document.lineCount && column > 0) {
    column = utf16Column(document, line, column);
  }
  const text = document && line >= 0 && line < document.lineCount ? document.lineAt(line).text : '';
  if (column > 0 && (text.codePointAt(column - 1) ?? 0) > 0xffff) column--;
  const width = (text.codePointAt(column) ?? 0) > 0xffff ? 2 : 1;
  const anchor = { start: { line, character: column }, end: { line, character: column + width } };
  if (!document) return anchor;
  const range = validateRange(document, anchor);
  const word = wordRangeAt(document, range.start);
  return word && samePosition(word.start, range.start) ? word : range;
}

function dedent(text: string): string {
  const lines = text.split('\n');
  const indents = lines.filter((line) => line.trim()).map((line) => /^[ \t]*/.exec(line)?.[0].length ?? 0);
  const width = indents.length ? Math.min(...indents) : 0;
  return lines.map((line) => line.slice(width)).join('\n');
}

// The scanner's rewrite of this exact code; the generic rule example is only a fallback.
function fixComparison(fix: Pick<FindingFix, 'changes' | 'note' | 'requiresReview'>): CodeComparison {
  const shown = fix.changes.find((change) => !change.create) ?? fix.changes[0];
  const others = fix.changes.filter((change) => change !== shown);
  const created = others.filter((change) => change.create).map((change) => change.file);
  const edited = others.length - created.length;
  const more =
    (edited ? ' Also changes ' + edited + ' more place(s).' : '') +
    (created.length ? ' Also creates ' + created.join(', ') + '.' : '');
  return {
    kind: 'source',
    before: shown.create ? '(new file ' + shown.file + ')' : dedent(shown.before),
    after: shown.create ? shown.after.trimEnd() : dedent(shown.after),
    note: (
      (fix.note ?? '') +
      more +
      (fix.requiresReview ? ' Review this change and apply it individually.' : '') +
      ' Use the Apply fix code action or the code lens above the line.'
    ).trim(),
  };
}

function examplesFor(
  document: EditorDocument,
  range: Range,
  anchor: DiagnosticAnchor,
): { example: FixExample | undefined; comparison: Comparison | undefined } {
  // Every source checker but maintainability shares the source examples, which fall back to the
  // security ones.
  const lookup = anchor.source === maintainabilitySource ? maintainabilityExample : sourceExample;
  const example = lookup(anchor.ruleId, document.languageId, anchor.message);
  if (anchor.fix) return { example, comparison: fixComparison(anchor.fix) };
  const comparison = getFindingComparison(
    document,
    {
      source: anchor.source,
      code: anchor.ruleId,
      message: anchor.message,
      suggestion: anchor.suggestion,
      comparison: anchor.comparison,
      range,
    },
    example,
  );
  return { example, comparison };
}

function defaultUri(filename: string): string {
  return pathToFileURL(filename).href;
}

// A rescan describes saved text. A dirty document may move its unchanged prefix or suffix to
// different lines. Keep a single replaced line selectable; withhold ambiguous changed blocks.
type SavedSource = { root: string; document: EditorDocument };
const dirtyLineMaps = new WeakMap<EditorDocument, ReturnType<typeof alignEditorLines>>();
// A report may stay published over several saves. Keep the original snapshot per reported site,
// retaining text only for findings of open buffers and only while their report is alive.
const reportedSources = new WeakMap<object, SavedSource>();
const publishedSources = new WeakMap<PublishedFinding, SavedSource>();

function liveLine(
  document: EditorDocument | undefined,
  line: number,
  original: SavedSource | undefined,
  root: string,
): number | undefined {
  if (!document || (!document.isDirty && (!original || original.document === document))) return line;
  if (!original || (original.root !== root && !isRealPathInside(root, document.filename))) return;
  const saved = original.document;
  let map = dirtyLineMaps.get(document);
  if (map?.source !== saved) {
    map = alignEditorLines(saved, document);
    dirtyLineMaps.set(document, map);
  }
  return line === map.replacedLine ? line : map.unchangedLine(line);
}

/** Hide a finding only when the live buffer matches its exact single-file edit to the reported snapshot. */
function findingFixIsApplied(entry: PublishedFinding, document: EditorDocument | undefined): boolean {
  const original = publishedSources.get(entry)?.document;
  if (!document || !original || original === document || entry.anchor.fix?.changes.length !== 1) return false;
  const [change] = entry.anchor.fix.changes;
  if (change.create || fileKey(change.filename) !== fileKey(entry.filename) || change.before === change.after)
    return false;
  const row = change.line - 1;
  const before = change.before.split(/\r?\n/);
  const after = change.after.split(/\r?\n/);
  if (original.lineCount - before.length + after.length !== document.lineCount) return false;
  if (!after.every((line, index) => document.lineAt(row + index).text === line)) return false;
  // A single-line replacement keeps the original terminator. Compare the untouched text
  // directly instead of splitting and rebuilding the whole file when the new line matches.
  if (before.length === 1 && after.length === 1) {
    if (row < 0 || row >= original.lineCount || original.lineAt(row).text !== change.before) return false;
    const saved = original.getText();
    const current = document.getText();
    if (saved.length - change.before.length + change.after.length !== current.length) return false;
    let start = 0;
    for (let line = 0; line < row; line++) start = saved.indexOf('\n', start) + 1;
    return current.startsWith(saved.slice(0, start)) && current.endsWith(saved.slice(start + change.before.length));
  }
  // Use the editor's replacement semantics, including mixed line endings and an unterminated EOF.
  return applyChangesToText(original.getText(), [change], { exactLocation: true }).text === document.getText();
}

function mayHaveMovedToLine(
  entry: PublishedFinding,
  document: EditorDocument | undefined,
  editorLine: number,
): boolean {
  const original = publishedSources.get(entry);
  if (!original || !document) return true;
  if (original.document === document) return false;
  const currentLine = liveLine(document, entry.anchor.line, original, original.root);
  return currentLine === undefined || currentLine === editorLine + 1;
}

function location(
  { rootPath, options, isInsideFolder, snapshots }: ReportContext,
  site: unknown,
  reported?: object,
): FileLocation | undefined {
  if (!isLocatedSite(site)) return;
  const filename = insideRoot(rootPath, site.file);
  if (filename === undefined) return;
  const uri = (options.uriFor ?? defaultUri)(filename);
  const document = options.documentFor(filename);
  // Only database findings have a synthetic site, even in a project without package.json.
  if (!document && (!reported || reported === site)) return;
  if (document && !document.isDirty) {
    const key = fileKey(filename);
    if (!snapshots.has(key)) snapshots.set(key, document);
  }
  const identity = reported ?? site;
  let original = reportedSources.get(identity);
  if (!original && document && document.version !== null && isInsideFolder(filename)) {
    const saved = document.isDirty ? options.savedDocumentFor?.(filename) : document;
    if (saved) {
      original = { root: rootPath, document: saved };
      reportedSources.set(identity, original);
    }
  }
  const line = liveLine(document, site.line, original, rootPath);
  if (line === undefined) return;
  return { filename, uri, range: sourceRange({ line, column: site.column }, document), original };
}

// Resolves each change of a site fix inside the workspace folder; a path outside it, also through a
// symbolic link, drops the whole fix.
function resolveWorkspaceFix(
  rootPath: string,
  fix: FindingFix | undefined,
  isInsideFolder: (filename: string) => boolean,
): WorkspaceFix | undefined {
  if (!fix || !Array.isArray(fix.changes) || !fix.changes.length) return;
  const changes: WorkspaceChange[] = [];
  for (const change of fix.changes) {
    if (
      typeof change?.file !== 'string' ||
      change.file.includes('\0') ||
      typeof change.before !== 'string' ||
      typeof change.after !== 'string'
    )
      return;
    if (!Number.isSafeInteger(change.line) || change.line < 1) return;
    const filename = insideRoot(rootPath, change.file);
    if (filename === undefined || !isInsideFolder(filename)) return;
    changes.push({ ...change, filename });
  }
  const sourceSnapshot = resolveSourceSnapshot(
    fix.sourceSnapshot,
    (file) => {
      const filename = insideRoot(rootPath, file, true);
      return filename && isInsideFolder(filename) ? filename : undefined;
    },
    editorSnapshotFileLimit,
  );
  if (fix.sourceSnapshot !== undefined && !sourceSnapshot) return;
  const requiresSelection = fix.requiresExplicitSelection === true || fix.safety === 'unsafe';
  return {
    changes,
    ...(sourceSnapshot && { sourceSnapshot }),
    note: typeof fix.note === 'string' ? fix.note : undefined,
    requiresReview: fix.requiresReview === true || requiresSelection,
    ...(requiresSelection && { requiresExplicitSelection: true }),
  };
}

// A published report is rebuilt on every refresh of its folder, and resolving links costs a system
// call per path. Reports are never mutated, and applying a fix checks its paths again.
const resolvedFixes = new WeakMap<object, { root: string; fix: WorkspaceFix | undefined }>();

function workspaceFix(report: ReportContext, reported: Finding): WorkspaceFix | undefined {
  const cached = resolvedFixes.get(reported);
  if (cached?.root === report.rootPath) return cached.fix;
  const fix = anchoredFix(report, reported);
  resolvedFixes.set(reported, { root: report.rootPath, fix });
  return fix;
}

// A report can outlive a save. A different occurrence can then have the same text at the old row.
function anchoredFix(report: ReportContext, reported: Finding): WorkspaceFix | undefined {
  if (reported.fixable === false) return;
  const fix = resolveWorkspaceFix(report.rootPath, reported.fix, report.isInsideFolder);
  if (!fix) return;
  const savedHashes: Record<string, string> = {};
  for (const change of fix.changes) {
    if (change.create) continue;
    const key = fileKey(change.filename);
    if (savedHashes[key] !== undefined) continue;
    const document = savedSnapshot(change.filename, report.options, report.snapshots);
    const hash = document && documentHash(document);
    if (hash === undefined) return;
    savedHashes[key] = hash;
  }
  return Object.keys(savedHashes).length ? { ...fix, savedHashes } : fix;
}

// Every finding is an optional suggestion: a warning by default, an error for a declared contract,
// unless the loadwise.severity setting picks one level for all of them.
function severityFor(finding: Finding, setting: string | undefined): DiagnosticSeverity {
  const isError = finding.level === 'error' || (finding.level !== 'warn' && contracts.has(finding.ruleId));
  const chosen = setting === undefined ? undefined : severityNames[setting];
  if (chosen !== undefined) return chosen;
  if (isError) return DiagnosticSeverity.Error;
  if (finding.level !== 'warn' && finding.contextualReason) return DiagnosticSeverity.Information;
  return DiagnosticSeverity.Warning;
}

/** The text each file had when the report was made, read at most once per report. */
type SavedSnapshots = Map<string, EditorDocument | undefined>;

// The snapshot kept for the reported sites when there is one, otherwise the clean buffer or file.
// An edited buffer no longer matches the scan, so the saved file stands in for it.
function savedSnapshot(
  filename: string,
  options: PublishOptions,
  snapshots: SavedSnapshots,
): EditorDocument | undefined {
  const key = fileKey(filename);
  if (!snapshots.has(key)) {
    const document = options.documentFor(filename);
    const readSaved = options.savedDocumentFor ?? readDiskDocument;
    snapshots.set(key, document && !document.isDirty ? document : readSaved(filename));
  }
  return snapshots.get(key);
}

// The trimmed text of the reported line identifies a dismissed finding.
function flaggedLineText(filename: string, line: number, options: PublishOptions, snapshots: SavedSnapshots): string {
  const snapshot = savedSnapshot(filename, options, snapshots);
  return snapshot && line >= 1 && line <= snapshot.lineCount ? snapshot.lineAt(line - 1).text.trim() : '';
}

// A live-database finding names a table, not a file. It is shown on the first line of the project's
// package.json, prefixed by the table, and dismissed by table name.
function databaseFinding(finding: Finding): Finding {
  if (finding.file !== undefined || typeof finding.target !== 'string' || typeof finding.message !== 'string')
    return finding;
  return { ...finding, file: 'package.json', line: 1, column: 1, message: finding.target + ': ' + finding.message };
}

function relatedInformation(report: ReportContext, finding: Finding): DiagnosticRelatedInformation[] | undefined {
  if (!Array.isArray(finding.related)) return;
  const label = finding.ruleId === 'dependency-cycle' ? 'Import in this cycle' : 'Matching implementation';
  return finding.related.flatMap((item: unknown) => {
    const link = location(report, item);
    return link ? [{ location: { uri: link.uri, range: link.range }, message: label }] : [];
  });
}

const problemWidth = 160;

function buildDiagnostic(
  site: FileLocation,
  finding: Finding,
  anchor: DiagnosticAnchor,
  options: PublishOptions,
): Diagnostic {
  const summary = anchor.message.split('\n', 1)[0];
  const diagnostic: Diagnostic = {
    range: site.range,
    message: summary.length > problemWidth ? summary.slice(0, problemWidth - 1).trimEnd() + '…' : summary,
    severity: severityFor(finding, options.severityFor ? options.severityFor(site.filename) : options.severity),
    source: anchor.source,
    code: finding.ruleId,
    // LSP clients can preserve this identity while their tracked ranges move in an unsaved buffer.
    data: createHash('sha256')
      .update(JSON.stringify([anchor.line, anchor.column, anchor.dismissal.lineText, anchor.message]))
      .digest('hex'),
  };
  const documentation = ruleDocUrl(finding.ruleId);
  if (documentation) diagnostic.codeDescription = { href: documentation };
  return diagnostic;
}

/** What the findings of one checker report share while they are published. */
interface ReportContext {
  rootPath: string;
  source: string;
  options: PublishOptions;
  snapshots: SavedSnapshots;
  isInsideFolder: (filename: string) => boolean;
}

function publishedFinding(reported: Finding, report: ReportContext): PublishedFinding | undefined {
  const { source, options, snapshots } = report;
  const finding = databaseFinding(reported);
  if (!isLocatedSite(finding) || typeof finding.message !== 'string' || typeof finding.ruleId !== 'string') return;
  const site = location(report, finding, reported);
  if (!site) return;
  // Line text, neighbours and scopes of repeated findings all come from the same saved text.
  if (site.original) snapshots.set(fileKey(site.filename), site.original.document);
  const lineText =
    finding === reported
      ? flaggedLineText(site.filename, finding.line, options, snapshots)
      : typeof finding.target === 'string'
        ? finding.target
        : undefined;
  const dismissal: DismissalEntry = { file: site.filename, ruleId: finding.ruleId, lineText };
  // The engine sees the whole matching group before any report filters run.
  if ('dismissalOccurrence' in finding && typeof finding.dismissalOccurrence === 'string')
    dismissal.occurrence = finding.dismissalOccurrence;
  const anchor: DiagnosticAnchor = {
    source,
    ruleId: finding.ruleId,
    line: finding.line,
    column: finding.column,
    message: readable(
      [finding.message, advice.get(finding.ruleId), finding.contextualReason].filter(Boolean).join('\n'),
    ),
    suggestion: finding.suggestion,
    comparison: finding.comparison,
    fix: workspaceFix(report, reported),
    suggestedRecipe: finding.suggestedRecipe,
    dismissal,
  };
  const diagnostic = buildDiagnostic(site, finding, anchor, options);
  const related = relatedInformation(report, finding);
  if (related) diagnostic.relatedInformation = related;
  const entry = { filename: site.filename, uri: site.uri, diagnostic, anchor };
  if (site.original) publishedSources.set(entry, site.original);
  return entry;
}

type ScopeAt = (line: number, column: number) => readonly string[];

const scriptFile = /\.[cm]?[jt]sx?$/i;
const pythonFile = /\.py$/i;

// Python reports use source lines rather than syntax nodes. Keep the enclosing declaration
// headers in the fingerprint so replacing the first function also invalidates its dismissal.
function indexPythonScopes(text: string): ScopeAt {
  const declarations: { indent: number; names: readonly string[] }[] = [];
  const scopes = text.split(/\r?\n/).map((line) => {
    const code = line.trimStart();
    const indent = line.length - code.length;
    // A closing delimiter on a continuation line can align with its enclosing declaration.
    if (code && !/^[#)\]}]/.test(code)) {
      while (declarations.length && declarations[declarations.length - 1].indent >= indent) declarations.pop();
    }
    const header = /^(?:(?:async\s+)?def|class)\s+([^\s(:[]+)/u.exec(code);
    if (header) {
      const names = [...(declarations.at(-1)?.names ?? []), header[1]];
      declarations.push({ indent, names });
    }
    return declarations.at(-1)?.names ?? [];
  });
  return (line) => scopes[line - 1] ?? [];
}

/**
 * The enclosing declarations of each repeated finding, by file. The JavaScript and TypeScript files of a report are
 * asked of the engine in one request.
 */
function indexScopes(
  groups: readonly DiagnosticAnchor[][],
  options: PublishOptions,
  snapshots: SavedSnapshots,
): Map<string, ScopeAt> {
  const repeated = new Map<string, DiagnosticAnchor[]>();
  for (const matches of groups) {
    if (matches.length < 2) continue;
    for (const anchor of matches) {
      const { file } = anchor.dismissal;
      const anchors = repeated.get(file);
      if (anchors) anchors.push(anchor);
      else repeated.set(file, [anchor]);
    }
  }
  const textOf = (file: string) => savedSnapshot(file, options, snapshots)?.getText() ?? '';
  const scopesByFile = new Map<string, ScopeAt>();
  for (const file of repeated.keys())
    if (pythonFile.test(file)) scopesByFile.set(file, indexPythonScopes(textOf(file)));
  const scripts = [...repeated]
    .filter(([file]) => scriptFile.test(file))
    .map(([file, anchors]) => ({
      file,
      text: textOf(file),
      locations: anchors.map(({ line, column }) => ({ line, column })),
    }));
  // Scopes refine dismissal identities. A missing helper must not prevent publication.
  try {
    syntaxBatch('scopes', scripts).forEach((answer, index) => {
      const { file, locations } = scripts[index];
      if (answer instanceof Error) {
        options.logError?.(`Could not index diagnostic scopes for ${file}: ${answer.message}`);
        return;
      }
      const scopes = new Map(locations.map(({ line, column }, at) => [line + ':' + column, answer.scopes[at]]));
      scopesByFile.set(file, (line, column) => scopes.get(line + ':' + column) ?? []);
    });
  } catch (error) {
    options.logError?.('Could not index diagnostic scopes: ' + String(error));
  }
  return scopesByFile;
}

function identifyOccurrences(
  matches: DiagnosticAnchor[],
  options: PublishOptions,
  snapshots: SavedSnapshots,
  scopesByFile: Map<string, ScopeAt>,
): void {
  if (matches.length === 1) {
    matches[0].dismissal.occurrence = '1/1';
    return;
  }
  matches.sort((left, right) => left.line - right.line || left.column - right.column);
  const file = matches[0].dismissal.file;
  const snapshot = savedSnapshot(file, options, snapshots);
  const scopesAt = scopesByFile.get(file);
  const contexts = matches.map(({ line, column }) =>
    JSON.stringify([
      scopesAt?.(line, column),
      flaggedLineText(file, line - 1, options, snapshots),
      column,
      flaggedLineText(file, line + 1, options, snapshots),
    ]),
  );
  const groupHash = createHash('sha256').update(JSON.stringify(contexts));
  if (new Set(contexts).size < matches.length) {
    // The intervening source distinguishes otherwise identical sites in separate scopes, without
    // binding the dismissal to unrelated lines above or below the matching group.
    const lastLine = Math.min(matches[matches.length - 1].line, snapshot?.lineCount ?? 0);
    for (let line = matches[0].line; line <= lastLine; line++) {
      groupHash.update('\n').update(flaggedLineText(file, line, options, snapshots));
    }
  }
  const group = groupHash.digest('hex');
  for (const [index, anchor] of matches.entries()) {
    anchor.dismissal.occurrence = index + 1 + '/' + matches.length + '#' + group;
  }
}

/** The diagnostics of one checker report, skipping findings outside the folder or dismissed. */
function buildDiagnostics(
  rootPath: string,
  source: string,
  findings: readonly Finding[],
  options: PublishOptions,
): PublishedFinding[] {
  const snapshots: SavedSnapshots = new Map();
  const report: ReportContext = { rootPath, source, options, snapshots, isInsideFolder: realPathChecker(rootPath) };
  const entries = findings.flatMap((finding) => publishedFinding(finding, report) ?? []);
  const matchingLines = new Map<string, DiagnosticAnchor[]>();
  for (const { anchor } of entries) {
    // Only older project CLIs need scope lookup. Protected rules never use dismissal identities.
    if (anchor.dismissal.occurrence !== undefined || !canDismiss(anchor.ruleId)) continue;
    const { file, ruleId, lineText } = anchor.dismissal;
    const key = JSON.stringify([fileKey(file), ruleId, lineText]);
    const matches = matchingLines.get(key);
    if (matches) matches.push(anchor);
    else matchingLines.set(key, [anchor]);
  }
  const scopesByFile = indexScopes([...matchingLines.values()], options, snapshots);
  for (const matches of matchingLines.values()) identifyOccurrences(matches, options, snapshots, scopesByFile);
  return entries.filter(({ anchor }) => !options.isDismissed?.(anchor.dismissal));
}

function indentation(text: string): number {
  return text.length - text.trimStart().length;
}

function currentIssueRange(
  document: EditorDocument,
  entry: PublishedFinding,
  root: string,
  atLine?: number,
): Range | undefined {
  const original = publishedSources.get(entry);
  if (!document.isDirty && (!original || original.document === document)) return entry.diagnostic.range;
  const originalText = original?.document.lineAt(entry.anchor.line - 1).text;
  if (originalText === undefined) return;
  if (atLine !== undefined && originalText.trim() !== document.lineAt(atLine).text.trim()) return;
  const line = liveLine(document, entry.anchor.line, original, root);
  if (line === undefined || (atLine !== undefined && line !== atLine + 1)) return;
  const currentText = document.lineAt(line - 1).text;
  if (originalText.trim() !== currentText.trim()) return;
  const column = entry.anchor.column + indentation(currentText) - indentation(originalText);
  if (column >= 1) return sourceRange({ line, column }, document);
}

function fixLabel(fixes: readonly PublishedFinding[], tabAutofix: boolean): string {
  if (!fixes.length) return 'Manual fix';
  if (fixes.length !== 1) return 'Quick Fix';
  const [entry] = fixes;
  // The extension verifies the actual Quick Fix before taking over Tab.
  if (tabAutofix) return entry.anchor.fix?.requiresExplicitSelection ? 'Tab to review' : 'Tab to fix';
  return entry.anchor.fix?.requiresReview ? 'Review fix' : 'Quick Fix';
}

/** The hover for a position includes each distinct explanation at that site. */
function hoverFor(
  document: EditorDocument,
  entries: readonly PublishedFinding[],
  position: Position,
  root: string,
): { markdown: string; range: Range } | undefined {
  const sections = new Set<string>();
  let hoverRange: Range | undefined;
  const word = wordRangeAt(document, position);
  for (const entry of entries) {
    const issueRange = currentIssueRange(document, entry, root, position.line);
    if (!issueRange) continue;
    const range = word && samePosition(word.start, issueRange.start) ? word : issueRange;
    if (!rangeContains(range, position)) continue;
    const markdown = hoverMarkdown(
      document.languageId,
      entry.anchor,
      entry.diagnostic.codeDescription?.href,
      examplesFor(document, issueRange, entry.anchor),
    );
    if (!markdown) continue;
    sections.add(markdown);
    hoverRange ??= range;
  }
  if (!sections.size || !hoverRange) return;
  return { markdown: [...sections].join('\n\n---\n\n'), range: hoverRange };
}

export {
  buildDiagnostics,
  currentIssueRange,
  examplesFor,
  findingFixIsApplied,
  fixLabel,
  hoverFor,
  mayHaveMovedToLine,
};
