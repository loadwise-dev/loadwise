// Merges the lcov files of the CI test shards, prints total statement (line) coverage and fails below the gate.
// Usage: node dist/scripts/merge-coverage.js <directory of .info files>. The numbers go to the job summary too.

import fs from 'node:fs';
import path from 'node:path';

// The OpenSSF Best Practices Silver criterion `test_statement_coverage80` asks for at least 80%.
export const MINIMUM_LINE_COVERAGE_PERCENT = 80;

/** Hits per line number, for each source file. */
export type FileCoverage = Map<string, Map<number, number>>;

/** Adds one lcov report. A line seen by several shards keeps its highest hit count. */
export function addLcov(coverage: FileCoverage, lcov: string): boolean {
  let hasLines = false;
  let lines: Map<number, number> | undefined;
  for (const record of lcov.split(/\r?\n/)) {
    if (record.startsWith('SF:')) {
      const file = record.slice('SF:'.length);
      lines = coverage.get(file) ?? new Map();
      coverage.set(file, lines);
    } else if (record.startsWith('DA:') && lines) {
      const [lineNumber, hits] = record.slice('DA:'.length).split(',').map(Number);
      if (Number.isFinite(lineNumber) && Number.isFinite(hits)) {
        hasLines = true;
        lines.set(lineNumber, Math.max(lines.get(lineNumber) ?? 0, hits));
      }
    } else if (record === 'end_of_record') {
      lines = undefined;
    }
  }
  return hasLines;
}

export function totals(coverage: FileCoverage): { found: number; hit: number } {
  let found = 0;
  let hit = 0;
  for (const lines of coverage.values()) {
    found += lines.size;
    for (const hits of lines.values()) if (hits > 0) hit += 1;
  }
  return { found, hit };
}

function main(directory: string): number {
  const reports = fs
    .readdirSync(directory, { recursive: true, encoding: 'utf8' })
    .filter((name) => name.endsWith('.info'));
  if (reports.length === 0) throw new Error(`No .info coverage reports found in ${directory}.`);
  const coverage: FileCoverage = new Map();
  for (const report of reports) {
    if (!addLcov(coverage, fs.readFileSync(path.join(directory, report), 'utf8')))
      throw new Error(`No line coverage records in ${report}.`);
  }

  const { found, hit } = totals(coverage);
  const percent = found === 0 ? 0 : (hit / found) * 100;
  const passed = percent >= MINIMUM_LINE_COVERAGE_PERCENT;
  const summary = [
    '## Test statement coverage',
    '',
    `Line coverage: **${percent.toFixed(2)}%** (${hit} of ${found} lines in ${coverage.size} files, merged from ${reports.length} reports).`,
    `Gate: ${MINIMUM_LINE_COVERAGE_PERCENT}% (${passed ? 'passed' : 'failed'}).`,
    '',
  ].join('\n');
  console.log(summary);
  if (process.env.GITHUB_STEP_SUMMARY) fs.appendFileSync(process.env.GITHUB_STEP_SUMMARY, `${summary}\n`);
  return passed ? 0 : 1;
}

const directory = process.argv[2];
if (process.argv[1] && path.resolve(process.argv[1]) === path.resolve(import.meta.filename)) {
  if (!directory) throw new Error('Usage: merge-coverage <directory of .info files>');
  process.exitCode = main(directory);
}
