// `loadwise perf polyglot` and `loadwise rel polyglot`: the non-JavaScript scan and its report.
import path from 'node:path';
import { parseCommand, showHelp } from '../shared/cli-arguments.js';
import { loadSettings } from '../shared/config.js';
import { rulesByPillar } from '../shared/rule-registry.js';
import { findProjectRoot } from '../shared/nearest-project-root.js';
import {
  parseMinImpact,
  annotateImpact,
  filterMinImpact,
  sortByImpactWithinFiles,
} from '../shared/reporting/impact-levels.js';
import { assignFindingIds } from '../shared/reporting/declared-finding-ids.js';
import { dropSkippedRules } from '../shared/reporting/skipped-rules.js';
import { createTestWriteClassifier } from '../shared/reporting/test-writes.js';
import { withdrawConfirmation } from '../shared/reporting/confidence.js';
import { attachExample } from '../shared/reporting/finding-text.js';
import { reportTextFindings } from '../shared/reporting/automatic-fix-signal.js';
import { printFullReport } from '../shared/reporting/source-text.js';
import { exitCodeWithSkips } from '../shared/reporting/exit-code-with-skips.js';
import { notifyEditor } from '../shared/agent/notify-editor.js';
import { terminalPrinter, terminalSafe } from '../shared/system/terminal-safe.js';
import { CliUsageError } from '../shared/system/sentry.js';
import { checkPolyglot, type PolyglotScan } from './polyglot.js';
import type { Finding } from '../shared/types.js';
import type { LoadwiseSettings } from '../shared/types/settings.js';

type Pillar = 'performance' | 'reliability';

interface ReportOptions {
  pillar: Pillar;
  settings: LoadwiseSettings;
  json: boolean | undefined;
  includeContextual: boolean;
  minImpact: string | undefined;
}

// Findings in test sources are listed only on request, like the other lower-confidence findings.
function selectFindings(findings: Finding[], includeContextual: boolean) {
  const classifyTestWrite = createTestWriteClassifier();
  let contextualCount = 0;
  const selected = findings.filter((finding) => {
    const reason =
      finding.contextualReason ||
      (finding.file === undefined ? undefined : classifyTestWrite(finding.file, finding.ruleId));
    if (!reason) return true;
    finding.contextualReason = reason;
    withdrawConfirmation(finding);
    contextualCount++;
    return includeContextual;
  });
  return { selected, contextualCount };
}

type Report = Omit<PolyglotScan, 'findings'> & {
  findings: Finding[];
  contextualFindingCount?: number;
};

function printReport(report: Report, options: ReportOptions): number {
  const { pillar, settings, json, includeContextual, minImpact } = options;
  assignFindingIds(report.findings, findProjectRoot(path.resolve('.')));
  dropSkippedRules(report, pillar);
  const { selected, contextualCount } = selectFindings(
    settings.apply(report.findings, process.cwd()),
    includeContextual,
  );
  if (contextualCount) report.contextualFindingCount = contextualCount;
  const impactByRule = { ...rulesByPillar.performance.impactByRule, ...rulesByPillar.reliability.impactByRule };
  report.findings = sortByImpactWithinFiles(filterMinImpact(annotateImpact(selected, impactByRule), minImpact));
  for (const finding of report.findings) {
    finding.fixable = false;
    attachExample(finding);
  }
  if (json) console.log(JSON.stringify(report, null, 2));
  else {
    printFullReport(report, { 'include-contextual': includeContextual }, undefined, terminalPrinter(console.log));
    const warningNote = settings.warningNote(report.findings);
    if (warningNote) console.log(warningNote);
    reportTextFindings(report.findings);
  }
  return settings.exitCount(report.findings) ? 1 : 0;
}

// `pillar` picks the rule set: `loadwise perf polyglot` or `loadwise rel polyglot`.
async function runPolyglot(args: readonly string[], pillar: Pillar = 'performance'): Promise<number> {
  const { values, positionals } = parseCommand(args, {
    json: { type: 'boolean' },
    'min-impact': { type: 'string' },
    'loadwise-config': { type: 'string' },
    'include-contextual': { type: 'boolean', default: false },
  });
  if (values.help) {
    const checker = pillar === 'reliability' ? 'rel' : 'perf';
    return showHelp(
      `Usage: loadwise ${checker} polyglot <paths...> [--json] [--all-findings] [--min-impact <level>] [--loadwise-config <file>]\n` +
        'Check non-JavaScript files or directories. Requires the optional ast-grep binary.',
    );
  }
  parseMinImpact(values['min-impact']);
  if (!positionals.length) throw new CliUsageError('Pass at least one file or directory to polyglot.');
  const settings = loadSettings({ directory: process.cwd(), explicit: values['loadwise-config'] });
  const advisoryEnabled = (ruleId: string) => Boolean(values['include-contextual']) && settings.mayEnableRule(ruleId);
  const result = await checkPolyglot(positionals, pillar, settings.isIgnored, advisoryEnabled);
  // The exit status checks skipped-file arrays. Successful polyglot JSON retains its numeric zero.
  const { skippedFiles } = result;
  if (!values.json) {
    for (const { file, reason } of skippedFiles || []) {
      console.error(terminalSafe(`Note: ${file} was skipped (${reason}).`));
    }
  }
  const code = printReport(result, {
    pillar,
    settings,
    json: values.json,
    includeContextual: values['include-contextual'] ?? false,
    minImpact: values['min-impact'],
  });
  notifyEditor(positionals.length === 1 ? positionals[0] : process.cwd());
  return exitCodeWithSkips({ skippedFiles: skippedFiles || undefined }, code);
}

export { runPolyglot };
