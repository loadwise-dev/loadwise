// The checkers that report from the shared TypeScript pass, and how one pass's findings split into their reports.
import { reportNames } from '../../shared/reporting/checker-names.js';
import { pillarOfRule } from '../../shared/rule-registry.js';
import type { Finding, ScanResult } from '../../shared/types.js';
import type { AnalyzerSkips } from '../types/program-scan.js';
import type { PillarName } from '../../shared/types/pillar-name.js';
import type { SourceCommand } from '../types/source-command.js';

/** A checker the perf engine prints itself: `loadwise perf`, `loadwise rel` or `loadwise a11y`. */
interface EngineCommand {
  command: 'perf' | 'rel' | 'a11y';
  jsonKey: 'performance' | 'reliability' | 'accessibility';
}

const performanceCommand: EngineCommand = { command: 'perf', jsonKey: reportNames.perf };
const reliabilityCommand: EngineCommand = { command: 'rel', jsonKey: reportNames.rel };
const accessibilityCommand: EngineCommand = { command: 'a11y', jsonKey: reportNames.a11y };

const jsonKeyByCommand: Readonly<Record<SourceCommand, PillarName>> = reportNames;

// Findings added after the pass, such as schema and file findings, carry no stamp; their rule decides.
function pillarOfFinding(finding: Finding): PillarName {
  return finding.pillar ?? pillarOfRule(finding.ruleId) ?? 'performance';
}

/** The findings of one pillar, without the stamp that only served the split. */
function takePillar(findings: readonly Finding[], pillar: PillarName): Finding[] {
  const taken = findings.filter((finding) => pillarOfFinding(finding) === pillar);
  for (const finding of taken) delete finding.pillar;
  return taken;
}

// Syntax errors are shared. A failed analyzer affects its own checker and, for the performance
// pass, the reliability rules that still run there.
export function pillarReport(result: ScanResult, pillar: PillarName, failures: AnalyzerSkips): ScanResult {
  const report = { ...result, findings: takePillar(result.findings, pillar) };
  if (pillar !== 'reliability' && report.standaloneCoverage) {
    report.scannedFiles -= report.standaloneCoverage.checked;
    delete report.standaloneCoverage;
  }
  const own = failures[pillar] ?? [];
  const shared = pillar === 'reliability' ? (failures.performance ?? []) : [];
  const standalone = pillar === 'reliability' ? (failures.standaloneReliability ?? []) : [];
  if (own.length || shared.length || standalone.length) {
    // Both analyzers can fail on the same input. Standalone skips and virtual scripts
    // never entered the common source count, so neither should be subtracted here.
    const failed = new Set(
      [...shared, ...own].map(({ file }) => file).filter((file) => !/\.(?:vue|svelte)$/i.test(file)),
    );
    report.scannedFiles -= failed.size;
    report.skippedFiles = [...(report.skippedFiles ?? []), ...shared, ...own, ...standalone];
  }
  return report;
}

export { performanceCommand, reliabilityCommand, accessibilityCommand, jsonKeyByCommand, pillarOfFinding, takePillar };
export type { EngineCommand };
