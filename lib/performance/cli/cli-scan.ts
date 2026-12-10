import fs from 'node:fs';
import path from 'node:path';
import { rulesByPillar } from '../../shared/rule-registry.js';
import { sourceCheckOptions, validateSourceOptions } from '../analysis/source-options.js';
import { annotateImpact, filterMinImpact } from '../../shared/reporting/impact-levels.js';
import { configFileName, loadSettings } from '../../shared/config.js';
import { baselineForScan } from '../../shared/reporting/baseline.js';
import { recordSkippedFile } from '../../shared/reporting/coverage-notes.js';
import { resolveFormat } from '../../shared/formats/index.js';
import { collectFixSignals } from '../../shared/reporting/automatic-fix-signal.js';
import { withReviewFixes } from '../../shared/fix/review-fix-mode.js';
import { printWatchReport, watchSecurity } from './watch-security.js';
import { terminalSafe } from '../../shared/system/terminal-safe.js';
import { isEditorScan } from '../../shared/system/environment.js';
import { fixPresentation } from '../../shared/fix/fix-presentation.js';
import {
  editorAnalyzers,
  exitCodeWithSkips,
  isolatedPillarOutput,
  noteEmptyIgnoredScan,
  reportSourceResult,
} from './scan-outcome.js';
import type { Finding, SkippedFile } from '../../shared/types.js';
import type { BaselineFlagOptions } from '../../shared/types/baseline.js';
import type { SourceAnalyzer } from '../types/source-analyzer.js';
import type { SourceCheckValues } from '../types/source-check-values.js';
import {
  coveringConfig,
  configlessCoverage,
  projectConfig,
  requireCompleteConfiglessSources,
} from '../../shared/workspaces.js';
import { enableCompileCache } from 'node:module';
import { notifyEditor } from '../../shared/agent/notify-editor.js';
import { sourceHistoryProject } from '../../shared/fix/fix-history.js';
import { applyChosenFixes, applyFixes } from './fix-cli.js';
import { loadSnapshot, useSnapshot } from '../schema/context.js';
import { appendPrismaSchemaFindings } from './prisma-schema-findings.js';
import * as sourceReport from '../../shared/reporting/source-report.js';
import * as security from '../../security/cli.js';
import { sharedSecurityInputs } from './shared-security-inputs.js';
import {
  analyzeSources,
  performanceAnalyzers,
  preReadSources,
  accessibilityAnalyzer,
  reliabilityAnalyzer,
  reliabilityAnalyzers,
} from '../projects.js';
import {
  accessibilityCommand,
  jsonKeyByCommand,
  performanceCommand,
  pillarOfFinding,
  reliabilityCommand,
  takePillar,
} from '../analysis/source-pillars.js';
import type { EngineCommand } from '../analysis/source-pillars.js';
import type { SourceCommand } from '../types/source-command.js';
import { version as tsVersion } from 'typescript';
import { errorMessage, parseCommand, showHelp } from './cli-arguments.js';
import { reliabilityUsage } from '../../reliability/usage.js';
import { accessibilityUsage } from '../../accessibility/usage.js';
import { hasFrontendSources, mayHavePerfMarkup } from '../../accessibility/frontend-detect.js';
import { appendMarkupFindings, hasMarkupCoverage, isVueFile, markupScan, partitionMarkupInputs } from './cli-markup.js';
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
import type {
  AnalyzedSource,
  CheckWithPillarsInput,
  ExitCodeReporter,
  FindingsReporter,
  PerformanceScanResult,
  PillarOutput,
  PolicySource,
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

function markupForSourceScan(input: Parameters<typeof markupScan>[0], command: SourceCommand, editorScan: boolean) {
  if (command === 'a11y' || (command === 'perf' && !editorScan)) return markupScan(input, command);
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
  if (scope && !scope.changedLines.size && !parsedValues.online) {
    printEmptyChangedReport(parsedValues, commands);
    return 0;
  }
  await loadSqlParser();
  loadSchemaSnapshot(parsedValues.schema);
  const workspace = workspaceTarget(parsedValues, namedFiles);
  if (workspace && parsedValues.watch) throw new Error('--watch needs one project config, not a monorepo.');
  // The folder that names the project in ids, the policy lookup and the printed fix command.
  const project = workspace ? relativeToCwd(workspace.directory) : parsedValues.project;
  // Node reuses bytecode for the compiler across invocations. Each run still reads the current
  // project.
  enableCompileCache?.();
  const { directory, inferredFiles } = resolveScanInputs(
    parsedValues,
    namedFiles,
    workspace,
    !namedFiles.length &&
      isConfiglessDirectory(parsedValues.project) &&
      (pillar.command === 'a11y' || (supportsMarkup && mayHavePerfMarkup(path.resolve(parsedValues.project ?? '.')))),
  );
  const values: ScanValues = {
    ...parsedValues,
    readOnly: workspace?.readOnly,
    // CLI --ignore ids are filtered by selectFindings, so the settings only add the config's own
    // filters.
    settings: loadSettings({ directory, explicit: parsedValues['loadwise-config'] }),
    // The default baseline file sits in the same folder.
    projectDirectory: directory,
    sourcePillar: pillar.jsonKey,
  };
  const policyFilename = sourcePolicy(values.policy, values.settings).filename;
  const runsPerformance = pillar.command === 'perf' || withCommands.includes('perf');
  const policyForSettings = (settings: typeof values.settings) => ({
    ...sourcePolicy(values.policy, settings).read(),
    ruleOptions: settings.ruleOptions,
    // Override globs are relative to the config file's folder, which can differ from the scan folder.
    projectDirectory: settings.filename ? path.dirname(settings.filename) : directory,
    security: settings.security,
    performanceRuleEnabled: (ruleId: string, filename: string) =>
      runsPerformance &&
      !values.ignore.includes(ruleId) &&
      // One-shot scans already omit ignored roots before running any source analyzer.
      (!values.watch || !settings.isIgnored?.(directory, filename)) &&
      settings.isRuleEnabled(ruleId, directory, filename),
  });
  const policy = policyForSettings(values.settings);
  if (withCommands.length)
    return checkWithPillars({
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
    });
  if (values.watch) return watchSource(values, policyFilename, policyForSettings, policy);
  const markupInput = { values, workspace, scope, markupFiles, hasNamedSources: positionals.length > 0 };
  const markup = markupForSourceScan(markupInput, pillar.command, isEditorScan());
  const scanned = await scanSource({
    values,
    positionals,
    workspace,
    inferredFiles,
    policy,
    scope,
    engine,
    report,
    analyzers: analyzersByCommand[pillar.command],
    allowNoSourceFiles: pillar.command === 'perf' && hasMarkupCoverage(markup),
    skipProgram: skipsProgram({
      command: pillar.command,
      values,
      workspace,
      sourceFiles: positionals,
      markupFiles,
      inferredFiles,
    }),
  });
  const { result } = scanned;
  if (markup) appendMarkupFindings(result, markup);
  if (workspace && workspace.packages.length > 1) result.packages = workspace.packages;
  noteEmptyIgnoredScan(result, values, scope);
  if (!namedFiles.length && pillar.command !== 'a11y')
    appendPrismaSchemaFindings(result, workspace?.configs ?? [project ?? '.'], scope);
  if (values.fix && report === printResult) {
    return exitCodeWithSkips(result, await applySourceFixes(result, values, onlyIds, project, namedFiles));
  }
  // The editor's reporter shows every pillar the pass found; the terminal report shows this checker's.
  if (report === printResult) result.findings = takePillar(result.findings, pillar.jsonKey);
  // The editor runs accessibility's markup pass after template changes, separately from the TS watcher.
  if (pillar.command === 'a11y' && isEditorScan()) appendMarkupFindings(result, markupScan(markupInput, 'perf'));
  const code = await reportSourceResult({
    ...scanned,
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
): { directory: string; inferredFiles: string[] | undefined } {
  // A monorepo root keeps its policy and config at the root, beside no project config.
  const input = path.resolve(values.project ?? '.');
  const coverage = !workspace && !positionals.length && !values.watch ? configlessCoverage(input) : undefined;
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

async function watchSource(
  values: ScanValues,
  policyFilename: string | undefined,
  policyForSettings: (settings: ScanValues['settings']) => ReturnType<PolicySource['read']>,
  initialPolicy: ReturnType<PolicySource['read']>,
): Promise<number> {
  const { watchProject } = await import('./watch.js');
  let current = { settings: values.settings, policy: initialPolicy };
  const settingsFilename = current.settings.filename ?? path.join(values.projectDirectory, configFileName);
  const requiredSettings = settingsFilename === policyFilename ? settingsFilename : values['loadwise-config'];
  const logError = (error: unknown) => {
    const message = typeof error === 'object' && error !== null && 'message' in error ? error.message : error;
    // The editor must distinguish an unusable refresh from ordinary stderr coverage notes.
    if (process.env.LOADWISE_EDITOR_WATCH_EVENTS === '1' && values.json) {
      console.log(JSON.stringify({ watchError: terminalSafe(String(message)) }));
    } else {
      console.error(typeof message === 'string' ? terminalSafe(message) : message);
    }
  };
  const { securityAnalyzer, policyForSettings: watchPolicy } = watchSecurity(values, policyForSettings);
  const watcher = withReviewFixes(resolveFormat(values) !== 'text', () =>
    watchProject(values.project ?? '.', {
      securityAnalyzer,
      policySource: {
        filename: policyFilename,
        settingsFilename,
        read() {
          let candidateSettings: ScanValues['settings'] | undefined;
          try {
            candidateSettings = loadSettings({ directory: values.projectDirectory, explicit: requiredSettings });
            const policy = watchPolicy(candidateSettings);
            current = { settings: candidateSettings, policy };
            return policy;
          } catch (error) {
            // Keep the existing error behavior for the original query-policy inputs.
            if (settingsFilename === policyFilename || (values.policy !== undefined && candidateSettings)) throw error;
            console.error('Keeping previous watch settings: ' + terminalSafe(errorMessage(error)));
            return values.policy === undefined ? current.policy : watchPolicy(current.settings);
          }
        },
      },
      onResult(result, securityResult) {
        appendPrismaSchemaFindings(result, [values.project ?? '.']);
        void printWatchReport(result, securityResult, { ...values, settings: current.settings }).catch(logError);
      },
      onError: logError,
    }),
  );
  const closeWatcher = () => {
    watcher.close();
  };
  process.once('SIGINT', closeWatcher);
  process.once('SIGTERM', closeWatcher);
  return 0;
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
}: ScanSourceInput): Promise<AnalyzedSource> {
  if (skipProgram) return { result: { scannedFiles: 0, findings: [], engine: 'js' }, usedFallback: false };
  // The editor watcher checks repeatedly in one process, which keeps it on the JS compiler. It
  // shows the reliability and security findings too, from the same Program.
  const editor = report !== printResult;
  return await withReviewFixes(values.fix || resolveFormat(values) !== 'text', async () =>
    analyzeSourceCode(
      {
        project: inferredFiles ? [] : (workspace?.configs ?? values.project),
        ownership: workspace?.ownership,
        files: positionals,
        standaloneFiles: inferredFiles ?? workspace?.standaloneFiles,
        standaloneScope: workspaceSweepRoots(workspace, values.workspace),
        standaloneExcluded: workspace?.skippedSources,
        policy,
        onlyFiles: scanFilter(values.settings, scope),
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
  const preRead = skipProgram
    ? undefined
    : await preReadSources({
        project: workspace?.configs ?? values.project,
        files: inferredFiles ?? positionals,
        onlyFiles,
      });
  const standaloneReliabilitySkips: SkippedFile[] = [];
  const result: PerformanceScanResult = skipProgram
    ? { scannedFiles: 0, findings: [] }
    : withReviewFixes(values.fix || resolveFormat(values) !== 'text', () =>
        analyzeSources({
          project: inferredFiles ? [] : (workspace?.configs ?? values.project),
          ownership: workspace?.ownership,
          files: positionals,
          standaloneFiles: inferredFiles ?? workspace?.standaloneFiles,
          standaloneScope: workspaceSweepRoots(workspace, values.workspace),
          standaloneExcluded: workspace?.skippedSources,
          standaloneReliabilitySkips,
          policy,
          onlyFiles,
          analyzers: sharedAnalyzers(commands),
          allowNoSourceFiles: hasMarkupCoverage(performanceMarkup),
          preRead,
        }),
      );
  const namedFiles = [...positionals, ...markupFiles];
  if (!namedFiles.length && commands.some((command) => command !== 'a11y'))
    appendPrismaSchemaFindings(result, workspace?.configs ?? [project ?? '.'], scope);
  if (workspace) result.packages = workspace.packages;
  const securityInputs = withSecurity
    ? await sharedSecurityInputs(values, securityProjectScope ? positionals : namedFiles, workspace, scope)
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
    const findings = takePillar(result.findings, jsonKey);
    if (isSecurity) findings.push(...(securityFiles?.findings ?? []), ...(dependencies?.findings ?? []));
    const reportResult: PerformanceScanResult = { ...result, findings };
    if (command === 'rel' && standaloneReliabilitySkips.length) {
      reportResult.skippedFiles = [...(result.skippedFiles ?? []), ...standaloneReliabilitySkips];
    }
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
      // A standalone perf run accepts only Vue templates among the markup files, so other markup stays out of its fix command.
      fixCommand: sourceReport.fixAllCommand(
        command,
        project,
        command === 'perf' ? [...positionals, ...markupFiles.filter(isVueFile)] : namedFiles,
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

// Only the first sentence: the full TypeScript 7 diagnostic list repeats itself and buries the
// findings.
function firstReason(reason: string): string {
  return reason.split(/(?<=\.)\s+/)[0].replace(/\.$/, '');
}

// Loading the JS engine binds the shared rules to TypeScript 6, so it is required only once native
// is ruled out.
async function analyzeSourceCode(options: SourceCodeOptions, engine: string): Promise<AnalyzedSource> {
  if (engine === 'js') {
    const preRead = await preReadSources(options);
    return { result: { ...analyzeSources({ ...options, preRead }), engine }, usedFallback: false };
  }
  const { analyzeNative } = await import('../engine/native.js');
  const result = analyzeNative({
    ...options,
    fallback: engine === 'auto',
  });
  if (!result.fallback) return { result: { ...result, engine: 'native' }, usedFallback: false };
  const preRead = await preReadSources(options);
  const fallbackResult = analyzeSources({ ...options, preRead });
  if (result.reason) {
    console.error(
      terminalSafe(
        `Note: TypeScript 7 cannot load this project (${firstReason(result.reason)}); used TypeScript ${tsVersion}.`,
      ),
    );
  } else {
    console.error('Note: the TypeScript 7 native compiler is not available; used the JS engine.');
  }
  return { result: { ...fallbackResult, engine: 'js' }, usedFallback: true };
}

// Raw SQL index rules parse synchronously during the scan, and the WASM parser can only load
// asynchronously.
async function loadSqlParser(): Promise<void> {
  return (await import('../sql/pg-parser.js')).ensureLoaded();
}
