import fs from 'node:fs';
import path from 'node:path';
import { rulesByPillar } from '../../shared/rule-registry.js';
import { CliUsageError } from '../../shared/system/sentry.js';
import { sourceCheckOptions, validateSourceOptions } from '../analysis/source-options.js';
import { plannedScanEngine } from '../engine/go-engine.js';
import { overlapWithEngine } from '../engine/engine-overlap.js';
import { annotateImpact, filterMinImpact } from '../../shared/reporting/impact-levels.js';
import { loadSourceSettings } from '../../shared/config.js';
import { baselineForScan } from '../../shared/reporting/baseline.js';
import { recordSkippedFile } from '../../shared/reporting/coverage-notes.js';
import { resolveFormat } from '../../shared/formats/index.js';
import { collectFixSignals } from '../../shared/reporting/automatic-fix-signal.js';
import { withReviewFixes } from '../../shared/fix/review-fix-mode.js';
import { terminalSafe } from '../../shared/system/terminal-safe.js';
import { editorSharedMarkupVariable, isEditorScan } from '../../shared/system/environment.js';
import { withSharedWorkingTree } from '../../shared/system/git-inventory.js';
import { withProbeSnapshot, withoutProbeSnapshot } from '../../shared/system/probe-snapshot.js';
import { listFiles } from '../../shared/system/project-files.js';
import type { GitEntrySource } from '../../shared/types/git-entry-source.js';
import { fixPresentation } from '../../shared/fix/fix-presentation.js';
import {
  editorAnalyzers,
  exitCodeWithSkips,
  isolatedPillarOutput,
  noteEmptyIgnoredScan,
  reportSourceResult,
} from './scan-outcome.js';
import type { Finding } from '../../shared/types.js';
import type { AnalyzerSkips } from '../types/program-scan.js';
import type { BaselineFlagOptions } from '../../shared/types/baseline.js';
import type { SourceAnalyzer } from '../types/source-analyzer.js';
import type { SourceCheckValues } from '../types/source-check-values.js';
import { configlessCoverage, projectConfig, requireCompleteConfiglessSources } from '../../shared/workspaces.js';
import { coveringConfig, sourceSettingsDirectory } from '../../shared/covering-config.js';
import { enableCompileCache } from 'node:module';
import { notifyEditor } from '../../shared/agent/notify-editor.js';
import { sourceHistoryProject } from '../../shared/fix/fix-history.js';
import { applyChosenFixes, applyFixes } from './fix-cli.js';
import { loadSnapshot, useSnapshot } from '../schema/context.js';
import { appendPrismaSchemaFindings } from './prisma-schema-findings.js';
import { noteTaintLimits, withTaintLimits } from '../../security/taint-limit-note.js';
import * as sourceReport from '../../shared/reporting/source-report.js';
import { selectSkippedRules } from '../../shared/reporting/skipped-rules.js';
import * as security from '../../security/cli.js';
import { sharedSecurityInputs } from './shared-security-inputs.js';
import {
  currentWatchScan,
  reportWatchScanError,
  requireParsedSources,
  requireWatchedConfig,
  watchScanSettings,
  watchSource,
  type WatchScan,
} from './watch-rescan.js';
import {
  analyzeCliSources,
  performanceAnalyzers,
  preReadSources,
  accessibilityAnalyzer,
  reliabilityAnalyzer,
  reliabilityAnalyzers,
  resolveConfig,
} from '../projects.js';
import {
  accessibilityCommand,
  jsonKeyByCommand,
  performanceCommand,
  pillarOfFinding,
  pillarReport,
  reliabilityCommand,
  takePillar,
} from '../analysis/source-pillars.js';
import type { EngineCommand } from '../analysis/source-pillars.js';
import type { SourceCommand } from '../types/source-command.js';
import { errorMessage, parseCommand, showHelp } from '../../shared/cli-arguments.js';
import { reliabilityUsage } from '../../shared/usage/reliability.js';
import { accessibilityUsage } from '../../shared/usage/accessibility.js';
import { hasFrontendSources, mayHavePerfMarkup, withFrontendListings } from '../../shared/frontend-detect.js';
import {
  appendMarkupFindings,
  hasMarkupCoverage,
  isPerfMarkupFile,
  markupScan,
  partitionMarkupInputs,
} from './cli-markup.js';
import {
  assignFindingIds,
  findingRoot,
  printEmptyChangedReport,
  printResult,
  readChangedScope,
  scanFilter,
  selectFindings,
} from './cli-output.js';
import {
  noteConfiglessCoverage,
  projectDirectory,
  relativeToCwd,
  sourcePolicy,
  workspaceTarget,
} from './cli-policy.js';
import { describePolicy, performanceRuleFilter } from '../parallel/worker-policy.js';
import type {
  CheckWithPillarsInput,
  ExitCodeReporter,
  FindingsReporter,
  PerformanceScanResult,
  PillarOutput,
  ScanSourceInput,
  ScanValues,
  SourceCodeOptions,
  WorkspaceTarget,
} from './cli-types.js';

const helpByCommand: Readonly<Record<EngineCommand['command'], string | undefined>> = {
  perf: undefined,
  rel: reliabilityUsage,
  a11y: accessibilityUsage,
};

// Accessibility has nothing in the performance analyzer, so it runs its own alone.
const analyzersByCommand: Readonly<Record<EngineCommand['command'], SourceAnalyzer[]>> = {
  perf: performanceAnalyzers,
  rel: reliabilityAnalyzers,
  a11y: [accessibilityAnalyzer],
};

function isConfiglessDirectory(project: string | undefined): boolean {
  const input = path.resolve(project ?? '.');
  const isDirectory = fs.statSync(input, { throwIfNoEntry: false })?.isDirectory() === true;
  return isDirectory && !projectConfig(input) && !coveringConfig(input);
}

function reportEmptyScope(
  scope: ReturnType<typeof readChangedScope>,
  values: SourceCheckValues,
  commands: readonly SourceCommand[],
): boolean {
  if (!scope || scope.changedLines.size || values.online) return false;
  if (values.ignore.length) loadSourceSettings(values, sourceSettingsDirectory(values.project));
  printEmptyChangedReport(values, commands);
  return true;
}

function allowsConfiglessMarkup(
  project: string | undefined,
  command: SourceCommand,
  supportsMarkup: boolean,
  gitEntries: GitEntrySource,
): boolean {
  if (!isConfiglessDirectory(project)) return false;
  return command === 'a11y' || (supportsMarkup && mayHavePerfMarkup(path.resolve(project ?? '.'), gitEntries));
}

// The accessibility checker has no program to analyze for a folder of plain markup, for markup files named alone, or
// for a project with no frontend sources, which would only cost a type-check.
interface SkipProgramInput {
  command: EngineCommand['command'];
  values: ScanValues;
  workspace: WorkspaceTarget | undefined;
  sourceFiles: readonly string[];
  markupFiles: readonly string[];
  inferredFiles: readonly string[] | undefined;
}

function skipsProgram({
  command,
  values,
  workspace,
  sourceFiles,
  markupFiles,
  inferredFiles,
}: SkipProgramInput): boolean {
  if (values.watch || sourceFiles.length) return false;
  if (markupFiles.length) return true;
  if (command === 'perf')
    return (
      !workspace &&
      !inferredFiles &&
      isConfiglessDirectory(values.project) &&
      mayHavePerfMarkup(values.projectDirectory)
    );
  if (command !== 'a11y') return false;
  if (!workspace && !inferredFiles && isConfiglessDirectory(values.project)) return true;
  if (workspace) return !workspace.packages.some((workspacePackage) => hasFrontendSources(workspacePackage.directory));
  return !hasFrontendSources(values.projectDirectory);
}

function markupForSourceScan(input: Parameters<typeof markupScan>[0], command: SourceCommand, sharedMarkup: boolean) {
  if (command === 'a11y') return markupScan(input, sharedMarkup ? 'editor' : command);
  if (command === 'perf' && !sharedMarkup) return markupScan(input, command);
}

export function checkCode(args: readonly string[], report: FindingsReporter): Promise<Finding[]>;

export function checkCode(
  args: readonly string[],
  report?: ExitCodeReporter,
  baselineFlags?: BaselineFlagOptions,
  pillar?: EngineCommand,
): Promise<number>;

// `pillar` is the checker the command reports: `loadwise perf`, `loadwise rel` or `loadwise a11y`.
export async function checkCode(
  args: readonly string[],
  report: ExitCodeReporter | FindingsReporter = printResult,
  baselineFlags: BaselineFlagOptions = {},
  pillar: EngineCommand = performanceCommand,
): Promise<number | Finding[]> {
  const watchScan = currentWatchScan();
  const scan = () =>
    withFrontendListings(() => withProbeSnapshot(() => runCodeCheck(args, report, baselineFlags, pillar, watchScan)));
  return watchScan ? scan().catch(reportWatchScanError) : scan();
}

async function runCodeCheck(
  args: readonly string[],
  report: ExitCodeReporter | FindingsReporter,
  baselineFlags: BaselineFlagOptions,
  pillar: EngineCommand,
  watchScan: WatchScan | undefined,
): Promise<number | Finding[]> {
  const { values: parsedValues, positionals: namedFiles } = parseCommand(args, sourceCheckOptions);
  if (parsedValues.help) return showHelp(helpByCommand[pillar.command]);
  const baselineOptions = baselineForScan(
    baselineFlags,
    parsedValues,
    namedFiles.map((file) => path.resolve(file)),
  );
  const { engine, onlyIds, withCommands } = validateSourceOptions(
    parsedValues,
    namedFiles,
    baselineOptions,
    pillar.command,
  );
  const commands = [pillar.command, ...withCommands];
  const { markupFiles, positionals, supportsMarkup } = partitionMarkupInputs(namedFiles, commands);
  const scope = readChangedScope(parsedValues, namedFiles, supportsMarkup);
  if (reportEmptyScope(scope, parsedValues, commands)) return 0;
  await loadSqlParser();
  loadSchemaSnapshot(parsedValues.schema);
  // Workspace, markup and loose-source discovery may all list the same root. Each still checks its own paths.
  const { workspace, project, directory, inferredFiles } = withSharedWorkingTree((gitEntries) => {
    const workspace = workspaceTarget(parsedValues, namedFiles);
    if (workspace && parsedValues.watch) throw new CliUsageError('--watch needs one project config, not a monorepo.');
    // The folder that names the project in ids, the policy lookup and the printed fix command.
    const project = workspace ? relativeToCwd(workspace.directory) : parsedValues.project;
    // Node reuses bytecode for the compiler across invocations. Each run still reads the current project.
    enableCompileCache?.();
    const inputs = resolveScanInputs(
      parsedValues,
      namedFiles,
      workspace,
      !namedFiles.length && allowsConfiglessMarkup(parsedValues.project, pillar.command, supportsMarkup, gitEntries),
      gitEntries,
    );
    return { workspace, project, ...inputs };
  });
  const values: ScanValues = {
    ...parsedValues,
    readOnly: workspace?.readOnly,
    // CLI --ignore ids are filtered by selectFindings, so the settings only add the config's own
    // filters.
    settings: watchScan
      ? watchScanSettings(watchScan, parsedValues, directory)
      : loadSourceSettings(parsedValues, directory),
    // The default baseline file sits in the same folder.
    projectDirectory: directory,
    sourcePillar: pillar.jsonKey,
  };
  selectSkippedRules(
    Boolean(values['skip-hidden-rules']) &&
      plannedScanEngine() === 'go' &&
      !values['include-contextual'] &&
      !values.fix &&
      !values.watch,
    values.settings,
  );
  const policyFilename = sourcePolicy(values.policy, values.settings).filename;
  const runsPerformance = pillar.command === 'perf' || withCommands.includes('perf');
  const performanceRules = { runsPerformance, ignore: values.ignore, directory, watch: values.watch };
  // Only a scan of the whole project can tell that a declared security model matches no code.
  const completeScan = !scope && !parsedValues.workspace.length && !namedFiles.length;
  const policyForSettings = (settings: typeof values.settings) => ({
    ...sourcePolicy(values.policy, settings).read(),
    ruleOptions: settings.ruleOptions,
    // Override globs are relative to the config file's folder, which can differ from the scan folder.
    projectDirectory: settings.filename ? path.dirname(settings.filename) : directory,
    security: settings.security,
    accessibility: settings.accessibility,
    // Security rules that hand a finding to another rule read these, as they do under `loadwise sec`.
    isRuleEnabled: settings.isRuleEnabled,
    ignoredRules: values.ignore,
    completeScan,
    performanceRuleEnabled: performanceRuleFilter(settings, performanceRules),
  });
  const policy = policyForSettings(values.settings);
  describePolicy(policy, {
    settingsDirectory: directory,
    explicitConfig: parsedValues['loadwise-config'],
    performanceRules,
  });
  if (withCommands.length)
    return withTaintLimits(() =>
      checkWithPillars({
        values,
        positionals,
        policy,
        scope,
        workspace,
        project,
        baselineOptions,
        inferredFiles,
        commands,
        markupFiles,
      }),
    );
  if (values.watch && !watchScan) return withoutProbeSnapshot(() => watchSource(args, values, pillar, policyFilename));
  if (watchScan) requireWatchedConfig(watchScan);
  const markupInput = { values, workspace, scope, markupFiles, hasNamedSources: positionals.length > 0 };
  // Older editors omit the flag and rely on a11y to return both sets of template findings.
  const sharedMarkup = isEditorScan() && (process.env[editorSharedMarkupVariable] ?? '1') === '1' && !values.fix;
  // A watch reports the program's findings alone.
  const markup = values.watch ? undefined : markupForSourceScan(markupInput, pillar.command, sharedMarkup);
  const result = await scanSource({
    values,
    positionals,
    workspace,
    inferredFiles,
    policy,
    scope,
    engine,
    report,
    analyzers: analyzersByCommand[pillar.command],
    allowNoSourceFiles:
      (pillar.command === 'perf' && (sharedMarkup || hasMarkupCoverage(markup))) ||
      (pillar.command === 'a11y' && isEditorScan() && hasMarkupCoverage(markup)),
    skipProgram: skipsProgram({
      command: pillar.command,
      values,
      workspace,
      sourceFiles: positionals,
      markupFiles,
      inferredFiles,
    }),
  });
  if (markup) appendMarkupFindings(result, markup);
  if (workspace && workspace.packages.length > 1) result.packages = workspace.packages;
  noteEmptyIgnoredScan(result, values, scope);
  if (!namedFiles.length && pillar.command !== 'a11y')
    appendPrismaSchemaFindings(result, workspace?.configs ?? [project ?? '.'], scope);
  if (values.fix && report === printResult) {
    return exitCodeWithSkips(
      result,
      await withoutProbeSnapshot(() => applySourceFixes(result, values, onlyIds, project, namedFiles)),
    );
  }
  // Only the editor's shared template pass keeps findings from both checkers.
  if (report === printResult && !(sharedMarkup && pillar.command === 'a11y'))
    result.findings = takePillar(result.findings, pillar.jsonKey);
  // A watch report names no fix command, and its refreshes do not ask editors to rescan.
  if (values.watch) {
    requireParsedSources(result);
    delete result.engine;
    return report(result, values);
  }
  const code = await reportSourceResult({
    result,
    values,
    project,
    baselineOptions,
    positionals: namedFiles,
    scope,
    report,
    command: pillar.command,
  });
  if (report === printResult) notifyEditor(values.project ?? process.cwd());
  return code;
}

function resolveScanInputs(
  values: Pick<SourceCheckValues, 'project' | 'watch' | 'fix'>,
  positionals: readonly string[],
  workspace: WorkspaceTarget | undefined,
  readsMarkupOnly: boolean,
  gitEntries: GitEntrySource,
): { directory: string; inferredFiles: string[] | undefined } {
  // A monorepo root keeps its policy and config at the root, beside no project config.
  const input = path.resolve(values.project ?? '.');
  const coverage =
    !workspace && !positionals.length && !values.watch
      ? configlessCoverage(input, (directory, exclude) => listFiles(directory, exclude, undefined, gitEntries))
      : undefined;
  const inferredFiles = coverage?.sources.length ? coverage.sources : undefined;
  // A folder of plain markup has no project config to take its folder from.
  const isMarkupFolder = readsMarkupOnly && !workspace && !positionals.length;
  const directory =
    workspace?.directory ?? (inferredFiles || isMarkupFolder ? input : projectDirectory(values.project, positionals));
  if (coverage?.skippedSources.length) {
    if (values.fix) requireCompleteConfiglessSources(input, coverage.skippedSources);
    noteConfiglessCoverage(input, coverage.skippedSources);
  }
  return { directory, inferredFiles };
}

async function scanSource({
  values,
  positionals,
  workspace,
  inferredFiles,
  policy,
  scope,
  engine,
  report,
  analyzers,
  skipProgram,
  allowNoSourceFiles,
}: ScanSourceInput): Promise<PerformanceScanResult> {
  if (skipProgram) return { scannedFiles: 0, findings: [], engine: plannedScanEngine() };
  // A caller that takes the findings themselves gets the reliability and security ones too, from one Program.
  const editor = report !== printResult;
  // A watch follows its one config, without the jsconfig.json a folder input adds.
  const scanned = values.watch ? resolveConfig(values.project ?? '.') : values.project;
  return await withReviewFixes(values.fix || resolveFormat(values) !== 'text', async () =>
    analyzeSourceCode(
      {
        project: inferredFiles ? [] : (workspace?.configs ?? scanned),
        ownership: workspace?.ownership,
        files: positionals,
        standaloneFiles: inferredFiles ?? workspace?.standaloneFiles,
        standaloneScope: workspaceSweepRoots(workspace, values.workspace),
        standaloneExcluded: workspace?.skippedSources,
        policy,
        // A watch scans ignored files too and drops their findings from the report (performanceRuleFilter).
        onlyFiles: values.watch ? undefined : scanFilter(values.settings, scope),
        programsOnly: values.watch,
        analyzers: editor ? await editorAnalyzers() : analyzers,
        allowNoSourceFiles,
      },
      editor ? 'js' : engine,
    ),
  );
}

function workspaceSweepRoots(workspace: WorkspaceTarget | undefined, selectors: readonly string[]) {
  if (!workspace) return undefined;
  if (workspace.standaloneScope) return workspace.standaloneScope;
  // Configless packages already supply their eligible files.
  if (selectors.length || !workspace.configs.length) return workspace.configs.map((config) => path.dirname(config));
  return [workspace.directory];
}

// Ids named for `perf --fix --only` from a report made before reliability had its own checker.
function movedReliabilityIds(findings: readonly Finding[], onlyIds: readonly string[]): Finding[] {
  return findings.filter(
    (finding) => finding.id !== undefined && onlyIds.includes(finding.id) && pillarOfFinding(finding) === 'reliability',
  );
}

function commandOfPillar(sourcePillar: ScanValues['sourcePillar']): EngineCommand {
  if (sourcePillar === 'reliability') return reliabilityCommand;
  return sourcePillar === 'accessibility' ? accessibilityCommand : performanceCommand;
}

function applySourceFixes(
  result: PerformanceScanResult,
  values: ScanValues,
  onlyIds: readonly string[],
  project: string | undefined,
  files: readonly string[],
): number | Promise<number> {
  const pillar = commandOfPillar(values.sourcePillar);
  assignFindingIds(result.findings, findingRoot(project));
  const historyProject = sourceHistoryProject(values.projectDirectory, files);
  const roots = project ? [project] : files.length ? files : ['.'];
  const moved = pillar.command === 'perf' ? movedReliabilityIds(result.findings, onlyIds) : [];
  if (moved.length) {
    const ids = moved.map(({ id }) => id).join(', ');
    console.error(
      `Note: ${ids} now belong to the reliability checker; fixing them anyway. Use \`loadwise rel --fix --only\` from now on.`,
    );
  }
  result.findings = [...takePillar(result.findings, pillar.jsonKey), ...takePillar(moved, 'reliability')];
  // Named ids are explicit, so they reach contextual and ignored findings too.
  if (onlyIds.length) {
    return applyChosenFixes(result.findings, onlyIds, {
      json: resolveFormat(values) === 'json',
      checker: pillar.command,
      project: historyProject,
      roots,
      ...fixPresentation(values),
    });
  }
  // --fix offers exactly the findings the report would show, so --min-impact narrows it too.
  selectFindings(result, values);
  result.findings = filterMinImpact(
    annotateImpact(result.findings, rulesByPillar[pillar.jsonKey].impactByRule),
    values['min-impact'],
  );
  return applyFixes(result.findings, {
    all: values.yes,
    checker: pillar.command,
    project: historyProject,
    roots,
    ...fixPresentation(values),
  });
}

// The analyzers one pass needs for the selected checkers. Reliability always runs with the
// performance analyzer, which still finds some of its rules.
function sharedAnalyzers(commands: readonly SourceCommand[]): SourceAnalyzer[] {
  const needsPerformance = commands.includes('perf') || commands.includes('rel');
  return [
    ...(needsPerformance ? performanceAnalyzers : []),
    ...(commands.includes('rel') ? [reliabilityAnalyzer] : []),
    ...(commands.includes('sec') ? [security.analyzer] : []),
    ...(commands.includes('a11y') ? [accessibilityAnalyzer] : []),
  ];
}

// `check` runs perf, rel, sec and a11y together through `--with`, so the project is type-checked once on
// the JS compiler. Prints { performance: { code, stdout }, reliability: ..., security: ..., accessibility: ... } with a key
// per selected checker, for the parent to split.
async function checkWithPillars({
  values,
  positionals,
  policy,
  scope,
  workspace,
  project,
  baselineOptions,
  inferredFiles,
  commands,
  markupFiles,
}: CheckWithPillarsInput): Promise<number> {
  const withPerformance = commands.includes('perf');
  const markupInput = { values, workspace, scope, markupFiles, hasNamedSources: positionals.length > 0 };
  const performanceMarkup = withPerformance ? markupScan(markupInput, 'perf') : undefined;
  const markupOnly = withPerformance
    ? skipsProgram({ command: 'perf', values, workspace, sourceFiles: positionals, markupFiles, inferredFiles })
    : markupFiles.length > 0 && positionals.length === 0;
  const withSecurity = commands.includes('sec');
  // Accessibility's explicit markup input does not narrow a configured Security project's scan.
  const securityProjectScope =
    markupOnly && withSecurity && commands[0] === 'a11y' && !isConfiglessDirectory(values.project);
  const skipProgram = markupOnly && !securityProjectScope;
  const securityMarkupOnly = withSecurity && skipProgram && markupFiles.length > 0;
  const onlyFiles = scanFilter(values.settings, scope);
  const preRead =
    skipProgram || plannedScanEngine() === 'go'
      ? undefined
      : await preReadSources({
          project: workspace?.configs ?? values.project,
          files: inferredFiles ?? positionals,
          onlyFiles,
        });
  const namedFiles = [...positionals, ...markupFiles];
  const securityFileScope = securityProjectScope ? positionals : namedFiles;
  // The project-file scan reads no program, so it runs while the Go engine scans them.
  const securityFiles = withSecurity
    ? overlapWithEngine(() => security.scanFiles(values, securityFileScope, workspace, scope?.isChangedFile))
    : undefined;
  const analyzerSkips: AnalyzerSkips = {};
  const result: PerformanceScanResult = skipProgram
    ? { scannedFiles: 0, findings: [] }
    : await withReviewFixes(values.fix || resolveFormat(values) !== 'text', () =>
        analyzeCliSources({
          project: inferredFiles ? [] : (workspace?.configs ?? values.project),
          ownership: workspace?.ownership,
          files: positionals,
          standaloneFiles: inferredFiles ?? workspace?.standaloneFiles,
          standaloneScope: workspaceSweepRoots(workspace, values.workspace),
          standaloneExcluded: workspace?.skippedSources,
          analyzerSkips,
          policy,
          onlyFiles,
          analyzers: sharedAnalyzers(commands),
          allowNoSourceFiles: hasMarkupCoverage(performanceMarkup),
          preRead,
        }),
      );
  const taintCoverage = withSecurity ? noteTaintLimits() : undefined;
  // The shared pass always uses the JS compiler, or the Go engine in its place. Preserve this evidence when splitting
  // reports.
  result.engine = plannedScanEngine();
  if (!namedFiles.length && commands.some((command) => command !== 'a11y'))
    appendPrismaSchemaFindings(result, workspace?.configs ?? [project ?? '.'], scope);
  if (workspace) result.packages = workspace.packages;
  const securityInputs = withSecurity
    ? await sharedSecurityInputs(
        values,
        securityFileScope,
        workspace,
        scope,
        securityFiles && (() => securityFiles.take()),
      )
    : {};
  const collectCounts = resolveFormat(values) === 'text' && process.env[collectFixSignals] === '1';
  async function reportPillar(command: SourceCommand): Promise<PillarOutput> {
    const jsonKey = jsonKeyByCommand[command];
    const isSecurity = command === 'sec';
    const { files: securityFiles, dependencies, dependencyError } = securityInputs;
    if (isSecurity && dependencyError) {
      console.error(terminalSafe(errorMessage(dependencyError)));
      if (securityInputs.filesError) throw securityInputs.filesError;
      return { code: 2, stdout: '' };
    }
    if (isSecurity && securityInputs.filesError) throw securityInputs.filesError;
    const reportResult: PerformanceScanResult = pillarReport(result, jsonKey, analyzerSkips);
    if (isSecurity && taintCoverage) reportResult.taintCoverage = taintCoverage;
    if (isSecurity) reportResult.findings.push(...(securityFiles?.findings ?? []), ...(dependencies?.findings ?? []));
    if (command === 'perf' && performanceMarkup) appendMarkupFindings(reportResult, performanceMarkup);
    if (command === 'a11y') appendMarkupFindings(reportResult, markupScan(markupInput, command));
    if (isSecurity && securityFiles?.skippedFiles?.length) {
      reportResult.skippedFiles = [...(reportResult.skippedFiles ?? []), ...securityFiles.skippedFiles];
    }
    if (isSecurity && securityMarkupOnly) {
      const reason =
        'Security source and project-file checks were skipped because only explicit markup files were supplied.';
      const skippedFiles = (reportResult.skippedFiles = [...(reportResult.skippedFiles ?? [])]);
      recordSkippedFile(skippedFiles, { file: '.', reason }, reason);
    }
    if (isSecurity && dependencies) {
      reportResult.scannedFiles += dependencies.scannedFiles;
      reportResult.scannedPackages = dependencies.scannedPackages;
      reportResult.dependencyCoverage = dependencies.dependencyCoverage;
    }
    const pillarValues: ScanValues = {
      ...values,
      project,
      baselineOptions,
      // Omit markup accepted only by the other pillars.
      fixCommand: sourceReport.fixAllCommand(
        command,
        project,
        command === 'perf' ? [...positionals, ...markupFiles.filter(isPerfMarkupFile)] : namedFiles,
        values,
      ),
      ...(command === 'rel' && { sourcePillar: 'reliability' }),
      ...(command === 'a11y' && { sourcePillar: 'accessibility' }),
      ...(scope && { changedLines: scope.changedLines }),
    };
    const lines: string[] = [];
    const print = (line: string) => lines.push(line);
    const code = exitCodeWithSkips(
      reportResult,
      isSecurity
        ? await sourceReport.printResult(reportResult, pillarValues, security.pillar, print)
        : await printResult(reportResult, pillarValues, print),
    );
    return {
      code,
      stdout: lines.map((line) => line + '\n').join(''),
      findingCount: collectCounts ? reportResult.findings.length : undefined,
    };
  }
  const unexpected: unknown[] = [];
  const outputs = await Promise.all(
    commands.map((command) => isolatedPillarOutput(jsonKeyByCommand[command], () => reportPillar(command), unexpected)),
  );
  const reports = Object.fromEntries(commands.map((command, index) => [jsonKeyByCommand[command], outputs[index]]));
  console.log(JSON.stringify(reports));
  notifyEditor(values.project ?? process.cwd());
  if (unexpected.length) throw unexpected[0];
  return Math.max(...outputs.map(({ code }) => code));
}

// The snapshot is optional; without it every rule still reports, using unknown-size wording.
function loadSchemaSnapshot(filename: string | undefined): void {
  useSnapshot(filename === undefined ? undefined : loadSnapshot(path.resolve(filename)));
}

// Loading the JS engine binds the shared rules to TypeScript 6, so it is required only once native
// is ruled out.
async function analyzeSourceCode(options: SourceCodeOptions, engine: string): Promise<PerformanceScanResult> {
  if (engine !== 'native') {
    // Go reads its own sources. The planner can still read individual files for ownership and batching.
    const preRead = plannedScanEngine() === 'go' ? undefined : await preReadSources(options);
    return { ...(await analyzeCliSources({ ...options, preRead })), engine: plannedScanEngine() };
  }
  const { analyzeNative } = await import('../engine/native.js');
  const result = analyzeNative(options);
  if (result.fallback) throw new Error(result.reason ?? 'The native engine is unavailable.');
  return { ...result, engine: 'native' };
}

// Raw SQL index rules parse synchronously during the scan, and the WASM parser can only load
// asynchronously.
async function loadSqlParser(): Promise<void> {
  return (await import('../sql/pg-parser.js')).ensureLoaded();
}
