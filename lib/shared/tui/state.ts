import fs from 'node:fs';
import path from 'node:path';
import { findingLevel } from '../formats/finding-location.js';
import type { Finding } from '../types.js';
import type { FormatPillar } from '../types/report-formats.js';

export type TuiMode = 'rule' | 'file' | 'flat';
export type TuiSeverityFilter = 'all' | 'error' | 'warning' | 'note';
export type TuiCheckerFilter = 'all' | FormatPillar;

const checkerShortByPillar: Readonly<Record<FormatPillar, string>> = {
  performance: 'perf',
  reliability: 'rel',
  maintainability: 'maint',
  security: 'sec',
  accessibility: 'a11y',
};

const knownPillars: readonly FormatPillar[] = [
  'performance',
  'reliability',
  'maintainability',
  'security',
  'accessibility',
];

export interface TuiFinding {
  pillar: FormatPillar;
  checkerShort: string;
  ruleId: string;
  id: string;
  level: 'error' | 'warning' | 'note';
  impact: string;
  file: string;
  line?: number;
  column?: number;
  location: string;
  absPath: string;
  message: string;
  fixDiff: string;
  fixable: boolean;
  fixSafety: 'safe' | 'unsafe' | 'none';
  suggestedRecipe: string;
  fixed: boolean;
  searchHaystack: string;
}

export interface TuiParsedReport {
  findings: TuiFinding[];
  coverage: string[];
  ran: number;
  selected: number;
}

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
  helpOpen: boolean;
  confirmUnsafeId: string | null;
  statusMessage: string;
}

function severityRank(level: 'error' | 'warning' | 'note'): number {
  if (level === 'error') return 0;
  if (level === 'warning') return 1;
  return 2;
}

function formatFixDiff(fix: Finding['fix']): string {
  if (!fix) return '';
  const lines: string[] = [];
  for (const [index, change] of (fix.changes ?? []).entries()) {
    if (index > 0) lines.push('');
    const line = change.line !== undefined ? `:${change.line}` : '';
    if (change.file) lines.push(`--- ${change.file}${line}`);
    if (change.before) {
      for (const l of change.before.replaceAll('\r\n', '\n').split('\n')) lines.push(`- ${l}`);
    }
    if (change.after) {
      for (const l of change.after.replaceAll('\r\n', '\n').split('\n')) lines.push(`+ ${l}`);
    }
  }
  if (fix.note) {
    if (lines.length) lines.push('');
    lines.push(fix.note);
  }
  return lines.join('\n');
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function parseFixChange(raw: unknown): { file: string; line: number; before: string; after: string } | undefined {
  if (!isRecord(raw)) return undefined;
  return {
    file: typeof raw.file === 'string' ? raw.file : '',
    line: typeof raw.line === 'number' ? raw.line : 0,
    before: typeof raw.before === 'string' ? raw.before : '',
    after: typeof raw.after === 'string' ? raw.after : '',
  };
}

function parseFix(raw: unknown): Finding['fix'] | undefined {
  if (!isRecord(raw)) return undefined;
  const changes: { file: string; line: number; before: string; after: string }[] = [];
  if (Array.isArray(raw.changes)) {
    for (const item of raw.changes) {
      const ch = parseFixChange(item);
      if (ch) changes.push(ch);
    }
  }
  const safety = raw.safety === 'unsafe' ? 'unsafe' : raw.safety === 'safe' ? 'safe' : undefined;
  return {
    changes,
    ...(typeof raw.note === 'string' ? { note: raw.note } : {}),
    ...(typeof raw.requiresReview === 'boolean' ? { requiresReview: raw.requiresReview } : {}),
    ...(safety ? { safety } : {}),
  };
}

function computeCounts(findings: readonly TuiFinding[]): TuiCounts {
  let errors = 0;
  let warnings = 0;
  let notes = 0;
  let fixed = 0;
  for (const f of findings) {
    if (f.fixed) fixed++;
    if (f.level === 'error') errors++;
    else if (f.level === 'warning') warnings++;
    else notes++;
  }
  return { errors, warnings, notes, fixed };
}

function resolveFindingPath(projectDir: string, file: string, cwd = process.cwd()): string {
  if (!file) return '';
  if (path.isAbsolute(file)) return file;
  const fromProject = path.resolve(projectDir, file);
  if (fs.existsSync(fromProject)) return fromProject;
  const fromCwd = path.resolve(cwd, file);
  if (fs.existsSync(fromCwd)) return fromCwd;
  return fromProject;
}

export function parseCheckJsonToTuiFindings(rawJson: string, projectDir: string): TuiParsedReport {
  const parsed: unknown = JSON.parse(rawJson);
  if (!isRecord(parsed)) return { findings: [], coverage: [], ran: 0, selected: 0 };

  const findings: TuiFinding[] = [];
  const coverage: string[] = [];
  let ran = 0;
  let selected = 0;

  const coverageMap = isRecord(parsed._coverage) ? parsed._coverage : undefined;
  if (coverageMap) {
    for (const [key, entry] of Object.entries(coverageMap)) {
      if (!isRecord(entry)) continue;
      const status = typeof entry.status === 'string' ? entry.status : '';
      const reason = typeof entry.reason === 'string' ? entry.reason : '';
      const exitCode = typeof entry.exitCode === 'number' ? ` (exit ${entry.exitCode})` : '';
      const detail = reason ? `: ${reason}` : exitCode;
      coverage.push(`${key} ${status}${detail}`.trim());
    }
  }

  for (const pillar of knownPillars) {
    if (!(pillar in parsed)) continue;
    selected++;
    const report = parsed[pillar];
    if (!isRecord(report)) continue;
    ran++;
    const rawFindings = Array.isArray(report.findings) ? report.findings : [];
    for (const raw of rawFindings) {
      if (!isRecord(raw)) continue;
      const ruleId = typeof raw.ruleId === 'string' ? raw.ruleId : 'unknown';
      const id = typeof raw.id === 'string' || typeof raw.id === 'number' ? String(raw.id) : '';
      const file = typeof raw.file === 'string' ? raw.file : '';
      const line = typeof raw.line === 'number' ? raw.line : undefined;
      const column = typeof raw.column === 'number' ? raw.column : undefined;
      const location = file ? [file, line, column].filter((part) => part !== undefined).join(':') : 'Project';
      const absPath = resolveFindingPath(projectDir, file);
      const rawLevel = raw.level === 'error' || raw.level === 'warn' ? raw.level : undefined;
      const contextualReason = typeof raw.contextualReason === 'string' ? raw.contextualReason : undefined;
      const message = typeof raw.message === 'string' ? raw.message : '';
      const impact = typeof raw.impactLevel === 'string' ? raw.impactLevel : '';
      const fix = parseFix(raw.fix);
      const level = findingLevel(pillar, {
        ruleId,
        message,
        ...(rawLevel ? { level: rawLevel } : {}),
        ...(contextualReason ? { contextualReason } : {}),
      });
      const fixDiff = formatFixDiff(fix);
      const hasChanges = Boolean(fix?.changes.length);
      const fixable = Boolean(raw.fixable === true || hasChanges) && Boolean(id);
      const fixSafety: 'safe' | 'unsafe' | 'none' = !fixable
        ? 'none'
        : fix?.safety === 'unsafe' || fix?.requiresReview
          ? 'unsafe'
          : 'safe';
      const suggestedRecipe = typeof raw.suggestedRecipe === 'string' ? raw.suggestedRecipe : '';
      const checkerShort = checkerShortByPillar[pillar];
      const searchHaystack =
        `${pillar} ${checkerShort} ${ruleId} ${id} ${location} ${message} ${impact} ${suggestedRecipe}`.toLowerCase();
      findings.push({
        pillar,
        checkerShort,
        ruleId,
        id,
        level,
        impact,
        file,
        line,
        column,
        location,
        absPath,
        message,
        fixDiff,
        fixable,
        fixSafety,
        suggestedRecipe,
        fixed: false,
        searchHaystack,
      });
    }
  }

  findings.sort(
    (a, b) =>
      severityRank(a.level) - severityRank(b.level) ||
      a.pillar.localeCompare(b.pillar) ||
      a.location.localeCompare(b.location) ||
      a.ruleId.localeCompare(b.ruleId) ||
      a.id.localeCompare(b.id),
  );

  return { findings, coverage, ran, selected };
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
    helpOpen: false,
    confirmUnsafeId: null,
    statusMessage,
  };
}

export function filterFindings(state: TuiState): TuiFinding[] {
  const needle = state.query.trim().toLowerCase();
  return state.findings.filter((f) => {
    if (state.sevFilter !== 'all' && f.level !== state.sevFilter) return false;
    if (state.checkerFilter !== 'all' && f.pillar !== state.checkerFilter) return false;
    if (state.fixableOnly && (!f.fixable || f.fixed)) return false;
    if (needle && !f.searchHaystack.includes(needle)) return false;
    return true;
  });
}

export function buildVisibleRows(state: TuiState): TuiRow[] {
  const filtered = filterFindings(state);
  if (state.mode === 'flat') {
    return filtered.map((finding) => ({ kind: 'finding', finding, indented: false }));
  }

  const groups = new Map<
    string,
    { key: string; label: string; detail: string; level: 'error' | 'warning' | 'note'; items: TuiFinding[] }
  >();
  for (const item of filtered) {
    const key = state.mode === 'rule' ? `rule:${item.pillar}/${item.ruleId}` : `file:${item.file || 'Project'}`;
    let group = groups.get(key);
    if (!group) {
      const label = state.mode === 'rule' ? `${item.pillar}/${item.ruleId}` : item.file || 'Project';
      const detail = state.mode === 'rule' ? item.message.replaceAll(/[\r\n]+/g, ' ') : '';
      group = { key, label, detail, level: item.level, items: [] };
      groups.set(key, group);
    }
    if (severityRank(item.level) < severityRank(group.level)) group.level = item.level;
    group.items.push(item);
  }

  const sortedGroups = [...groups.values()].sort(
    (a, b) =>
      severityRank(a.level) - severityRank(b.level) ||
      b.items.length - a.items.length ||
      a.label.localeCompare(b.label),
  );

  const rows: TuiRow[] = [];
  for (const group of sortedGroups) {
    const expanded = state.expandedGroups.has(group.key);
    const fixableCount = group.items.filter((f) => f.fixable && !f.fixed).length;
    rows.push({
      kind: 'group',
      key: group.key,
      label: group.label,
      detail: group.detail,
      level: group.level,
      count: group.items.length,
      fixableCount,
      expanded,
    });
    if (expanded) {
      for (const finding of group.items) {
        rows.push({ kind: 'finding', finding, indented: true });
      }
    }
  }
  return rows;
}

export function clampCursor(state: TuiState, rows: readonly TuiRow[], listHeight: number): void {
  const maxCursor = Math.max(0, rows.length - 1);
  if (state.cursor > maxCursor) state.cursor = maxCursor;
  if (state.cursor < 0) state.cursor = 0;
  const visible = Math.max(1, listHeight);
  if (state.cursor < state.scrollTop) state.scrollTop = state.cursor;
  if (state.cursor >= state.scrollTop + visible) state.scrollTop = state.cursor - visible + 1;
  const maxScroll = Math.max(0, rows.length - visible);
  if (state.scrollTop > maxScroll) state.scrollTop = maxScroll;
  if (state.scrollTop < 0) state.scrollTop = 0;
}

export type TuiAction =
  | { type: 'move'; delta: number }
  | { type: 'top' }
  | { type: 'bottom' }
  | { type: 'toggle' }
  | { type: 'cycleMode' }
  | { type: 'cycleSeverity' }
  | { type: 'cycleChecker' }
  | { type: 'toggleFixable' }
  | { type: 'startSearch' }
  | { type: 'setQuery'; query: string }
  | { type: 'endSearch' }
  | { type: 'clearSearch' }
  | { type: 'toggleHelp' }
  | { type: 'markFixed'; id: string }
  | { type: 'setStatus'; message: string }
  | { type: 'requestUnsafeConfirm'; id: string }
  | { type: 'clearConfirm' };

const modes: readonly TuiMode[] = ['rule', 'file', 'flat'];
const severities: readonly TuiSeverityFilter[] = ['all', 'error', 'warning', 'note'];

export function applyAction(state: TuiState, action: TuiAction, listHeight = 20): TuiState {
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
  if (action.type === 'markFixed') {
    next.confirmUnsafeId = null;
    let newlyFixed = 0;
    next.findings = state.findings.map((f) => {
      if (f.id !== action.id || f.fixed) return f;
      newlyFixed++;
      return { ...f, fixed: true };
    });
    if (newlyFixed > 0) next.counts = { ...state.counts, fixed: state.counts.fixed + newlyFixed };
    next.statusMessage = `Fixed #${action.id}.`;
    return next;
  }
  if (action.type === 'toggleHelp') {
    next.helpOpen = !state.helpOpen;
    return next;
  }
  if (action.type === 'startSearch') {
    next.searchActive = true;
    next.helpOpen = false;
    return next;
  }
  if (action.type === 'setQuery') {
    next.query = action.query;
    next.cursor = 0;
    next.scrollTop = 0;
    return next;
  }
  if (action.type === 'endSearch') {
    next.searchActive = false;
    return next;
  }
  if (action.type === 'clearSearch') {
    next.query = '';
    next.searchActive = false;
    next.cursor = 0;
    next.scrollTop = 0;
    return next;
  }
  if (action.type === 'cycleMode') {
    const idx = modes.indexOf(state.mode);
    next.mode = modes[(idx + 1) % modes.length];
    next.cursor = 0;
    next.scrollTop = 0;
    next.detailOpen = false;
    return next;
  }
  if (action.type === 'cycleSeverity') {
    const idx = severities.indexOf(state.sevFilter);
    next.sevFilter = severities[(idx + 1) % severities.length];
    next.cursor = 0;
    next.scrollTop = 0;
    return next;
  }
  if (action.type === 'cycleChecker') {
    const present = [...new Set(state.findings.map((f) => f.pillar))];
    const options: TuiCheckerFilter[] = ['all', ...present];
    const idx = options.indexOf(state.checkerFilter);
    next.checkerFilter = options[(idx + 1) % options.length];
    next.cursor = 0;
    next.scrollTop = 0;
    return next;
  }
  if (action.type === 'toggleFixable') {
    next.fixableOnly = !state.fixableOnly;
    next.cursor = 0;
    next.scrollTop = 0;
    return next;
  }

  const rows = buildVisibleRows(next);
  if (action.type === 'top') {
    next.cursor = 0;
    next.scrollTop = 0;
    return next;
  }
  if (action.type === 'bottom') {
    next.cursor = Math.max(0, rows.length - 1);
    clampCursor(next, rows, listHeight);
    return next;
  }
  if (action.type === 'move') {
    next.cursor = state.cursor + action.delta;
    clampCursor(next, rows, listHeight);
    return next;
  }
  if (action.type === 'toggle') {
    const current = rows[state.cursor];
    if (!current) return next;
    if (current.kind === 'group') {
      const expanded = new Set(state.expandedGroups);
      if (expanded.has(current.key)) expanded.delete(current.key);
      else expanded.add(current.key);
      next.expandedGroups = expanded;
      next.detailOpen = false;
      clampCursor(next, buildVisibleRows(next), listHeight);
    } else {
      next.detailOpen = !state.detailOpen;
    }
    return next;
  }
  return next;
}
