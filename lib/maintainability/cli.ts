import fs from 'node:fs';
import path from 'node:path';
import { configuredLimits } from './quality/limits.js';
import { exampleFor } from './examples.js';
import { impactByRule } from '../shared/rules/maintainability/rule-ids.js';
import {
  annotateImpact,
  filterMinImpact,
  parseMinImpact,
  sortByImpactWithinFiles,
} from '../shared/reporting/impact-levels.js';
import { fixLines } from './cli/fix-text.js';
import { loadSettings } from '../shared/config.js';
import { parseMaintainabilityArguments } from './cli/scan-arguments.js';
import { selectGoEngine } from '../shared/system/go-binary.js';
import { withProbeSnapshot } from '../shared/system/probe-snapshot.js';
import { resolveFormat, renderReports } from '../shared/formats/index.js';
import { reportTextFindings } from '../shared/reporting/automatic-fix-signal.js';
import { reportRulePackFingerprint } from '../shared/reporting/rule-pack-fingerprint.js';
import { contractRules } from '../shared/formats/contract-rules.js';
import { quoteArgument } from '../shared/system/shell-argument.js';
import { exitCodeWithSkips } from '../performance/cli/scan-outcome.js';
import type { ImpactLevel, Finding } from '../shared/types.js';
import type { BaselineFiltered, BaselineWritten } from '../shared/types/baseline.js';
import type { BaselineFlagOptions } from '../shared/types/baseline.js';
import type { OutputFormat } from '../shared/types/report-formats.js';
import type { LoadwiseSettings } from '../shared/types/settings.js';
import { hiddenFindingsLine, printFindingSections } from '../shared/reporting/needs-review.js';
import type { ChangedRanges } from '../shared/types/changed-lines.js';
import type { SourceLocation } from './types/polyglot-scan.js';
import type { MaintainabilityPolicy } from './types/policy.js';
import type { GraphScan, MaintainabilityReport, PreviewInputs, PreviewScan } from './types/scan-report.js';
import { readChangedRanges, filterToChangedLines } from './cli/changed-lines.js';
import { enableCompileCache } from 'node:module';
import { assignFindingIds } from './cli/finding-ids.js';
import { findingReason, groupByReason } from '../shared/reporting/reason-groups.js';
import { notifyEditor } from '../shared/agent/notify-editor.js';
import { printTerminalLine } from '../shared/system/terminal-safe.js';
import { relativePosix } from '../shared/system/posix-path.js';

// The command-line values `loadwise maint` reads.
interface ScanValues {
  help?: boolean;
  json?: boolean;
  format?: string;
  config?: string;
  'loadwise-config'?: string;
  ignore: string[];
  graph?: string;
  engine?: string;
  'include-contextual'?: boolean;
  'fail-on'?: string;
  'min-impact'?: string;
  staged?: boolean;
  'changed-since'?: string;
  fix?: boolean;
  yes?: boolean;
  only: string[];
  'fix-selection'?: string;
  comments?: boolean;
  'no-comments'?: boolean;
  'no-format'?: boolean;
  workspace: string[];
}

interface HelpRequest {
  help: true;
}

interface ParsedScanOptions {
  help?: undefined;
  values: ScanValues;
  directory: string | undefined;
  format: OutputFormat;
  minImpact: ImpactLevel | undefined;
  failOn: string;
  baselineOptions: BaselineFlagOptions;
  onlyIds: string[];
}

type InScope = (file: string) => boolean;

interface ScanProjectResult extends PreviewInputs {
  report: MaintainabilityReport;
  policy: MaintainabilityPolicy;
  settings: LoadwiseSettings;
}

interface TextReportContext {
  root: string;
  directory: string | undefined;
  values: ScanValues;
  baseline: BaselineFiltered | undefined;
  settings: LoadwiseSettings;
  policy: MaintainabilityPolicy;
}

interface PrintContext extends TextReportContext {
  format: OutputFormat;
  changes: ChangedRanges | undefined;
}

const help = `Usage:
  loadwise maint [directory] [options]
  loadwise maint [directory] --graph <modules.json> [options]
  loadwise maint agent init [options]

Scan options
  --workspace <name|path>  --config <policy-file>  --loadwise-config <file>
  --staged | --changed-since <git-ref>  --ignore <rule-id>
  --json | --format <text|json|sarif|github>  --all-findings  (older name: --include-contextual)
  --min-impact <low|medium|high|critical>  --fail-on <all|contract>
  --baseline [file] | --write-baseline [file]
  --fix [--yes | --only <ids>] [--no-comments] [--no-format]

A loadwise.config.json in the directory also applies: its "maintainability" section holds the policy (--config names a policy file instead), and its ignore, rules and overrides filter the findings; --loadwise-config names another file. --ignore drops a rule's findings.
The default directory is the current folder. Source mode discovers supported files.
Graph mode accepts project-relative files and dependency edges from any language.
Findings with a safe rewrite carry it as a diff, and as "fix" in --json output.
--fix shows each available code fix and asks before applying it; --fix --yes applies every one without asking.
If a selected fix can no longer be applied, the command exits 2. Rerun the scan to refresh the fixes.
--fix --only id1,id2 applies exactly those findings' fixes without asking; with --json it prints { applied, alreadyApplied, failed }.
--fix adds a "// Loadwise <rule-id>: <why>" comment above each fixed statement and formats the changed lines with the project's Prettier; --no-comments and --no-format turn these off.
Every finding has a stable id (shown as #id); a failed --only id exits 2.
Changed-lines mode: --staged reports only findings on lines added or changed in the git index; --changed-since <git-ref> does the same since the point where the current branch left that ref.
Only changed files are analysed there (duplicate-implementation and cycles through unchanged files are skipped unless many files changed, which runs the full scan), and --fail-on defaults to all.
agent init writes one block of instructions for AI coding agents, covering every checker, into AGENTS.md and imports it from CLAUDE.md. With loadwise installed in the project, it also registers the after-edit hook and the MCP server for each detected AI coding tool; --tools adds tools without a project folder, --global adds global-only configurations, --no-edit-hooks and --no-mcp skip them, --edit-hooks off and --mcp off remove them.
agent init --hook installs one git pre-commit hook that runs \`loadwise check --staged\`: block fails the commit on findings, warn only prints them, off removes the hook. --hook alone means warn.
--write-baseline records the current findings in loadwise-baseline.json at the project root (or the given file); --baseline hides them so only new findings are reported and reports how many were hidden.
The baseline file has one section per checker, shared with loadwise perf and loadwise check; entries are matched by rule, file and flagged code, not line number.
Add "// loadwise-reviewed <rule-id> -- <reason>" on the line above a finding to mark it as reviewed.
--min-impact reports only findings at that impact level or above; the rest do not count toward the exit code.
By default, only declared folder or query contracts fail CI. Exit codes are 0, 1 (threshold met), 2 (invalid input).`;

// Prints each rule's example once so output stays short when many findings share a rule.
function printFixOnce(ruleId: string, printedRules: Set<string>): void {
  const example = exampleFor(ruleId);
  if (!example || printedRules.has(ruleId)) return;
  printedRules.add(ruleId);
  console.log('  Example (generic, adapt it to this code):');
  for (const line of example.before) console.log('    - ' + line);
  for (const line of example.after) console.log('    + ' + line);
}

// Additive field: existing consumers ignore it.
function addExample(finding: Finding): void {
  const example = exampleFor(finding.ruleId);
  if (example) finding.example = example;
}

// The same directory and policy make `--fix --only` rescan what was reported, so the ids it is
// given still match.
function fixAllCommand(directory: string | undefined, values: ScanValues): string {
  const inputs = [
    ...(directory && directory !== '.' ? [directory] : []),
    ...(values.config === undefined ? [] : ['--config', values.config]),
    ...(values['loadwise-config'] === undefined ? [] : ['--loadwise-config', values['loadwise-config']]),
    ...values.workspace.flatMap((workspace: string) => ['--workspace', workspace]),
    ...values.ignore.flatMap((rule: string) => ['--ignore', rule]),
    ...(values.engine === 'go' ? ['--engine', 'go'] : []),
    ...(values.staged ? ['--staged'] : []),
    ...(values['changed-since'] === undefined ? [] : ['--changed-since', values['changed-since']]),
  ];
  return ['npx loadwise maint', ...inputs.map(quoteArgument)].join(' ');
}

// Read git before loading TypeScript when no supported source changed.
function readChanges(root: string, values: ScanValues): ChangedRanges | undefined {
  if (!values.staged && values['changed-since'] === undefined) return undefined;
  if (values.staged && values['changed-since'] !== undefined)
    throw new Error('Pass --staged or --changed-since, not both.');
  if (values.graph !== undefined) throw new Error('--staged and --changed-since cannot be combined with --graph.');
  return readChangedRanges(root, {
    staged: values.staged,
    since: values['changed-since'],
  });
}

// Folders of the --workspace packages, relative to the scanned root, or undefined when no package
// was chosen.
async function selectedWorkspaceFolders(root: string, selectors: readonly string[]): Promise<string[] | undefined> {
  if (!selectors.length) return undefined;
  const { discoverWorkspaces } = await import('../shared/workspaces.js');
  const { packages, withoutConfig } = discoverWorkspaces(root, selectors);
  return [...packages, ...withoutConfig].map(({ directory }) => relativePosix(root, directory));
}

function parseScanOptions(args: string[]): HelpRequest | ParsedScanOptions {
  const { values, positionals, baselineOptions } = parseMaintainabilityArguments(args);
  const onlyIds = values.only
    .flatMap((list: string) => list.split(','))
    .map((id) => id.trim())
    .filter(Boolean);
  if (values.help) {
    return { help: true };
  }
  const changedMode = Boolean(values.staged) || values['changed-since'] !== undefined;
  if (values.engine !== undefined && !['go', 'js', 'auto'].includes(values.engine))
    throw new Error('--engine must be auto, js or go.');
  // A hook should stop on any new finding it reports, not only on declared contracts.
  const failOn = values['fail-on'] ?? (changedMode ? 'all' : 'contract');
  if (positionals.length > 1 || !['all', 'contract'].includes(failOn)) {
    throw new Error('Pass one directory and --fail-on contract or all.');
  }
  const minImpact = parseMinImpact(values['min-impact']);
  const format = resolveFormat(values);
  if (['sarif', 'github'].includes(format) && values.fix)
    throw new Error('--format sarif and github cannot be combined with --fix.');
  if (values.only.length && !values.fix) throw new Error('--only is only valid with --fix.');
  if (values.only.length && !onlyIds.length) throw new Error('--only needs at least one finding id.');
  if (values.fix && (values.graph !== undefined || (format === 'json' && !onlyIds.length)))
    throw new Error('--fix cannot be combined with --graph, or with --json unless --only is given.');
  if (values.yes && !values.fix) throw new Error('--yes is only valid with --fix.');
  if (values['fix-selection'] !== undefined && (values.fix || format !== 'json'))
    throw new Error('--fix-selection is only valid with --json and without --fix.');
  if ((values.comments || values['no-comments'] || values['no-format']) && !values.fix)
    throw new Error('--comments, --no-comments and --no-format are only valid with --fix.');
  if ((baselineOptions.baseline || baselineOptions.writeBaseline) && values.fix) {
    throw new Error('--baseline and --write-baseline cannot be combined with --fix.');
  }
  if (baselineOptions.writeBaseline && changedMode) {
    throw new Error('--write-baseline records every finding; it cannot be combined with --staged or --changed-since.');
  }
  return { values, directory: positionals[0], format, minImpact, failOn, baselineOptions, onlyIds };
}

async function reportEmptyChanges(root: string, format: OutputFormat, onlyIds: string[]): Promise<number> {
  if (onlyIds.length) {
    const { applyChosenFixes } = await import('../shared/fix/checker-fix-maint.js');
    return applyChosenFixes([], onlyIds, root, {
      json: format === 'json',
    });
  }
  const report = { mode: 'source', scannedFiles: 0, findings: [], contractFindingCount: 0 };
  if (format === 'json') console.log(JSON.stringify(report));
  if (format === 'sarif') console.log(renderReports(format, [{ pillar: 'maintainability', root, report }]));
  return 0;
}

async function scanProject(
  root: string,
  values: ScanValues,
  {
    changes,
    inScope,
    previewIdentifiers,
  }: {
    changes: ChangedRanges | undefined;
    inScope: InScope | undefined;
    previewIdentifiers: boolean;
  },
): Promise<ScanProjectResult> {
  enableCompileCache?.();
  const { loadPolicy, checkImportedGraph } = await import('./project.js');
  const settings = loadSettings({ directory: root, explicit: values['loadwise-config'], ignore: values.ignore });
  const policy = loadPolicy(values.config, settings.maintainability);
  policy.declarativeRules = settings.declarativeRules;
  if (settings.filename) policy.limitsFor = configuredLimits(settings, root, policy.limits);
  // Ignored files leave file discovery, so duplicates, cycles and boundaries never see them.
  const { isIgnored } = settings;
  if (isIgnored) policy.isIgnored = (file, subtree) => isIgnored(root, file, subtree);
  const scanResult: PreviewScan | GraphScan = changes
    ? await (
        await import('./scan-changed.js')
      ).scanChangedFiles(root, policy, [...changes.keys()], {
        inScope,
        indexIdentifiers: true,
        mayEnableRule: (ruleId) => settings.mayEnableRule(ruleId),
      })
    : values.graph !== undefined
      ? checkImportedGraph(values.graph, policy)
      : await (
          await import('./scan.js')
        ).scanSources(root, policy, { inScope, indexIdentifiers: true }, previewIdentifiers);
  const { report, ignoredAllSources, ...previewInputs } = withoutSourceDetails(scanResult);
  if (ignoredAllSources && !changes) {
    console.error(`Note: every source file matches "ignore" in ${settings.filename}; no files were left to check.`);
  }
  if (inScope)
    report.findings = report.findings.filter((finding) => finding.file !== undefined && inScope(finding.file));
  report.findings.sort(
    (left, right) =>
      (left.file ?? '').localeCompare(right.file ?? '') ||
      (left.line ?? 0) - (right.line ?? 0) ||
      (left.column ?? 0) - (right.column ?? 0) ||
      left.ruleId.localeCompare(right.ruleId),
  );
  if (report.mode === 'source') {
    const { applyReviewDirectives } = await import('./cli/review-directive.js');
    const sourceLines = applyReviewDirectives(report.findings, root);
    assignFindingIds(report.findings, root, sourceLines);
  } else assignFindingIds(report.findings, root);
  // Ids are assigned first, so collision suffixes do not depend on which findings the config drops.
  report.findings = settings.apply(report.findings, root);
  if (changes) report.findings = filterToChangedLines(report.findings, changes);
  return { report, policy, settings, ...previewInputs };
}

function filterAdvisories(
  report: MaintainabilityReport,
  minImpact: ImpactLevel | undefined,
  includeContextual: boolean | undefined,
): void {
  report.findings = sortByImpactWithinFiles(filterMinImpact(annotateImpact(report.findings, impactByRule), minImpact));
  const contracts = contractRules.maintainability;
  const contextual = report.findings.filter(
    (finding: Finding) => finding.contextualReason && !contracts.has(finding.ruleId),
  );
  if (contextual.length) {
    report.contextualFindingCount = contextual.length;
    if (!includeContextual)
      report.findings = report.findings.filter(
        (finding: Finding) => !finding.contextualReason || contracts.has(finding.ruleId),
      );
  }
}

async function processBaseline(
  report: MaintainabilityReport,
  settings: LoadwiseSettings,
  {
    baselineOptions,
    root,
    values,
    format,
  }: { baselineOptions: BaselineFlagOptions; root: string; values: ScanValues; format: OutputFormat },
): Promise<BaselineWritten | BaselineFiltered | undefined> {
  const { applyBaselineOptions, baselineForScan } = await import('../shared/reporting/baseline.js');
  const baseline = applyBaselineOptions({
    declarativeRules: settings.declarativeRules,
    // A --graph scan covers the graph, not the folder, so only a folder scan limits the baseline to
    // it.
    options: baselineForScan(baselineOptions, values, values.graph === undefined ? [root] : []),
    pillar: 'maintainability',
    findings: report.findings,
    skippedFiles: report.skippedFiles,
    projectRoot: root,
    absoluteFileOf: (finding: Finding) => path.resolve(root, finding.file ?? ''),
    idRoot: root,
  });
  if (baseline && 'written' in baseline) {
    const message = `Wrote ${baseline.written} finding(s) to ${path.relative(process.cwd(), baseline.file) || baseline.file}.`;
    (format === 'text' ? console.log : console.error)(message);
    return baseline;
  }
  if (baseline) {
    report.findings = baseline.findings;
    report.baselineHidden = baseline.hidden;
    report.baselineStale = baseline.stale;
  }
  report.contractFindingCount = report.findings.filter((finding: Finding) =>
    contractRules.maintainability.has(finding.ruleId),
  ).length;
  return baseline;
}

// The scan's own details, such as the identifier index, are for the fixes and stay out of the
// printed report.
function withoutSourceDetails(result: PreviewScan | GraphScan): PreviewInputs & {
  report: MaintainabilityReport;
  ignoredAllSources?: boolean;
} {
  if (result.mode === 'graph') return { report: result };
  const { ignoredAllSources, identifierIndex, identifierWitnesses, projectFiles, ...report } = result;
  return { report, ignoredAllSources, identifierIndex, identifierWitnesses, projectFiles };
}

function relatedSites(finding: Finding): readonly SourceLocation[] {
  return Array.isArray(finding.related) ? finding.related : [];
}

function printStructuredReport(report: MaintainabilityReport, format: OutputFormat, root: string): void {
  for (const finding of report.findings) {
    addExample(finding);
    finding.fixable = Boolean(finding.fix);
  }
  if (format === 'json') console.log(JSON.stringify(report, null, 2));
  else {
    const output = renderReports(format, [{ pillar: 'maintainability', root, report }]);
    if (output) console.log(output);
  }
}

type PrintLocation = (site: Pick<Finding, 'file' | 'line' | 'column'>) => string;

function printFinding(finding: Finding, printedRules: Set<string>, fixCommand: string, location: PrintLocation): void {
  printTerminalLine(
    `${location(finding)} [${finding.ruleId} #${finding.id}] ${finding.impactLevel}: ${finding.message}`,
  );
  if (finding.contextualReason) printTerminalLine('  ' + finding.contextualReason);
  for (const site of relatedSites(finding)) printTerminalLine(`  ${location(site)}`);
  if (finding.fix) for (const line of fixLines(finding.fix)) printTerminalLine(line);
  else printFixOnce(finding.ruleId, printedRules);
  if (finding.fix?.requiresReview) {
    printTerminalLine(`  After individual review: ${fixCommand} --fix --only ${finding.id}`);
  }
}

// The shared reason once, then each location with its own details one level further in.
function printFindingGroup(
  group: Finding[],
  printedRules: Set<string>,
  fixCommand: string,
  location: PrintLocation,
): void {
  const [first] = group;
  const context = first.contextualReason ? ` (${first.contextualReason})` : '';
  printTerminalLine(`[${first.ruleId}] ${first.impactLevel}: ${first.message}${context} (${group.length} findings)`);
  for (const finding of group) {
    printTerminalLine(`  ${location(finding)} #${finding.id}`);
    for (const site of relatedSites(finding)) printTerminalLine(`    ${location(site)}`);
    if (finding.fix) for (const line of fixLines(finding.fix)) printTerminalLine('  ' + line);
    if (finding.fix?.requiresReview) {
      printTerminalLine(`    After individual review: ${fixCommand} --fix --only ${finding.id}`);
    }
  }
  if (group.some((finding: Finding) => !finding.fix)) printFixOnce(first.ruleId, printedRules);
}

async function printTextReport(
  report: MaintainabilityReport,
  { root, directory, values, baseline, settings, policy }: TextReportContext,
): Promise<void> {
  const printedRules = new Set<string>();
  const fixCommand = fixAllCommand(directory, values);
  const cwd = process.cwd();
  // Terminal file links resolve from the shell directory, which may be outside the scanned project.
  const location: PrintLocation = ({ file, line, column }) =>
    `${file ? relativePosix(cwd, path.resolve(root, file)) : file}:${line}:${column}`;
  printFindingSections(
    report.findings,
    values['include-contextual'],
    (shown) => {
      for (const group of groupByReason(shown, findingReason)) {
        if (group.length === 1) printFinding(group[0], printedRules, fixCommand, location);
        else printFindingGroup(group, printedRules, fixCommand, location);
      }
    },
    printTerminalLine,
  );
  printTerminalLine(
    `${report.mode === 'source' ? report.scannedFiles : report.graphFiles} ${report.mode} file(s), ${report.findings.length} finding(s), ${report.contractFindingCount} contract finding(s).`,
  );
  if (report.contextualFindingCount && !values['include-contextual'])
    printTerminalLine(hiddenFindingsLine(report.contextualFindingCount, { triage: true }));
  const warningNote = settings.warningNote(report.findings);
  if (warningNote) printTerminalLine(warningNote);
  if (baseline) {
    const { baselineNoteLines } = await import('../shared/reporting/baseline.js');
    for (const line of baselineNoteLines(baseline)) printTerminalLine(line);
  }
  if (report.mode === 'source' && policy.boundaries.length && report.dependencyFiles < report.scannedFiles) {
    printTerminalLine(
      `Source dependency analysis covered ${report.dependencyFiles} JS/TS files. Use --graph for additional language boundaries.`,
    );
  }
  const fixableIds = report.findings
    .filter((finding: Finding) => finding.fix && !finding.fix.requiresReview)
    .map((finding: Finding) => finding.id);
  if (report.mode === 'source' && fixableIds.length) {
    printTerminalLine(`Fix all: ${fixCommand} --fix --only ${fixableIds.join(',')}`);
  }
}

async function printScanReport(report: MaintainabilityReport, options: PrintContext): Promise<void> {
  const { root, format, directory, values, baseline, changes } = options;
  if (format !== 'text') printStructuredReport(report, format, root);
  else if (changes) {
    const { printChangedFindings } = await import('./cli/changed-output.js');
    printChangedFindings(report.findings, fixAllCommand(directory, values));
    if (baseline) {
      const { baselineNoteLines } = await import('../shared/reporting/baseline.js');
      for (const line of baselineNoteLines(baseline)) console.log(line);
    }
  } else await printTextReport(report, options);
  if (format === 'text') reportTextFindings(report.findings);
}

function fixCandidates(findings: Finding[], onlyIds: string[], scoped: boolean): Finding[] {
  // Scoped batches need unselected hunks to reserve edits requiring individual approval.
  if (scoped) return findings;
  return findings.filter((finding) => finding.id !== undefined && onlyIds.includes(finding.id));
}

async function prepareScanFixes(
  { report, policy, identifierIndex, identifierWitnesses, projectFiles }: ScanProjectResult,
  root: string,
  values: ScanValues,
): Promise<void> {
  const fixSelection = values['fix-selection'];
  const selectedIds =
    fixSelection === undefined || fixSelection === 'all' ? undefined : new Set(fixSelection.split(','));
  if (report.mode === 'source') {
    const { attachSiteFixes } = await import('./cli/site-fix.js');
    const requestedFix = Boolean(values.fix) || fixSelection !== undefined;
    attachSiteFixes(report.findings, root, {
      identifierIndex,
      identifierWitnesses,
      // Re-list before a requested edit so new files can still veto a private-method rewrite.
      projectFiles: requestedFix ? undefined : projectFiles,
      boundaries: policy.boundaries,
      importSelection: values.yes || fixSelection === 'all' ? 'all' : selectedIds,
      // The preview typechecks the project twice, so only a requested fix pays for it; `--only <id>` builds it above.
      strictnessPreview: requestedFix,
    });
  }
  // `--fix` asks before each list entry, so a shared edit would also remove names the user declined.
  if (fixSelection !== undefined) {
    const { shareListRemovals } = await import('./unused/unused-modules.js');
    shareListRemovals(report.findings, selectedIds);
  }
}

async function main(args: string[]): Promise<number> {
  if (args[0] === 'agent') return (await import('../shared/agent/agent-init.js')).runAgentCommand(args.slice(1));
  const parsed = parseScanOptions(args);
  if (parsed.help) {
    console.log(help);
    return 0;
  }
  const { values, directory, format, minImpact, failOn, baselineOptions, onlyIds } = parsed;
  if (values.engine !== undefined) selectGoEngine(values.engine === 'go');
  const root = path.resolve(directory ?? '.');
  if (!(await fs.promises.stat(root).catch(() => undefined))?.isDirectory())
    throw new Error('Expected a project directory.');
  const workspaceFolders = await selectedWorkspaceFolders(root, values.workspace);
  const inScope: InScope | undefined =
    workspaceFolders && ((file: string) => workspaceFolders.some((folder) => file.startsWith(folder + '/')));
  const changes = readChanges(root, values);
  if (changes && !changes.size) return await reportEmptyChanges(root, format, onlyIds);
  const previewIdentifiers =
    !values.fix && values['fix-selection'] === undefined && !baselineOptions.writeBaseline && !values.ignore.length;
  const scan = await withProbeSnapshot(() => scanProject(root, values, { changes, inScope, previewIdentifiers }));
  const { report, policy, settings, identifierIndex } = scan;
  // Named ids are explicit, so they reach contextual findings too.
  if (onlyIds.length) {
    const [{ attachSiteFixes }, { applyChosenFixes }, { fixPresentation }, { shareListRemovals }] = await Promise.all([
      import('./cli/site-fix.js'),
      import('../shared/fix/checker-fix-maint.js'),
      import('../shared/fix/fix-presentation.js'),
      import('./unused/unused-modules.js'),
    ]);
    const selectedIds = new Set(onlyIds);
    attachSiteFixes(fixCandidates(report.findings, onlyIds, Boolean(changes || workspaceFolders)), root, {
      identifierIndex,
      boundaries: policy.boundaries,
      importSelection: selectedIds,
    });
    shareListRemovals(report.findings, selectedIds);
    return exitCodeWithSkips(
      report,
      await applyChosenFixes(report.findings, onlyIds, root, {
        json: format === 'json',
        scope: { directory: root, workspace: values.workspace, staged: values.staged, ref: values['changed-since'] },
        ...fixPresentation(values),
      }),
    );
  }
  filterAdvisories(report, minImpact, values['include-contextual']);
  const baseline = await processBaseline(report, settings, { baselineOptions, root, values, format });
  if (baseline && 'written' in baseline) return exitCodeWithSkips(report, 0);
  await prepareScanFixes(scan, root, values);
  if (values.fix) {
    const [{ applyFixes }, { fixPresentation }] = await Promise.all([
      import('../shared/fix/checker-fix-maint.js'),
      import('../shared/fix/fix-presentation.js'),
    ]);
    const fixCode = await applyFixes(report.findings, root, {
      all: values.yes,
      scope: { directory: root, workspace: values.workspace, staged: values.staged, ref: values['changed-since'] },
      ...fixPresentation(values),
    });
    return exitCodeWithSkips(report, fixCode);
  }
  await printScanReport(report, { root, format, directory, values, baseline, settings, policy, changes });
  reportRulePackFingerprint(settings.declarativeRules);
  if (report.mode === 'source' && !changes) notifyEditor(root);
  const isContract =
    failOn === 'all' ? undefined : (finding: Finding) => contractRules.maintainability.has(finding.ruleId);
  // Maintainability contract rules show their contextual findings without --include-contextual (filterAdvisories).
  const isShownWithoutContextual = (finding: Finding) => contractRules.maintainability.has(finding.ruleId);
  return exitCodeWithSkips(report, settings.exitCount(report.findings, isContract, isShownWithoutContextual) ? 1 : 0);
}

export { main };
