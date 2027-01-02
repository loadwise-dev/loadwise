import { createHash } from 'node:crypto';
import { packageManifest } from '../package-root.js';
import type { ReportEntry } from '../types/report-formats.js';
import {
  findingFileFor,
  findingLevel,
  positivePosition,
  repositoryPathFor,
  type FindingFileLookup,
} from './finding-location.js';
import { coverageNotes, escapeMarkup, reportRows } from './report-rows.js';

function attribute(text: string): string {
  return escapeMarkup(text).replaceAll('\n', '&#10;').replaceAll('\r', '&#13;').replaceAll('\t', '&#9;');
}

function entryFindingFile(entry: ReportEntry) {
  return findingFileFor(
    repositoryPathFor(entry.root, entry.repositoryDirectory, entry.workspace),
    entry.repositoryDirectory ?? entry.root,
    entry.workspace,
  );
}

// A finding with no file in the repository (a dependency or project-level finding) is attached to line 1 of
// the project's fallback file, as SARIF and the GitHub annotations do, so these reports do not drop it.
function locatedRows(entry: ReportEntry) {
  const findingFile = entryFindingFile(entry);
  return (entry.report?.findings ?? []).flatMap((finding) => {
    const located = findingFile(finding.file);
    if (!located) return [];
    return [
      {
        finding,
        pillar: entry.pillar,
        level: findingLevel(entry.pillar, finding),
        file: located.path,
        line: located.fallback ? 1 : positivePosition(finding.line),
        column: located.fallback ? 1 : positivePosition(finding.column),
      },
    ];
  });
}

const coverageSource = 'loadwise.coverage';

// Missing coverage, such as an incomplete checker, would otherwise leave a problem list that reads as a
// clean pass. A note without a file in the repository goes on the fallback file, like a file-less finding.
// A pillar that does not apply to the project is no gap and is left out.
function locatedCoverage(entry: ReportEntry) {
  let findingFile: FindingFileLookup | undefined;
  return coverageNotes(entry).flatMap((note) => {
    if (note.notApplicable) return [];
    if (note.file !== undefined) return [{ ...note, file: note.file }];
    findingFile ??= entryFindingFile(entry);
    const file = findingFile(undefined)?.path;
    return file === undefined ? [] : [{ ...note, file }];
  });
}

function gitlabCoverage(entry: ReportEntry) {
  return locatedCoverage(entry).map(({ pillar, file, reason }) => ({
    description: reason,
    check_name: coverageSource,
    fingerprint: createHash('sha256')
      .update(JSON.stringify([pillar, file, coverageSource, reason]))
      .digest('hex'),
    severity: 'info',
    location: { path: file, lines: { begin: 1 } },
  }));
}

const gitlabSeverity = { low: 'minor', medium: 'major', high: 'critical', critical: 'blocker' };

export function formatGitlab(entries: readonly ReportEntry[]): string {
  const firstColumn = new Map<string, number>();
  const fallbacks: { index: number; column: number }[] = [];
  const problems = entries.flatMap(locatedRows).map(({ finding, file, line, column, level, pillar }, index) => {
    let fingerprint = finding.id;
    if (fingerprint == null) {
      fingerprint = createHash('sha256')
        .update(JSON.stringify([pillar, file, finding.ruleId, line, finding.message]))
        .digest('hex');
      firstColumn.set(fingerprint, Math.min(firstColumn.get(fingerprint) ?? column, column));
      fallbacks.push({ index, column });
    }
    const severity =
      level === 'note'
        ? 'info'
        : finding.impactLevel
          ? gitlabSeverity[finding.impactLevel]
          : level === 'error'
            ? 'major'
            : 'minor';
    return {
      description: finding.message,
      check_name: finding.ruleId,
      fingerprint,
      severity,
      location: { path: file, lines: { begin: line } },
    };
  });
  // Keep the legacy fingerprint at the leftmost position regardless of report order.
  for (const { index, column } of fallbacks) {
    const problem = problems[index];
    const legacy = problem.fingerprint;
    if (column > (firstColumn.get(legacy) ?? column)) {
      problem.fingerprint = createHash('sha256')
        .update(JSON.stringify([legacy, column]))
        .digest('hex');
    }
  }
  return JSON.stringify([...problems, ...entries.flatMap(gitlabCoverage)], null, 2);
}

const xml = '<?xml version="1.0" encoding="UTF-8"?>';

export function formatJunit(entries: readonly ReportEntry[]): string {
  let caseCount = 0;
  let failureCount = 0;
  const suites = entries.map((entry) => {
    const rows = reportRows(entry);
    const coverage = coverageNotes(entry);
    caseCount += rows.length + coverage.length;
    failureCount += rows.length;
    const failures = rows.map(({ finding, file, level }, index) => {
      const label = `${finding.ruleId} (${file ?? 'project'}:${positivePosition(finding.line)}) #${index + 1}`;
      const location = file ? ` file="${attribute(file)}"` : '';
      return (
        `<testcase classname="loadwise.${entry.pillar}" name="${attribute(label)}"${location}>` +
        `<failure type="${level}">${escapeMarkup(finding.message)}</failure></testcase>`
      );
    });
    const skipped = coverage.map(({ file, reason }, index) => {
      const location = file ? ` file="${attribute(file)}"` : '';
      return (
        `<testcase classname="loadwise.${entry.pillar}" name="Coverage #${index + 1}"${location}>` +
        `<skipped message="${attribute(reason)}"/></testcase>`
      );
    });
    return (
      `<testsuite name="${entry.pillar}" tests="${rows.length + coverage.length}" failures="${rows.length}" skipped="${coverage.length}">` +
      [...failures, ...skipped].join('\n') +
      '</testsuite>'
    );
  });
  return `${xml}\n<testsuites tests="${caseCount}" failures="${failureCount}">\n${suites.join('\n')}\n</testsuites>`;
}

export function formatCheckstyle(entries: readonly ReportEntry[]): string {
  const files = new Map<string, string[]>();
  function add(file: string, error: string): void {
    const errors = files.get(file) ?? [];
    errors.push(error);
    files.set(file, errors);
  }
  for (const entry of entries) {
    for (const { finding, file, line, column, level } of locatedRows(entry)) {
      add(
        file,
        `<error line="${line}" column="${column}"` +
          ` severity="${level === 'note' ? 'info' : level}" message="${attribute(finding.message)}"` +
          ` source="loadwise.${entry.pillar}.${attribute(finding.ruleId)}"/>`,
      );
    }
    for (const note of locatedCoverage(entry)) {
      add(
        note.file,
        `<error line="1" severity="warning" message="${attribute(note.reason)}" source="${coverageSource}"/>`,
      );
    }
  }
  const blocks = [...files].map(([file, errors]) => `<file name="${attribute(file)}">\n${errors.join('\n')}\n</file>`);
  return `${xml}\n<checkstyle version="${packageManifest.version}">\n${blocks.join('\n')}\n</checkstyle>`;
}
