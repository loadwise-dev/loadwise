// The report of `loadwise sec deps` and `loadwise sec polyglot`: finding ids, contextual selection and examples, then
// text or JSON output and the exit code. `contractRules` are the rule ids that `--fail-on contract` enforces.
import path from 'node:path';
import { filterMinImpact, sortByImpactWithinFiles } from './impact-levels.js';
import { applyBaselineOptions, baselineNoteLines } from './baseline.js';
import { resolveFormat, renderReports } from '../formats/index.js';
import { impactByRule } from '../rules/security/rule-ids.js';
import type { Finding } from '../types.js';
import type { BaselineFiltered } from '../types/baseline.js';
import type { OutputFormat } from '../types/report-formats.js';
import type { SourceReportResult, SourceReportValues } from '../types/source-report.js';
import { findProjectRoot } from '../nearest-project-root.js';
import { terminalPrinter, terminalSafe } from '../system/terminal-safe.js';
import { assignFindingIds } from './declared-finding-ids.js';
import { hiddenFindingsLine, printFindingSections } from './needs-review.js';
import { attachExample, printFindings } from './finding-text.js';
import { createTestWriteClassifier } from './test-writes.js';
import { withdrawConfirmation } from './confidence.js';
import { incompleteDependencyCoverage } from '../../security/deps/scan.js';

type LinePrinter = (line: string) => void;

// Ids hash paths relative to the project root, so they match whichever folder the check runs from.
function findingRoot(project?: string): string {
  return findProjectRoot(path.resolve(project ?? '.'));
}

function selectFindings(result: SourceReportResult, values: SourceReportValues): Finding[] {
  if (values.settings) result.findings = values.settings.apply(result.findings, process.cwd());
  result.findings = result.findings.filter((finding: Finding) => !values.ignore.includes(finding.ruleId));
  if (values['include-contextual'] !== undefined) {
    const classifyTestWrite = createTestWriteClassifier();
    let contextualCount = 0;
    result.findings = result.findings.filter((finding: Finding) => {
      const reason = finding.contextualReason || classifyTestWrite(finding.file ?? '', finding.ruleId);
      if (!reason) return true;
      finding.contextualReason = reason;
      withdrawConfirmation(finding);
      contextualCount++;
      return values['include-contextual'];
    });
    if (contextualCount) result.contextualFindingCount = contextualCount;
  }
  for (const finding of result.findings) finding.impactLevel ??= impactByRule[finding.ruleId];
  result.findings = sortByImpactWithinFiles(filterMinImpact(result.findings, values['min-impact']));
  return result.findings;
}

function printResult(
  result: SourceReportResult,
  values: SourceReportValues,
  contractRules: ReadonlySet<string>,
): number {
  // Ids are assigned before filtering, so collision suffixes do not depend on which findings are
  // shown.
  const idRoot = findingRoot(values.project);
  assignFindingIds(result.findings, idRoot);
  selectFindings(result, values);
  const format = resolveFormat(values);
  const incomplete = incompleteDependencyCoverage(result);
  const skippedFile = result.skippedFiles?.[0];
  const baselineGap =
    incomplete ?? incompleteDependencyCoverage(result, true) ?? (skippedFile && `the scan skipped ${skippedFile.file}`);
  const baselineOptions = values.baselineOptions ?? {};
  const blockBaselineWrite = baselineGap && baselineOptions.writeBaseline && !baselineOptions.baseline;
  if (blockBaselineWrite) console.error(terminalSafe(`Cannot write the security baseline because ${baselineGap}.`));
  const baseline = applyBaselineOptions({
    options: {
      ...baselineOptions,
      ...(blockBaselineWrite && { writeBaseline: undefined }),
      ...(baselineGap && { partialScan: true }),
    },
    pillar: 'security',
    findings: result.findings,
    skippedFiles: result.skippedFiles,
    projectRoot: values.projectDirectory,
    absoluteFileOf: (finding: Finding) => path.resolve(finding.file ?? ''),
    idRoot,
  });
  if (baseline && 'written' in baseline) {
    const message = `Wrote ${baseline.written} finding(s) to ${path.relative(process.cwd(), baseline.file) || baseline.file}.`;
    (format === 'text' ? console.log : console.error)(message);
    return 0;
  }
  if (baseline) {
    result.findings = baseline.findings;
    result.baselineHidden = baseline.hidden;
    result.baselineStale = baseline.stale;
  }
  const isContract = ({ ruleId }: Finding): boolean => contractRules.has(ruleId);
  const contractOnly = values['fail-on'] === 'contract';
  if (contractOnly) {
    result.contractFindingCount = result.findings.filter(isContract).length;
  }
  for (const finding of result.findings) {
    finding.fixable = Boolean(finding.fix);
    attachExample(finding);
  }
  printSourceReport(result, values, baseline, { format, incomplete });
  const exitCount =
    values.settings?.exitCount(result.findings, contractOnly ? isContract : undefined) ??
    (contractOnly
      ? result.contractFindingCount
      : result.findings.filter((finding: Finding) => !finding.contextualReason).length);
  if (incomplete || blockBaselineWrite) return 2;
  return exitCount ? 1 : 0;
}

function printSourceReport(
  result: SourceReportResult,
  values: SourceReportValues,
  baseline: BaselineFiltered | undefined,
  { format, incomplete }: { format: OutputFormat; incomplete: string | undefined },
): void {
  if (format === 'json') console.log(JSON.stringify(result, null, 2));
  else if (format !== 'text') {
    const output = renderReports(format, [
      {
        pillar: 'security',
        root: process.cwd(),
        repositoryDirectory: values.projectDirectory,
        report: result,
        coverage: incomplete ? { status: 'incomplete', reason: incomplete } : undefined,
      },
    ]);
    if (output) console.log(output);
  } else {
    printTextSummary(result, values, terminalPrinter(console.log));
    if (baseline) for (const line of baselineNoteLines(baseline)) console.log(line);
    const warningNote = values.settings?.warningNote(result.findings);
    if (warningNote) console.log(warningNote);
  }
}

function printTextSummary(result: SourceReportResult, values: SourceReportValues, print: LinePrinter): void {
  printFindingSections(
    result.findings,
    values['include-contextual'],
    (group) => printFindings(group, undefined, print),
    print,
  );
  const summary = `${result.scannedFiles} file(s) checked, ${result.findings.length} finding(s)`;
  print(
    values['fail-on'] === 'contract'
      ? `${summary}, ${result.contractFindingCount} enforced by --fail-on contract.`
      : summary + '.',
  );
  if (result.contextualFindingCount && !values['include-contextual']) {
    print(hiddenFindingsLine(result.contextualFindingCount, { triage: true }));
  }
}

export { printResult };
