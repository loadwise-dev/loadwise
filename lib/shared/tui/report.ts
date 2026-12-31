import fs from 'node:fs';
import path from 'node:path';
import { recipePreview } from '../recipe-preview.js';
import { findingLevel } from '../formats/finding-location.js';
import { formatFixDiff } from '../formats/fix-diff.js';
import { needsFixReview } from '../fix/review-fix-mode.js';
import { reportNames } from '../reporting/checker-names.js';
import { reportedSkipCount } from '../reporting/scan-response.js';
import { isRecord } from '../system/is-record.js';
import type { FindingFix, FixChange } from '../types.js';
import type { FormatPillar } from '../types/report-formats.js';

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

export function severityRank(level: 'error' | 'warning' | 'note'): number {
  if (level === 'error') return 0;
  if (level === 'warning') return 1;
  return 2;
}

function parseFixChange(raw: unknown): FixChange | undefined {
  if (!isRecord(raw) || typeof raw.before !== 'string' || typeof raw.after !== 'string') return undefined;
  if (typeof raw.file !== 'string' || !raw.file.trim()) return undefined;
  if (typeof raw.line !== 'number' || !Number.isSafeInteger(raw.line) || raw.line < 1) return undefined;
  return {
    file: raw.file,
    line: raw.line,
    before: raw.before,
    after: raw.after,
  };
}

function parseFix(raw: unknown): FindingFix | undefined {
  if (!isRecord(raw)) return undefined;
  if (raw.requiresReview !== undefined && typeof raw.requiresReview !== 'boolean') return undefined;
  if (raw.requiresExplicitSelection !== undefined && typeof raw.requiresExplicitSelection !== 'boolean')
    return undefined;
  const changes: FixChange[] = [];
  if (Array.isArray(raw.changes)) {
    for (const item of raw.changes) {
      const change = parseFixChange(item);
      if (!change) return undefined;
      changes.push(change);
    }
  }
  const safety = raw.safety === 'unsafe' ? 'unsafe' : raw.safety === 'safe' ? 'safe' : undefined;
  return {
    changes,
    ...(typeof raw.note === 'string' ? { note: raw.note } : {}),
    requiresReview: raw.requiresReview === true,
    requiresExplicitSelection: raw.requiresExplicitSelection === true,
    ...(safety ? { safety } : {}),
  };
}

function resolveFindingPath(projectDir: string, file: string, cwd: string): string {
  if (!file) return '';
  if (path.isAbsolute(file)) return path.normalize(file);
  const fromProject = path.resolve(projectDir, file);
  if (projectDir === cwd) return fromProject;
  const fromCwd = path.resolve(cwd, file);
  if (fromProject === fromCwd || fs.existsSync(fromProject)) return fromProject;
  if (fs.existsSync(fromCwd)) return fromCwd;
  return fromProject;
}

function fixSafetyFor(id: string, fix: FindingFix | undefined): TuiFinding['fixSafety'] {
  if (!id || !fix?.changes.length) return 'none';
  // Bulk mode must not infer safety from an older report's fixable flag.
  return fix.safety === 'safe' && !needsFixReview(fix) ? 'safe' : 'unsafe';
}

type FindingSource = Pick<TuiFinding, 'ruleId' | 'pillar' | 'checkerShort' | 'file' | 'absPath'>;

function parseFinding(raw: Record<string, unknown>, source: FindingSource): TuiFinding {
  const { ruleId, pillar, checkerShort, file, absPath } = source;
  const id = typeof raw.id === 'string' || typeof raw.id === 'number' ? String(raw.id) : '';
  const line = typeof raw.line === 'number' ? raw.line : undefined;
  const column = typeof raw.column === 'number' ? raw.column : undefined;
  const location = file ? [file, line, column].filter((part) => part !== undefined).join(':') : 'Project';
  const message = typeof raw.message === 'string' ? raw.message : '';
  const impact = typeof raw.impactLevel === 'string' ? raw.impactLevel : '';
  const fix = parseFix(raw.fix);
  const level = findingLevel(pillar, {
    ruleId,
    message,
    level: raw.level,
    contextualReason: typeof raw.contextualReason === 'string' ? raw.contextualReason : undefined,
  });
  const fixDiff = formatFixDiff(fix);
  const fixSafety = raw.fixable === false ? 'none' : fixSafetyFor(id, fix);
  const suggestedRecipe =
    fixSafety === 'none' && typeof raw.suggestedRecipe === 'string' && recipePreview(raw.suggestedRecipe)
      ? raw.suggestedRecipe
      : '';
  const searchHaystack =
    `${pillar} ${checkerShort} ${ruleId} #${id} ${location} ${message} ${impact} ${suggestedRecipe}`.toLowerCase();
  return {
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
    fixable: fixSafety !== 'none',
    fixSafety,
    suggestedRecipe,
    fixed: false,
    searchHaystack,
  };
}

function coverageNotes(coverageMap: unknown = {}): string[] {
  if (!isRecord(coverageMap)) throw new Error('Invalid checker coverage.');
  return Object.entries(coverageMap).map(([key, entry]) => {
    if (!isRecord(entry) || (entry.status !== 'incomplete' && entry.status !== 'not-applicable'))
      throw new Error(`Invalid ${key} coverage.`);
    const reason = typeof entry.reason === 'string' ? entry.reason : '';
    const exitCode = typeof entry.exitCode === 'number' ? ` (exit ${entry.exitCode})` : '';
    return `${key} ${entry.status}${reason ? `: ${reason}` : ''}${exitCode}`;
  });
}

function checkerFindings(
  parsed: Record<string, unknown>,
  pillar: FormatPillar,
  coverage: string[],
): readonly unknown[] | null {
  const report = parsed[pillar];
  const hasCoverage = isRecord(parsed._coverage) && Object.hasOwn(parsed._coverage, pillar);
  if (report === null) {
    if (!hasCoverage) coverage.push(`${pillar} incomplete: no report`);
    return null;
  }
  if (!isRecord(report) || !Array.isArray(report.findings)) throw new Error(`Invalid ${pillar} report.`);
  const skipped = reportedSkipCount(report.skippedFiles);
  if (skipped === undefined) throw new Error(`Invalid ${pillar} skipped files.`);
  if (skipped && !hasCoverage) {
    coverage.push(`${pillar} skipped ${skipped} file${skipped === 1 ? '' : 's'}`);
  }
  return report.findings;
}

export function parseCheckJsonToTuiFindings(rawJson: string, projectDir: string): TuiParsedReport {
  const parsed: unknown = JSON.parse(rawJson);
  if (!isRecord(parsed)) throw new Error('Expected a Loadwise check report.');
  const findings: TuiFinding[] = [];
  const coverage = coverageNotes(parsed._coverage);
  const filePaths = new Map<string, string>();
  const cwd = process.cwd();
  const projectRoot = path.resolve(cwd, projectDir);
  let ran = 0;
  let selected = 0;

  for (const [checkerShort, pillar] of Object.entries(reportNames)) {
    if (!(pillar in parsed)) continue;
    selected++;
    const rows = checkerFindings(parsed, pillar, coverage);
    if (rows === null) continue;
    ran++;
    for (let index = 0; index < rows.length; index++) {
      const raw = rows[index];
      if (!isRecord(raw) || typeof raw.ruleId !== 'string' || !raw.ruleId.trim()) {
        throw new Error(`Invalid ${pillar} finding ${index + 1}. Expected a non-empty ruleId.`);
      }
      const file = typeof raw.file === 'string' ? raw.file : '';
      let absolutePath = filePaths.get(file);
      if (absolutePath === undefined) {
        absolutePath = resolveFindingPath(projectRoot, file, cwd);
        filePaths.set(file, absolutePath);
      }
      findings.push(parseFinding(raw, { ruleId: raw.ruleId, pillar, checkerShort, file, absPath: absolutePath }));
    }
  }

  if (!selected) throw new Error('No checker reports found.');
  findings.sort(
    (left, right) =>
      severityRank(left.level) - severityRank(right.level) ||
      left.pillar.localeCompare(right.pillar) ||
      left.file.localeCompare(right.file) ||
      (left.line ?? 0) - (right.line ?? 0) ||
      (left.column ?? 0) - (right.column ?? 0) ||
      left.ruleId.localeCompare(right.ruleId) ||
      left.id.localeCompare(right.id),
  );

  return { findings, coverage, ran, selected };
}
