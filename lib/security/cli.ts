// `loadwise sec`: flag parsing, policy discovery, the security scan, the report and its exit code.
import fs from 'node:fs';
import path from 'node:path';
import { parseArgs } from 'node:util';
import type { ParseArgsOptionsConfig } from 'node:util';
import { contractRules } from '../shared/rules/security/rule-ids.js';
import { baselineForScan, extractBaselineFlags } from '../shared/reporting/baseline.js';
import { loadSettings, loadSourceSettings } from '../shared/config.js';
import { resolveFormat } from '../shared/formats/index.js';
import { parseMinImpact } from '../shared/reporting/impact-levels.js';
import { fixPresentation } from '../shared/fix/fix-presentation.js';
import { terminalSafe } from '../shared/system/terminal-safe.js';
import { isEditorWatchSecurity } from '../shared/system/environment.js';
import { exitCodeWithSkips } from '../performance/cli/scan-outcome.js';
import type { Finding, ScanResult } from '../shared/types.js';
import type { LoadwiseSettings } from '../shared/types/settings.js';
import type { ChangedLines, SourceReportPillar, SourceReportResult } from '../shared/types/source-report.js';
import type { SourceAnalyzer } from '../performance/types/source-analyzer.js';
import type { PathPredicate } from './types/project-files.js';
import type { VulnerabilityLookupOptions } from './types/osv-vulnerability.js';
import { collectProjectChangedLines, fileKey } from '../shared/reporting/changed-findings.js';
import { scanFilter } from '../performance/cli/cli-output.js';
import {
  noteConfiglessCoverage,
  projectDirectory,
  relativeToCwd,
  sourcePolicy,
  workspaceTarget,
} from '../performance/cli/cli-policy.js';
import {
  projectConfig,
  configlessCoverage,
  implementationSource,
  isProjectDirectory,
  requireCompleteConfiglessSources,
} from '../shared/workspaces.js';
import { coveringConfig, sourceSettingsDirectory } from '../shared/covering-config.js';
import { listFiles } from '../shared/system/project-files.js';
import { noteOnce } from '../shared/reporting/coverage-notes.js';
import { enableCompileCache } from 'node:module';
import { noteOffline, main as mainCli } from './deps/cli.js';
import { scanDependencies, incompleteDependencyCoverage } from './deps/scan.js';
import { analyzeFile as analyzeSecurityFile } from './analyze.js';
import { noteTaintLimits, withTaintLimits } from './taint-limit-note.js';
import { kubernetesScanFilter, scanDockerfiles, scanProjectFiles } from './files/index.js';
import { templateRawHtmlRule } from './files/component-markup.js';
import { templateJavaScriptUrlRule } from './files/template-url-bindings.js';
import { analyzeSources, preReadSources } from '../performance/projects.js';
import { describePolicy } from '../performance/parallel/worker-policy.js';
import { plannedScanEngine, selectGoEngine } from '../performance/engine/go-engine.js';
import * as report from '../shared/reporting/source-report.js';
import { selectSkippedRules } from '../shared/reporting/skipped-rules.js';
import { sourceHistoryProject } from '../shared/fix/fix-history.js';
import { applyChosenFixes, applyFixes } from '../performance/cli/fix-cli.js';
import type * as Projects from '../performance/projects.js';

const usage = `Usage:
  loadwise sec [-p <project> | <files...>] [options]

Specialist commands
  loadwise sec deps --online [directory] [options]  Check lockfile advisories
  loadwise sec dockerfile <paths...> [options]       Check only the named Dockerfiles
  loadwise sec polyglot <paths...> [options]         Check non-JavaScript sources
Run loadwise sec <command> --help for specialist command options.

Source scan options
  -p <project>  --workspace <name|path>  --engine <auto|native|js>
  --loadwise-config <file>  --policy <file>  --online
  --staged | --changed-since <git-ref>  --ignore <rule-id>
  --json | --format <text|json|sarif|github>  --all-findings  (older name: --include-contextual)
  --min-impact <low|medium|high|critical>  --fail-on <all|contract>
  --baseline [file] | --write-baseline [file]
  --fix [--yes | --only <ids>] [--no-comments] [--no-format]

With no arguments, check tsconfig.json or jsconfig.json in the current directory. File checks can run without either.
Security checks read the row-scope sections (prismaScopes, drizzleScopes, kyselyScopes, typeormScopes, sequelizeScopes, mongooseScopes, mongodbScopes, mikroOrmScopes and knexScopes) from the "performance" section of loadwise.config.json, or from the file named by --policy.
The "security.trustedBindings" config adds review guidance for matched imports on supported findings.
Source checks use TypeScript 6 (--engine auto and js). --engine native (alias --native) uses the TypeScript 7 native compiler, which can differ in coverage. Rules that need a package's types stay silent until it is installed; rules that recognise libraries by their imports work without node_modules.
The js-yaml-unsafe-schema rule requires the JS engine; until js-yaml is installed it reports only an explicit v4 js-yaml-js-types schema.
--fix shows each available code fix and asks before applying it; --fix --yes skips the ValidationPipe whitelist change.
--fix --only id1,id2 applies exactly those findings' fixes without asking; with --json it prints { applied, alreadyApplied, failed }.
--fix adds a "// Loadwise <rule-id>: <why>" comment above each fixed statement and formats the changed lines with the project's Prettier; --no-comments and --no-format turn these off.
--staged and --changed-since report only findings on lines changed in the git index or since the point where the current branch left a ref, with a fix and a dismiss command per finding.
--online also checks the lockfile's packages against the OSV vulnerability database (only names and versions are sent; see loadwise sec deps -h); without it dependency checks are skipped with a note.
--all-findings (alias --include-contextual) lists lower-confidence findings (test sources, reviewed lines) after the default findings, with their reasons.
--ignore accepts any loadwise rule id. --fail-on contract exits 1 only for contract rules; no security rule is one yet.
Exit codes: 0 passed, 1 findings meeting the exit threshold, 2 invalid input, configuration or incomplete coverage.`;

const options = {
  help: { type: 'boolean', short: 'h' },
  project: { type: 'string', short: 'p' },
  native: { type: 'boolean' },
  engine: { type: 'string' },
  policy: { type: 'string' },
  workspace: { type: 'string', multiple: true, default: [] },
  'loadwise-config': { type: 'string' },
  format: { type: 'string' },
  'min-impact': { type: 'string' },
  'fail-on': { type: 'string', default: 'all' },
  'include-contextual': { type: 'boolean', default: false },
  json: { type: 'boolean' },
  online: { type: 'boolean' },
  ignore: { type: 'string', multiple: true, default: [] },
  fix: { type: 'boolean' },
  yes: { type: 'boolean' },
  only: { type: 'string', multiple: true, default: [] },
  comments: { type: 'boolean' },
  'no-comments': { type: 'boolean' },
  'no-format': { type: 'boolean' },
  staged: { type: 'boolean' },
  'changed-since': { type: 'string' },
  // Internal: a default `loadwise check` leaves the rules whose findings it would hide unrun (skipped-rules.ts).
  'skip-hidden-rules': { type: 'boolean' },
} satisfies ParseArgsOptionsConfig;

// The parsed command line, plus what the later steps derive from it: the engine, the finding ids
// named by --only and the config settings.
interface SecurityFlags {
  help?: boolean;
  project?: string;
  native?: boolean;
  engine?: string;
  policy?: string;
  workspace: string[];
  'loadwise-config'?: string;
  format?: string;
  'min-impact'?: string;
  'fail-on': string;
  'include-contextual': boolean;
  json?: boolean;
  online?: boolean;
  ignore: string[];
  fix?: boolean;
  yes?: boolean;
  only: string[];
  comments?: boolean;
  'no-comments'?: boolean;
  'no-format'?: boolean;
  staged?: boolean;
  'changed-since'?: string;
  'skip-hidden-rules'?: boolean;
  sourceEngine: SourceEngine;
  onlyIds: string[];
  settings?: LoadwiseSettings;
}

type SourceEngine = 'auto' | 'native' | 'js';

// The files and line ranges `--staged` and `--changed-since` limit the scan to.
interface ChangedScope {
  changedLines: ChangedLines;
  isChangedFile: PathPredicate;
}

type SourceScanOptions = Parameters<typeof Projects.analyzeSources>[0];
type WorkspaceTarget = NonNullable<ReturnType<typeof workspaceTarget>>;

// Everything the sources step learned that the later steps report on.
interface SourceScan {
  workspace: WorkspaceTarget | undefined;
  project: string | undefined;
  directory: string;
  filesOnly: boolean;
  result: SourceReportResult & { sourceScannedFiles?: number; engine?: string };
}

const pillar: SourceReportPillar = { command: 'sec', contractRules };
// Both the standalone scan and the shared source pass use the same security analyzer.
const analyzer: SourceAnalyzer = {
  pillar: 'security',
  analyzeFile: analyzeSecurityFile,
};

// The same choices as `loadwise perf --engine`.
function isSourceEngine(engine: string): engine is SourceEngine {
  return engine === 'auto' || engine === 'native' || engine === 'js';
}

function sourceEngine(values: Pick<SecurityFlags, 'native' | 'engine'>): SourceEngine {
  if (values.native && (values.engine ?? 'native') !== 'native')
    throw new Error('--native is an alias for --engine native.');
  let engine = values.native ? 'native' : (values.engine ?? 'auto');
  if (engine === 'go') {
    selectGoEngine();
    engine = 'js';
  } else if (values.native || values.engine !== undefined) {
    selectGoEngine(false);
  }
  if (!isSourceEngine(engine)) throw new Error('--engine must be auto, native, js or go.');
  return engine;
}

function parseSecurityArgs(args: readonly string[]): { values: SecurityFlags; positionals: string[] } {
  const parsed = parseArgs({ args, allowPositionals: true, options });
  const { positionals } = parsed;
  const values: SecurityFlags = { ...parsed.values, sourceEngine: 'auto', onlyIds: [] };
  if (values.help) return { values, positionals };
  if (values.project && positionals.length) throw new Error('Choose either a project or explicit source files.');
  if (!['all', 'contract'].includes(values['fail-on'])) throw new Error('--fail-on must be all or contract.');
  values.sourceEngine = sourceEngine(values);
  values.onlyIds = values.only
    .flatMap((list) => list.split(','))
    .map((id) => id.trim())
    .filter(Boolean);
  if (values.only.length && !values.fix) throw new Error('--only is only valid with --fix.');
  if (values.only.length && !values.onlyIds.length) throw new Error('--only needs at least one finding id.');
  const format = resolveFormat(values);
  parseMinImpact(values['min-impact']);
  if (values.fix && ['sarif', 'github'].includes(format))
    throw new Error('--format sarif and github cannot be combined with --fix.');
  if (values.fix && format === 'json' && !values.onlyIds.length)
    throw new Error('--fix prints a report with --json only with --only.');
  if (values.yes && !values.fix) throw new Error('--yes is only valid with --fix.');
  if ((values.comments || values['no-comments'] || values['no-format']) && !values.fix)
    throw new Error('--comments, --no-comments and --no-format are only valid with --fix.');
  if (values.staged && values['changed-since'] !== undefined)
    throw new Error('Choose either --staged or --changed-since.');
  const changed = values.staged || values['changed-since'] !== undefined;
  if (changed && (positionals.length || values.fix))
    throw new Error('--staged and --changed-since cannot be combined with explicit files or --fix.');
  return { values, positionals };
}

// Secrets, Dockerfile and compose checks read the project folder rather than the TypeScript
// program, so they run for a project (not for explicit source files) and report next to the code
// findings.
function scanFiles(
  values: Pick<SecurityFlags, 'project' | 'workspace' | 'settings' | 'ignore' | 'changed-since'>,
  positionals: readonly string[],
  workspace: WorkspaceTarget | undefined,
  isChangedFile?: PathPredicate,
): ScanResult {
  if (positionals.length) return { scannedFiles: 0, findings: [] };
  const project = path.resolve(values.project ?? '.');
  const root = fs.statSync(project).isDirectory() ? project : path.dirname(project);
  const roots =
    workspace && values.workspace.length ? workspace.packages.map(({ directory }) => path.resolve(directory)) : [root];
  const isIgnored = values.settings?.isIgnored;
  const base = process.cwd();
  const templateIgnored = values.ignore.includes(templateRawHtmlRule);
  return scanProjectFiles(roots, {
    isChangedFile,
    isIgnored: isIgnored && ((file, subtree) => isIgnored(base, file, subtree)),
    includeUntracked: values['changed-since'] !== undefined,
    shouldCheckMarkup: (file) =>
      !templateIgnored && values.settings?.isRuleEnabled(templateRawHtmlRule, base, file) !== false,
    shouldCheckUrlBindings: (file) =>
      !values.ignore.includes(templateJavaScriptUrlRule) &&
      values.settings?.isRuleEnabled(templateJavaScriptUrlRule, base, file) !== false,
    shouldCheckKubernetes: kubernetesScanFilter(values.settings, values.ignore),
  });
}

function changedScope(values: SecurityFlags): ChangedScope | undefined {
  if (!values.staged && values['changed-since'] === undefined) return;
  const changedLines = collectProjectChangedLines(
    { staged: values.staged, ref: values['changed-since'], allFiles: true },
    values.project,
  );
  return { changedLines, isChangedFile: (filename: string) => changedLines.has(fileKey(filename)) };
}

// Without a tsconfig.json, jsconfig.json or package.json no source is inferred, so a folder of
// sources would otherwise pass with only its project files checked.
function noteUnconfiguredSources(directory: string) {
  if (fs.statSync(path.join(directory, 'package.json'), { throwIfNoEntry: false })?.isFile()) return;
  if (!listFiles(directory).some((file) => implementationSource.test(file))) return;
  noteOnce(
    'unconfigured-sources:' + directory,
    `Note: ${directory} has no tsconfig.json, jsconfig.json or package.json, so its JavaScript and TypeScript sources were not checked. Pass source files explicitly or add a tsconfig.json.`,
  );
}

async function scanProjectSources(
  values: SecurityFlags,
  positionals: string[],
  scope: ChangedScope | undefined,
): Promise<SourceScan> {
  const workspace = workspaceTarget(values, positionals);
  const project = workspace ? relativeToCwd(workspace.directory) : values.project;
  const input = path.resolve(values.project ?? '.');
  const filesOnly =
    !workspace &&
    !positionals.length &&
    (await isProjectDirectory(input)) &&
    !projectConfig(input) &&
    !coveringConfig(input);
  const directory = filesOnly ? input : (workspace?.directory ?? projectDirectory(values.project, positionals));
  values.settings = loadSourceSettings(values, directory);
  selectSkippedRules(
    Boolean(values['skip-hidden-rules']) &&
      values.sourceEngine !== 'native' &&
      plannedScanEngine() === 'go' &&
      !values['include-contextual'] &&
      !values.fix,
    values.settings,
  );
  enableCompileCache?.();
  const coverage = filesOnly ? configlessCoverage(input) : undefined;
  const inferredFiles = coverage?.sources.length ? coverage.sources : undefined;
  if (coverage?.skippedSources.length) {
    if (values.fix) requireCompleteConfiglessSources(input, coverage.skippedSources);
    noteConfiglessCoverage(input, coverage.skippedSources);
  }
  if (filesOnly && !coverage) noteUnconfiguredSources(input);
  // The language server's incremental watcher reports the source findings of this project.
  const sourcesWatched = isEditorWatchSecurity() && !filesOnly && !values.fix;
  const result: SourceScan['result'] =
    (filesOnly && !inferredFiles) || sourcesWatched
      ? { scannedFiles: 0, findings: [], engine: values.sourceEngine === 'native' ? 'native' : plannedScanEngine() }
      : await analyzeWithEngine(
          {
            project: inferredFiles ? [] : (workspace?.configs ?? values.project),
            ownership: workspace?.ownership,
            files: positionals,
            standaloneFiles: inferredFiles ?? workspace?.standaloneFiles,
            policy: describePolicy(
              {
                ...sourcePolicy(values.policy, values.settings).read(),
                ruleOptions: values.settings.ruleOptions,
                isRuleEnabled: values.settings.isRuleEnabled,
                ignoredRules: values.ignore,
                minImpact: parseMinImpact(values['min-impact']),
                projectDirectory: values.settings.directory ?? directory,
                security: values.settings.security,
                // Only a scan of the whole project can tell that a declared model matches no code.
                completeScan: !scope && !values.workspace.length && !positionals.length,
              },
              { settingsDirectory: directory, explicitConfig: values['loadwise-config'] },
            ),
            onlyFiles: scanFilter(values.settings, scope),
            analyzers: [analyzer],
          },
          values.sourceEngine,
        );
  const taintCoverage = noteTaintLimits();
  if (taintCoverage) result.taintCoverage = taintCoverage;
  if (workspace) result.packages = workspace.packages;
  return { workspace, project, directory, filesOnly, result };
}

const nativeCoverageNote =
  'Note: TypeScript 7 native engine coverage can differ from the JS engine (and js-yaml-unsafe-schema requires the JS engine). Rerun with --engine js to compare findings.';

// auto and js use TypeScript 6; native runs only when asked for. Loading the JS
// engine binds the shared rules to TypeScript 6, so it is required only when native is not chosen.
async function analyzeWithEngine(
  options: SourceScanOptions,
  engine: SourceEngine,
): Promise<ScanResult & { engine: string }> {
  if (engine !== 'native') {
    const preRead = await preReadSources(options);
    return { ...analyzeSources({ ...options, preRead }), engine: plannedScanEngine() };
  }
  console.error(nativeCoverageNote);
  const { analyzeNative } = await import('../performance/engine/native.js');
  const outcome = analyzeNative(options);
  // A fallback is only offered when the caller asks for one, which this scan does not.
  if (outcome.fallback) throw new Error(outcome.reason ?? 'The native engine is unavailable.');
  return { ...outcome, engine: 'native' };
}

function assertBaselineAndScopeCompatible(
  baselineOptions: ReturnType<typeof baselineForScan>,
  values: SecurityFlags,
  scope: ChangedScope | undefined,
) {
  if ((baselineOptions.baseline || baselineOptions.writeBaseline) && values.fix) {
    throw new Error('--baseline and --write-baseline cannot be combined with --fix.');
  }
  if (baselineOptions.writeBaseline && scope) {
    throw new Error('--write-baseline records every finding; it cannot be combined with --staged or --changed-since.');
  }
}

// With nothing changed there is nothing to scan, so text and json output can be answered without
// loading the compiler.
function printEmptyChangedScope(values: SecurityFlags, scope: ChangedScope | undefined, format: string) {
  if (!scope || scope.changedLines.size || values.online || !['text', 'json'].includes(format)) return false;
  if (values.ignore.length) loadSourceSettings(values, sourceSettingsDirectory(values.project));
  const engine = values.sourceEngine === 'native' ? 'native' : plannedScanEngine();
  console.log(
    format === 'json'
      ? JSON.stringify({ scannedFiles: 0, findings: [], engine })
      : 'No changed JavaScript or TypeScript files.',
  );
  return true;
}

async function addDependencyFindings(
  result: SourceScan['result'],
  values: SecurityFlags,
  scope: ChangedScope | undefined,
  directory: string,
  dependencyScanOptions?: VulnerabilityLookupOptions,
) {
  if (!values.online) {
    if (!scope) noteOffline(directory);
    return;
  }
  const dependencies = await scanDependencies(directory, dependencyScanOptions);
  result.findings.push(...dependencies.findings);
  result.scannedFiles += dependencies.scannedFiles;
  result.scannedPackages = dependencies.scannedPackages;
  result.dependencyCoverage = dependencies.dependencyCoverage;
}

function runFixMode(
  { result, project, directory }: Pick<SourceScan, 'result' | 'project' | 'directory'>,
  values: SecurityFlags,
  positionals: readonly string[],
  format: string,
) {
  report.assignFindingIds(result.findings, report.findingRoot(project));
  const historyProject = sourceHistoryProject(directory, positionals);
  const roots = project ? [project] : positionals.length ? positionals : ['.'];
  // Named ids are explicit, so they reach contextual and ignored findings too.
  if (values.onlyIds.length) {
    return applyChosenFixes(result.findings, values.onlyIds, {
      json: format === 'json',
      skippedFiles: result.skippedFiles,
      checker: 'sec',
      project: historyProject,
      roots,
      ...fixPresentation(values),
    });
  }
  const findings = report.selectFindings(result, { ...values, projectDirectory: directory });
  const validationReview = ({ ruleId }: Finding) => ruleId === 'nest-validation-without-whitelist';
  const withheld = values.yes ? findings.filter(validationReview) : [];
  const applicable = withheld.length ? findings.filter((finding: Finding) => !validationReview(finding)) : findings;
  if (withheld.length) console.log(`${withheld.length} validation whitelist finding(s) require individual review.`);
  return applyFixes(applicable, {
    all: values.yes,
    checker: 'sec',
    project: historyProject,
    roots,
    withheld,
    ...fixPresentation(values),
  });
}

function specializedUsage(command: 'polyglot' | 'dockerfile'): string {
  const description =
    command === 'dockerfile'
      ? 'Checks only the named Dockerfiles.'
      : 'Checks non-JavaScript sources (Python, Go, Java, C#, Rust).';
  return `Usage:
  loadwise sec ${command} <paths...> [--format text|json|sarif|github] [--json] [--min-impact low|medium|high|critical] [--all-findings] [--loadwise-config <file>]

${description}
Exit codes: 0 passed, 1 findings, 2 invalid input or configuration.`;
}

async function runSpecializedFiles(command: 'polyglot' | 'dockerfile', args: readonly string[]): Promise<number> {
  const { values, positionals } = parseArgs({
    args,
    allowPositionals: true,
    options: {
      help: { type: 'boolean', short: 'h' },
      json: { type: 'boolean' },
      format: { type: 'string' },
      'min-impact': { type: 'string' },
      'include-contextual': { type: 'boolean', default: false },
      'loadwise-config': { type: 'string' },
    },
  });
  if (values.help) {
    console.log(specializedUsage(command));
    return 0;
  }
  resolveFormat(values);
  parseMinImpact(values['min-impact']);
  if (!positionals.length)
    throw new Error(
      command === 'dockerfile' ? 'Pass at least one Dockerfile.' : 'Pass at least one file or directory to polyglot.',
    );
  const directory = process.cwd();
  const settings = loadSettings({ directory, explicit: values['loadwise-config'] });
  const result =
    command === 'dockerfile'
      ? scanDockerfiles(positionals, (file) => settings.isIgnored?.(directory, file) === true)
      : await (
          await import('./polyglot.js')
        ).checkSecurityPolyglot(positionals, settings.isIgnored, settings.isRuleOffEverywhere);
  const printable: SourceReportResult = {
    scannedFiles: result.scannedFiles,
    findings: result.findings,
    ...(result.skippedFiles ? { skippedFiles: result.skippedFiles } : {}),
  };
  const code = await report.printResult(
    printable,
    { ...values, ignore: [], settings, projectDirectory: directory },
    pillar,
  );
  return exitCodeWithSkips(printable, code);
}

async function main(args: readonly string[], dependencyScanOptions?: VulnerabilityLookupOptions) {
  if (args[0] === 'deps') return mainCli(args.slice(1), dependencyScanOptions);
  if (args[0] === 'polyglot' || args[0] === 'dockerfile') return runSpecializedFiles(args[0], args.slice(1));
  const { args: sourceArgs, ...baselineFlags } = extractBaselineFlags(args);
  const { values, positionals } = parseSecurityArgs(sourceArgs);
  const baselineOptions = baselineForScan(
    baselineFlags,
    values,
    positionals.map((file) => path.resolve(file)),
  );
  if (values.help) {
    console.log(usage);
    return 0;
  }
  const scope = changedScope(values);
  assertBaselineAndScopeCompatible(baselineOptions, values, scope);
  const format = resolveFormat(values);
  if (printEmptyChangedScope(values, scope, format)) return 0;
  const { workspace, project, directory, filesOnly, result } = await withTaintLimits(() =>
    scanProjectSources(values, positionals, scope),
  );
  const sourceScannedFiles = result.scannedFiles;
  await addDependencyFindings(result, values, scope, directory, dependencyScanOptions);
  const fileReport = scanFiles(values, positionals, workspace, scope?.isChangedFile);
  if (filesOnly) result.scannedFiles += fileReport.scannedFiles;
  // Keep the aggregate count compatible while exposing the source count when auxiliary scans contribute.
  if (result.scannedFiles !== sourceScannedFiles) result.sourceScannedFiles = sourceScannedFiles;
  result.findings.push(...fileReport.findings);
  if (fileReport.skippedFiles?.length) {
    result.skippedFiles = [...(result.skippedFiles ?? []), ...fileReport.skippedFiles];
  }
  if (values.fix) {
    // Named IDs explicitly authorize independent edits. Keep the coverage loss in their receipt.
    const skipped = values.onlyIds.length ? undefined : fileReport.skippedFiles?.[0];
    const incomplete = incompleteDependencyCoverage(result) ?? (skipped && `the scan skipped ${skipped.file}`);
    if (incomplete) {
      console.error(terminalSafe(`Cannot apply security fixes because ${incomplete}. No fixes applied.`));
      return 2;
    }
    return exitCodeWithSkips(result, await runFixMode({ result, project, directory }, values, positionals, format));
  }
  const fixCommand = report.fixAllCommand('sec', project, positionals, { ...values, readOnly: workspace?.readOnly });
  const code = await report.printResult(
    result,
    { ...values, project, projectDirectory: directory, baselineOptions, fixCommand, changedLines: scope?.changedLines },
    pillar,
  );
  return exitCodeWithSkips(result, code);
}

export { main, analyzer, scanFiles, pillar, usage };
