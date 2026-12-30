import path from 'node:path';
import { recipePreview } from '../recipe-preview.js';
import type { FormatPillar } from '../types/report-formats.js';
import { severityRank, type TuiFinding, type TuiParsedReport } from './report.js';

export { parseCheckJsonToTuiFindings, type TuiFinding, type TuiParsedReport } from './report.js';

export type TuiMode = 'rule' | 'file' | 'flat';
export type TuiSeverityFilter = 'all' | 'error' | 'warning' | 'note';
export type TuiCheckerFilter = 'all' | FormatPillar;

export interface TuiGroupRow {
  kind: 'group';
  key: string;
  label: string;
  detail: string;
  level: 'error' | 'warning' | 'note';
  count: number;
  fixableCount: number;
  expanded: boolean;
}

export interface TuiFindingRow {
  kind: 'finding';
  finding: TuiFinding;
  indented: boolean;
}

export type TuiRow = TuiGroupRow | TuiFindingRow;

export interface TuiCounts {
  errors: number;
  warnings: number;
  notes: number;
  fixed: number;
  fixable: number;
  recipe: number;
}

export interface TuiState {
  projectName: string;
  findings: TuiFinding[];
  counts: TuiCounts;
  coverage: string[];
  ran: number;
  selected: number;
  mode: TuiMode;
  sevFilter: TuiSeverityFilter;
  checkerFilter: TuiCheckerFilter;
  fixableOnly: boolean;
  query: string;
  searchActive: boolean;
  expandedGroups: Set<string>;
  cursor: number;
  scrollTop: number;
  detailOpen: boolean;
  detailScroll: number;
  helpOpen: boolean;
  helpOffset?: number;
  confirmUnsafeId: string | null;
  statusMessage: string;
}

function computeCounts(findings: readonly TuiFinding[]): TuiCounts {
  let errors = 0;
  let warnings = 0;
  let notes = 0;
  let fixed = 0;
  let fixable = 0;
  let recipe = 0;
  for (const f of findings) {
    if (f.fixed) fixed++;
    else if (f.fixable) fixable++;
    else if (f.suggestedRecipe) recipe++;
    if (f.level === 'error') errors++;
    else if (f.level === 'warning') warnings++;
    else notes++;
  }
  return { errors, warnings, notes, fixed, fixable, recipe };
}

export function createInitialTuiState(projectDir: string, report: TuiParsedReport, statusMessage = ''): TuiState {
  return {
    projectName: path.basename(path.resolve(projectDir)) || projectDir,
    findings: report.findings,
    counts: computeCounts(report.findings),
    coverage: report.coverage,
    ran: report.ran,
    selected: report.selected,
    mode: 'rule',
    sevFilter: 'all',
    checkerFilter: 'all',
    fixableOnly: false,
    query: '',
    searchActive: false,
    expandedGroups: new Set<string>(),
    cursor: 0,
    scrollTop: 0,
    detailOpen: false,
    detailScroll: 0,
    helpOpen: false,
    confirmUnsafeId: null,
    statusMessage,
  };
}

function findingFilter(state: TuiState) {
  const needle = state.query.trim().toLowerCase();
  if (!needle && !state.fixableOnly && state.sevFilter === 'all' && state.checkerFilter === 'all') {
    return undefined;
  }
  return (finding: TuiFinding) => {
    if (state.sevFilter !== 'all' && finding.level !== state.sevFilter) return false;
    if (state.checkerFilter !== 'all' && finding.pillar !== state.checkerFilter) return false;
    if (state.fixableOnly && (!finding.fixable || finding.fixed)) return false;
    return !needle || finding.searchHaystack.includes(needle);
  };
}

export function filterFindings(state: TuiState): readonly TuiFinding[] {
  const matches = findingFilter(state);
  return matches ? state.findings.filter(matches) : state.findings;
}

export function findingGroupKey(mode: TuiMode, finding: TuiFinding): string {
  return mode === 'rule' ? `rule:${finding.pillar}/${finding.ruleId}` : `file:${finding.file}`;
}

function groupRow(state: TuiState, key: string, finding: TuiFinding): TuiGroupRow {
  return {
    kind: 'group',
    key,
    label: state.mode === 'rule' ? `${finding.pillar}/${finding.ruleId}` : finding.file || 'Project',
    detail: state.mode === 'rule' ? finding.message.replaceAll(/[\r\n]+/g, ' ') : '',
    level: finding.level,
    count: 0,
    fixableCount: 0,
    expanded: state.expandedGroups.has(key),
  };
}

export function buildVisibleRows(state: TuiState): TuiRow[] {
  return prepareRows(state)(state.expandedGroups);
}

// Folding changes the visible rows, but not the filtered groups or their ordering.
export function prepareRows(state: TuiState): (expanded: ReadonlySet<string>) => TuiRow[] {
  const matches = findingFilter(state);
  if (state.mode === 'flat') {
    const rows: TuiFindingRow[] = [];
    for (const finding of state.findings) {
      if (!matches || matches(finding)) rows.push({ kind: 'finding', finding, indented: false });
    }
    return () => rows;
  }

  const groups = new Map<string, { row: TuiGroupRow; items: TuiFinding[] }>();
  for (const finding of state.findings) {
    if (matches && !matches(finding)) continue;
    const key = findingGroupKey(state.mode, finding);
    let group = groups.get(key);
    if (!group) {
      group = { row: groupRow(state, key, finding), items: [] };
      groups.set(key, group);
    }
    const { row } = group;
    if (severityRank(finding.level) < severityRank(row.level)) row.level = finding.level;
    row.count++;
    if (finding.fixable && !finding.fixed) row.fixableCount++;
    group.items.push(finding);
  }

  const sortedGroups = [...groups.values()].sort(
    ({ row: left }, { row: right }) =>
      severityRank(left.level) - severityRank(right.level) ||
      right.count - left.count ||
      left.label.localeCompare(right.label),
  );

  return (expanded) => {
    const rows: TuiRow[] = [];
    for (const { row, items } of sortedGroups) {
      const open = expanded.has(row.key);
      rows.push(open === row.expanded ? row : { ...row, expanded: open });
      if (!open) continue;
      for (const finding of items) rows.push({ kind: 'finding', finding, indented: true });
    }
    return rows;
  };
}

export function clampCursor(state: TuiState, rowCount: number, listHeight: number): void {
  const maxCursor = Math.max(0, rowCount - 1);
  if (state.cursor > maxCursor) state.cursor = maxCursor;
  if (state.cursor < 0) state.cursor = 0;
  const visible = Math.max(1, listHeight);
  if (state.cursor < state.scrollTop) state.scrollTop = state.cursor;
  if (state.cursor >= state.scrollTop + visible) state.scrollTop = state.cursor - visible + 1;
  const maxScroll = Math.max(0, rowCount - visible);
  if (state.scrollTop > maxScroll) state.scrollTop = maxScroll;
  if (state.scrollTop < 0) state.scrollTop = 0;
}

export type TuiAction =
  | { type: 'move'; delta: number }
  | { type: 'top' }
  | { type: 'bottom' }
  | { type: 'toggle' }
  | { type: 'cycleMode'; direction?: 1 | -1 }
  | { type: 'setMode'; mode: TuiMode }
  | { type: 'resetFilters' }
  | { type: 'cycleSeverity' }
  | { type: 'cycleChecker' }
  | { type: 'toggleFixable' }
  | { type: 'expandAll' }
  | { type: 'collapseAll' }
  | { type: 'toggleAllGroups' }
  | { type: 'collapseOrParent' }
  | { type: 'expandOrDetail' }
  | { type: 'jumpFinding'; delta: 1 | -1 }
  | { type: 'scrollDetail'; delta: number }
  | { type: 'startSearch' }
  | { type: 'setQuery'; query: string }
  | { type: 'endSearch' }
  | { type: 'clearSearch' }
  | { type: 'toggleHelp' }
  | { type: 'markFixed'; checkerShort: string; ids: ReadonlySet<string> }
  | { type: 'setStatus'; message: string }
  | { type: 'requestUnsafeConfirm'; id: string }
  | { type: 'clearConfirm' };

const modes: readonly TuiMode[] = ['rule', 'file', 'flat'];
const severities: readonly TuiSeverityFilter[] = ['all', 'error', 'warning', 'note'];

function resetCursor(next: TuiState): void {
  next.cursor = 0;
  next.scrollTop = 0;
  next.detailScroll = 0;
}

function restoreSelection(next: TuiState, selected: TuiRow | undefined, listHeight: number): void {
  const remaining = buildVisibleRows(next);
  const index = remaining.findIndex((row) =>
    row.kind === 'group'
      ? selected?.kind === 'group' && row.key === selected.key
      : selected?.kind === 'finding' && row.finding === selected.finding,
  );
  if (index >= 0) next.cursor = index;
  else next.detailScroll = 0;
  clampCursor(next, remaining.length, listHeight);
}

function markFixed(
  state: TuiState,
  action: Extract<TuiAction, { type: 'markFixed' }>,
  listHeight: number,
  visibleRows?: readonly TuiRow[],
): TuiState {
  const next: TuiState = { ...state, confirmUnsafeId: null };
  if (!action.ids.size) return next;
  for (const [index, finding] of state.findings.entries()) {
    if (finding.fixed || finding.checkerShort !== action.checkerShort || !action.ids.has(finding.id)) continue;
    if (next.findings === state.findings) {
      next.findings = state.findings.slice();
      next.counts = { ...state.counts };
    }
    next.findings[index] = { ...finding, fixed: true };
    next.counts.fixed++;
    if (finding.fixable) next.counts.fixable--;
    else if (finding.suggestedRecipe) next.counts.recipe--;
  }
  if (next.fixableOnly && next.findings !== state.findings) {
    restoreSelection(next, (visibleRows ?? buildVisibleRows(state))[state.cursor], listHeight);
  }
  return next;
}

function updateSearch(next: TuiState, action: TuiAction): boolean {
  if (action.type === 'startSearch' || action.type === 'endSearch') {
    next.searchActive = action.type === 'startSearch';
    next.helpOpen = false;
    next.statusMessage = '';
    return true;
  }
  if (action.type !== 'setQuery' && action.type !== 'clearSearch') return false;
  const query = action.type === 'setQuery' ? action.query : '';
  if (action.type === 'clearSearch') next.searchActive = false;
  if (next.query.trim().toLowerCase() !== query.trim().toLowerCase()) resetCursor(next);
  next.query = query;
  return true;
}

export function applyAction(
  state: TuiState,
  action: TuiAction,
  listHeight = 20,
  visibleRows?: readonly TuiRow[],
): TuiState {
  if (action.type === 'markFixed') return markFixed(state, action, listHeight, visibleRows);
  const next: TuiState = { ...state };
  if (action.type === 'clearConfirm') {
    next.confirmUnsafeId = null;
    next.statusMessage = 'Cancelled.';
    return next;
  }
  if (action.type === 'requestUnsafeConfirm') {
    next.confirmUnsafeId = action.id;
    next.statusMessage = `Unsafe fix #${action.id} requires review — press y to apply, any other key to cancel.`;
    return next;
  }
  if (action.type === 'setStatus') {
    next.statusMessage = action.message;
    return next;
  }
  if (action.type === 'scrollDetail') {
    next.detailScroll = Math.max(0, state.detailScroll + action.delta);
    return next;
  }
  if (action.type === 'toggleHelp') {
    next.helpOpen = !state.helpOpen;
    next.helpOffset = 0;
    return next;
  }
  if (updateSearch(next, action)) return next;
  if (action.type === 'setMode' && action.mode === state.mode) return next;
  if (changeFilters(next, action)) {
    resetCursor(next);
    if (next.mode === state.mode) return next;
    const selected = (visibleRows ?? buildVisibleRows(state))[state.cursor];
    if (selected?.kind !== 'finding') return next;
    if (next.mode !== 'flat') {
      next.expandedGroups = new Set(next.expandedGroups).add(findingGroupKey(next.mode, selected.finding));
    }
    restoreSelection(next, selected, listHeight);
    return next;
  }
  return navigate(next, action, visibleRows ?? buildVisibleRows(state), listHeight);
}

function changeFilters(next: TuiState, action: TuiAction): boolean {
  if (action.type === 'cycleMode' || action.type === 'setMode') {
    const index = modes.indexOf(next.mode);
    next.mode =
      action.type === 'cycleMode'
        ? modes[(index + (action.direction ?? 1) + modes.length) % modes.length]
        : action.mode;
    next.detailOpen = false;
    return true;
  }
  if (action.type === 'resetFilters') {
    next.sevFilter = 'all';
    next.checkerFilter = 'all';
    next.fixableOnly = false;
    next.query = '';
    next.searchActive = false;
    next.statusMessage = 'Filters reset.';
    return true;
  }
  if (action.type === 'cycleSeverity') {
    const index = severities.indexOf(next.sevFilter);
    next.sevFilter = severities[(index + 1) % severities.length];
    return true;
  }
  if (action.type === 'cycleChecker') {
    const present = new Set<FormatPillar>();
    for (const finding of next.findings) present.add(finding.pillar);
    const options: TuiCheckerFilter[] = ['all', ...present];
    const index = options.indexOf(next.checkerFilter);
    next.checkerFilter = options[(index + 1) % options.length];
    return true;
  }
  if (action.type === 'toggleFixable') {
    next.fixableOnly = !next.fixableOnly;
    return true;
  }
  return false;
}

function parentIndex(rows: readonly TuiRow[], cursor: number): number {
  while (cursor > 0 && rows[cursor]?.kind === 'finding') cursor--;
  return cursor;
}

function changeAllGroups(next: TuiState, action: TuiAction, rows: readonly TuiRow[], listHeight: number): TuiState {
  if (next.mode === 'flat' || !rows.length) return next;
  const expand =
    action.type === 'expandAll' ||
    (action.type === 'toggleAllGroups' && rows.some((row) => row.kind === 'group' && !row.expanded));
  const expanded = new Set(next.expandedGroups);
  const groupIndex = parentIndex(rows, next.cursor);
  const selectedGroup = rows[groupIndex];
  let nextGroupIndex = 0;
  for (const group of rows) {
    if (group.kind !== 'group') continue;
    if (expand) expanded.add(group.key);
    else expanded.delete(group.key);
    // Expanding earlier groups shifts the selection. Keep the same child, or its parent on collapse.
    if (group === selectedGroup) next.cursor = nextGroupIndex + (expand ? next.cursor - groupIndex : 0);
    nextGroupIndex += expand ? group.count + 1 : 1;
  }
  next.expandedGroups = expanded;
  if (!expand) next.detailOpen = false;
  next.detailScroll = 0;
  clampCursor(next, nextGroupIndex, listHeight);
  next.statusMessage = expand ? 'Expanded all groups.' : 'Collapsed all groups.';
  return next;
}

function jumpFinding(next: TuiState, rows: readonly TuiRow[], delta: 1 | -1, listHeight: number): TuiState {
  if (!rows.length) return next;
  const cursor = next.cursor;
  // A collapsed group stands in for its children. Moving forward from its header enters it.
  const step = (index: number) => (index + delta + rows.length) % rows.length;
  const index = delta === 1 && rows[cursor]?.kind === 'group' ? cursor : step(cursor);
  const candidate = rows[index];
  next.cursor = candidate.kind === 'group' && candidate.expanded ? step(index) : index;
  const target = rows[next.cursor];
  let rowCount = rows.length;
  if (target.kind === 'group') {
    next.expandedGroups = new Set(next.expandedGroups).add(target.key);
    rowCount += target.count;
    next.cursor += delta === 1 ? 1 : target.count;
  }
  if (next.cursor !== cursor || target.kind === 'group') next.detailScroll = 0;
  clampCursor(next, rowCount, listHeight);
  return next;
}

function activateRow(next: TuiState, action: TuiAction, rows: readonly TuiRow[], listHeight: number): TuiState {
  const current = rows[next.cursor];
  if (!current) return next;
  if (current.kind === 'group') {
    const expand = action.type === 'toggle' ? !current.expanded : action.type === 'expandOrDetail';
    if (expand === current.expanded) return next;
    const expanded = new Set(next.expandedGroups);
    if (expand) expanded.add(current.key);
    else expanded.delete(current.key);
    next.expandedGroups = expanded;
    next.detailOpen = false;
    next.detailScroll = 0;
    const rowCount = rows.length + (expand ? current.count : -current.count);
    clampCursor(next, rowCount, listHeight);
    return next;
  }
  if (action.type === 'collapseOrParent') {
    if (current.indented) next.cursor = parentIndex(rows, next.cursor);
    next.detailOpen = false;
    next.detailScroll = 0;
    clampCursor(next, rows.length, listHeight);
  } else if (action.type === 'expandOrDetail') {
    next.detailOpen = true;
  } else if (action.type === 'toggle') {
    next.detailOpen = !next.detailOpen;
    next.detailScroll = 0;
  }
  return next;
}

function navigate(next: TuiState, action: TuiAction, rows: readonly TuiRow[], listHeight: number): TuiState {
  const cursor = next.cursor;
  switch (action.type) {
    case 'expandAll':
    case 'collapseAll':
    case 'toggleAllGroups':
      return changeAllGroups(next, action, rows, listHeight);
    case 'top':
      resetCursor(next);
      return next;
    case 'bottom':
      next.cursor = rows.length - 1;
      break;
    case 'move':
      next.cursor += action.delta;
      break;
    case 'jumpFinding':
      return jumpFinding(next, rows, action.delta, listHeight);
    case 'expandOrDetail': {
      const row = rows[cursor];
      if (row?.kind !== 'group' || !row.expanded) return activateRow(next, action, rows, listHeight);
      next.cursor++;
      break;
    }
    case 'toggle':
    case 'collapseOrParent':
      return activateRow(next, action, rows, listHeight);
    default:
      return next;
  }
  clampCursor(next, rows.length, listHeight);
  if (next.cursor !== cursor) next.detailScroll = 0;
  return next;
}

export function formatFindingForClipboard(finding: TuiFinding, snippet?: readonly string[]): string {
  const parts = [
    `### ${finding.level.toUpperCase()} \`${finding.pillar}/${finding.ruleId}\`${finding.id ? ` (#${finding.id})` : ''}`,
    `Location: \`${finding.location}\``,
    '',
    finding.message,
  ];
  if (finding.fixDiff) {
    parts.push('', '```diff', finding.fixDiff, '```');
  } else if (snippet?.length) {
    parts.push('', '```', ...snippet, '```');
  }
  if (finding.suggestedRecipe) {
    parts.push('', `Recipe: \`${recipePreview(finding.suggestedRecipe)}\``);
  }
  return parts.join('\n');
}
