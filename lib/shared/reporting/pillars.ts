// The checkers `loadwise check` can run, in report order. Each runs as a child process of the loadwise CLI, so it keeps
// its own process-wide state and output.
import { optionArguments } from '../system/shell-argument.js';
import { spawnChecker } from './spawn-checker.js';
import { withChildBudget } from '../../performance/parallel/concurrency.js';
import { conventionalProjects } from '../conventional-projects.js';
import {
  configlessSources,
  coveringConfig,
  hasWorkspaceSources,
  missingSourcesDetail,
  projectConfig,
} from '../workspaces.js';
import type { Finding } from '../types.js';
import type { PillarName } from '../types/pillar-name.js';
import type { ChildRun, PillarDefinition, PillarRunOptions } from '../types/checker-run.js';
import { cachedRun, withSharedInputFingerprint } from '../analysis/scan-cache.js';
import { isRecord } from '../system/is-record.js';
import { isFindingCount } from './automatic-fix-signal.js';
import { checkerDetails, pillarNames, titleList } from './checker-names.js';
import { rulesByPillar } from '../rule-registry.js';
import { hasInfrastructureFiles } from '../../security/files/index.js';
import { hasFrontendSourcesInWorkspaces, mayHavePerfMarkup } from '../../accessibility/frontend-detect.js';

/** The reports of the source checkers when one child ran them together. */
interface SharedRun {
  reports: Partial<Record<PillarName, ChildRun | undefined>>;
}

/** The checkers that can share one type-checked Program through `--with`. */
const sourcePillarNames: ReadonlySet<string> = new Set(['perf', 'rel', 'sec', 'a11y']);

interface FindingsReport {
  findings: Finding[];
  [detail: string]: unknown;
}

function isFindingsReport(value: unknown): value is FindingsReport {
  return isRecord(value) && Array.isArray(value.findings);
}

/** What the source checkers print together under `--with`: one run per selected checker. */
type SharedEnvelope = Partial<Record<PillarName, ChildRun>>;

function isChildRun(value: unknown): value is ChildRun {
  return (
    isRecord(value) &&
    typeof value.code === 'number' &&
    typeof value.stdout === 'string' &&
    (value.stderr === undefined || typeof value.stderr === 'string') &&
    (value.findingCount === undefined || isFindingCount(value.findingCount))
  );
}

function parseSharedEnvelope(stdout: string, keys: readonly PillarName[]): SharedEnvelope | undefined {
  if (!stdout) return;
  try {
    const value: unknown = JSON.parse(stdout);
    if (isRecord(value) && keys.every((key) => isChildRun(value[key]))) return value;
  } catch {
    // Malformed output is reported as incomplete for every requested checker.
  }
}

const invalidInputCode = 2;

async function runSharedChecker(args: readonly string[], keys: readonly PillarName[]) {
  const cwd = process.cwd();
  let fresh: SharedEnvelope | undefined;
  const run = await cachedRun(args, cwd, async (receiveFingerprint, sourceWatch, workingTreeListing) => {
    const child = await spawnChecker(args, cwd, receiveFingerprint, sourceWatch, undefined, workingTreeListing);
    // Exit 1 is cacheable only when the child actually returned its reports.
    const envelope = parseSharedEnvelope(child.stdout, keys);
    if (!envelope) return { code: invalidInputCode, stdout: '', stderr: child.stderr };
    fresh = envelope;
    if (keys.some((key) => envelope[key]?.code === invalidInputCode)) return { ...child, code: invalidInputCode };
    return child;
  });
  return { run, envelope: fresh ?? parseSharedEnvelope(run.stdout, keys) };
}

// An unchanged project replays the stored report; see scan-cache.ts for what invalidates it.
function runChecker(args: readonly string[], cwd = process.cwd()): Promise<ChildRun> {
  return cachedRun(args, cwd, (receiveFingerprint, sourceWatch, workingTreeListing) =>
    spawnChecker(args, cwd, receiveFingerprint, sourceWatch, undefined, workingTreeListing),
  );
}

// With --changed-since, API contract breaks join the reliability report: the same deploy-safety
// gate as migrations.
function runContractChecks({ directory, contractFlags }: PillarRunOptions): Promise<ChildRun | undefined> {
  if (!contractFlags) return Promise.resolve(undefined);
  return runChecker(['rel', 'contracts', ...contractFlags, '--report-root', process.cwd()], directory);
}

function mergeContractReport(
  source: ChildRun | undefined,
  contracts: ChildRun | undefined,
  contractFlags: readonly string[] | undefined,
): ChildRun | undefined {
  if (!contracts) return source;
  if (!source) return contracts;
  const code = [source.code, contracts.code].includes(invalidInputCode)
    ? invalidInputCode
    : Math.max(source.code, contracts.code);
  const stderr = source.stderr + contracts.stderr;
  if (contracts.code === invalidInputCode && !contracts.stdout.trim()) return { ...source, code, stderr };
  if (!contractFlags?.includes('--json')) {
    const findingCount = (source.findingCount ?? 0) + (contracts.findingCount ?? 0);
    return { ...source, code, stdout: source.stdout + contracts.stdout, stderr, findingCount };
  }
  let sourceReport: FindingsReport | undefined;
  let contractReport: FindingsReport;
  try {
    const parsedSource: unknown = source.stdout.trim() ? JSON.parse(source.stdout) : { findings: [] };
    if (!isFindingsReport(parsedSource)) throw new Error('Malformed JSON report.');
    sourceReport = parsedSource;
    const parsedContract: unknown = JSON.parse(contracts.stdout);
    if (!isFindingsReport(parsedContract)) throw new Error('Malformed JSON report.');
    contractReport = parsedContract;
  } catch {
    return {
      code: invalidInputCode,
      stdout: contracts.code === invalidInputCode && sourceReport ? source.stdout : '',
      stderr: stderr || 'Checker produced invalid JSON output.\n',
    };
  }
  return {
    code,
    findingCount: sourceReport.findings.length + contractReport.findings.length,
    ...((source.hasAutomaticFixes || contracts.hasAutomaticFixes) && { hasAutomaticFixes: true }),
    stdout: JSON.stringify({
      ...sourceReport,
      findings: [...sourceReport.findings, ...contractReport.findings],
      ...(contractReport.incomplete === true && { incomplete: true }),
    }),
    stderr,
  };
}

function directoryArgument(directory: string): string {
  return directory.startsWith('-') ? './' + directory : directory;
}

function workspaceArguments(workspaces: readonly string[]): string[] {
  return workspaces.flatMap((selector) => optionArguments('--workspace', selector));
}

function hasConventionalSources(directory: string, flags: readonly string[]): boolean {
  return (
    !flags.some((flag) => /^--(?:loadwise-config|policy)(?:=|$)/.test(flag)) &&
    conventionalProjects(directory).length > 0
  );
}

// `command` is perf, rel or a11y, which run the same source check.
function runSourceChecker(
  command: 'perf' | 'rel' | 'a11y',
  { directory, flags, workspaces, relative }: PillarRunOptions,
): Promise<ChildRun | undefined> {
  const workspaceFlags = workspaceArguments(workspaces);
  // Sending the folder keeps source files outside its config eligible for standalone rules.
  if (
    workspaces.length ||
    projectConfig(directory) ||
    hasWorkspaceSources(directory) ||
    hasConventionalSources(directory, flags) ||
    configlessSources(directory) ||
    coveringConfig(directory) ||
    (command === 'perf' && mayHavePerfMarkup(directory))
  ) {
    return runChecker([command, '-p', directoryArgument(relative(directory)), ...workspaceFlags, ...flags]);
  }
  console.error(
    `Note: no tsconfig.json or jsconfig.json in ${directory}${missingSourcesDetail(directory)}; skipped the ${titleList([command])} checker.`,
  );
  return Promise.resolve(undefined);
}

const noFrontendNote = (directory: string): string =>
  `Note: no frontend sources (JSX, HTML, Vue, Svelte or Angular templates) in ${directory}; skipped the accessibility checker.`;

// A project of plain markup has no tsconfig.json; the checker then reads its markup files alone.
function runAccessibilityChecker(
  options: PillarRunOptions,
  applicable = hasFrontendSourcesInWorkspaces(options.directory, options.workspaces),
): Promise<ChildRun | undefined> {
  if (!applicable) {
    return Promise.resolve({
      code: 0,
      stdout: '',
      stderr: noFrontendNote(options.directory) + '\n',
      notApplicable: 'no-frontend-sources',
    });
  }
  const { directory, flags, workspaces, relative } = options;
  const workspaceFlags = workspaceArguments(workspaces);
  return runChecker(['a11y', '-p', directoryArgument(relative(directory)), ...workspaceFlags, ...flags]);
}

function runSecurityDependencies({ directory, flags, relative }: PillarRunOptions): Promise<ChildRun> {
  // Lockfile findings cover the pinned versions, regardless of which source lines changed.
  const dependencyFlags: string[] = [];
  for (let index = 0; index < flags.length; index++) {
    if (['--staged', '--skip-hidden-rules'].includes(flags[index]) || flags[index].startsWith('--changed-since='))
      continue;
    if (flags[index] === '--changed-since') index++;
    else dependencyFlags.push(flags[index]);
  }
  return runChecker(['sec', 'deps', '--online', directoryArgument(relative(directory)), ...dependencyFlags]);
}

function runFileSecurity(options: PillarRunOptions): Promise<ChildRun | undefined> | undefined {
  const { directory, relative, flags, online, workspaces } = options;
  if (hasInfrastructureFiles(directory)) {
    const workspaceFlags = workspaceArguments(workspaces);
    return runChecker([
      'sec',
      '-p',
      directoryArgument(relative(directory)),
      ...workspaceFlags,
      ...flags,
      ...(online ? ['--online'] : []),
    ]);
  }
  if (online) return runSecurityDependencies(options);
}

// findingRoot is the folder the checker's finding paths are relative to. Each run receives {
// directory, flags, relative } and resolves to the child's { code, stdout, stderr }, or to
// undefined when the pillar does not apply to the directory.
const pillars: PillarDefinition[] = [
  {
    ...checkerDetails('perf'),
    ruleIds: () => rulesByPillar.performance.knownRules,
    findingRoot: () => process.cwd(),
    run: (options: PillarRunOptions) => runSourceChecker('perf', options),
  },
  {
    ...checkerDetails('rel'),
    ruleIds: () => rulesByPillar.reliability.knownRules,
    findingRoot: () => process.cwd(),
    async run(options: PillarRunOptions) {
      // Independent child processes, so they run side by side as in the shared run.
      const [source, contracts] = await Promise.all([runSourceChecker('rel', options), runContractChecks(options)]);
      return mergeContractReport(source, contracts, options.contractFlags);
    },
  },
  {
    ...checkerDetails('maint'),
    ruleIds: () => rulesByPillar.maintainability.knownRules,
    findingRoot: (directory: string) => directory,
    run: ({ directory, flags, workspaces, relative }) =>
      runChecker(['maint', directoryArgument(relative(directory)), ...workspaceArguments(workspaces), ...flags]),
  },
  {
    ...checkerDetails('sec'),
    ruleIds: () => rulesByPillar.security.knownRules,
    findingRoot: () => process.cwd(),
    run({ directory, flags, relative, workspaces, online }) {
      const onlineFlags = online ? ['--online'] : [];
      if (
        workspaces.length ||
        projectConfig(directory) ||
        hasWorkspaceSources(directory) ||
        hasConventionalSources(directory, flags) ||
        configlessSources(directory) ||
        coveringConfig(directory)
      ) {
        const workspaceFlags = workspaceArguments(workspaces);
        return runChecker([
          'sec',
          '-p',
          directoryArgument(relative(directory)),
          ...workspaceFlags,
          ...flags,
          ...onlineFlags,
        ]);
      }
      const fileSecurity = runFileSecurity({ directory, flags, relative, online, workspaces });
      if (fileSecurity) return fileSecurity;
      console.error(
        `Note: no tsconfig.json or jsconfig.json in ${directory}${missingSourcesDetail(directory)}; skipped the security checker.`,
      );
      return Promise.resolve(undefined);
    },
  },
  {
    ...checkerDetails('a11y'),
    ruleIds: () => rulesByPillar.accessibility.knownRules,
    findingRoot: () => process.cwd(),
    run: (options: PillarRunOptions) => runAccessibilityChecker(options),
  },
];

function namesIn(list: string, flag: string): Set<string> {
  const names = new Set<string>();
  for (const selector of list
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean)) {
    const checker = pillars.find(({ name, jsonKey }) => selector === name || selector === jsonKey);
    if (!checker) {
      const quotedSelector = JSON.stringify(selector).replaceAll(/[\u0085\u2028\u2029]/g, ' ');
      throw new Error(`Unknown ${flag} name ${quotedSelector}; use ${pillarNames.join(', ')}.`);
    }
    names.add(checker.name);
  }
  return names;
}

// Resolves --only and --skip to the registered pillars to run, in report order.
function selectPillars({ only, skip }: { only?: string; skip?: string }): PillarDefinition[] {
  if (only !== undefined && skip !== undefined) throw new Error('Choose either --only or --skip.');
  if (only !== undefined) {
    const chosen = namesIn(only, '--only');
    if (!chosen.size) throw new Error('--only needs at least one name.');
    return pillars.filter(({ name }) => chosen.has(name));
  }
  const skipped = skip === undefined ? new Set<string>() : namesIn(skip, '--skip');
  const selected = pillars.filter(({ name }) => !skipped.has(name));
  if (!selected.length) throw new Error('--skip leaves nothing to check.');
  return selected;
}

export { registeredRuleIds } from './pillar-rules.js';

// perf, rel and sec read the same project, so when two or more are selected one child type-checks it
// once and prints every report as { performance: { code, stdout }, reliability: ..., security: ... }.
// Resolves to one run per selected pillar.
async function runPillars(
  selected: readonly PillarDefinition[],
  options: (pillar: PillarDefinition) => PillarRunOptions,
): Promise<(ChildRun | undefined)[]> {
  const runs = await withSharedInputFingerprint(() => {
    const sources = selected.filter((pillar) => sourcePillarNames.has(pillar.name));
    // A standalone checker performs its own probe. For a shared run, decide once, even on
    // backend-only projects where the probe must visit the entire source tree.
    const shared =
      sources.length < 2
        ? sources
        : sources.filter((pillar) => {
            if (pillar.name !== 'a11y') return true;
            const { directory, workspaces } = options(pillar);
            return hasFrontendSourcesInWorkspaces(directory, workspaces);
          });
    // One shared child builds the programs of every source checker in it; any other source checker builds its own.
    const programBuilders =
      shared.length >= 2 ? 1 + sources.filter((pillar) => !shared.includes(pillar)).length : sources.length;
    return withChildBudget(programBuilders, () => {
      const sharedRun = shared.length >= 2 && runSharedSourceCheck(shared, options);
      return Promise.all(
        selected.map((pillar) => {
          if (sharedRun && shared.includes(pillar)) return sharedRun;
          if (pillar.name === 'a11y' && !shared.includes(pillar))
            return runAccessibilityChecker(options(pillar), false);
          return pillar.run(options(pillar));
        }),
      );
    });
  });
  return runs.map((run, index) => (run && 'reports' in run ? run.reports[selected[index].jsonKey] : run));
}

// Without a source config only the parts that need none still run: security's file checks, reliability's API
// contract checks and accessibility's markup files.
async function runWithoutSourceConfig(
  shared: readonly PillarDefinition[],
  options: (pillar: PillarDefinition) => PillarRunOptions,
  directory: string,
): Promise<SharedRun> {
  const security = shared.find(({ name }) => name === 'sec');
  const fileSecurity = security && runFileSecurity(options(security));
  const markupPerformance = shared.some(({ name }) => name === 'perf') && mayHavePerfMarkup(directory);
  const needsConfig = shared
    .filter(({ name }) => name !== 'a11y' && !(name === 'perf' && markupPerformance))
    .map(({ name }) => name);
  const skipped = fileSecurity ? 'the source checks' : `the ${titleList(needsConfig)} checkers`;
  if (needsConfig.length)
    console.error(
      `Note: no tsconfig.json or jsconfig.json in ${directory}${missingSourcesDetail(directory)}; skipped ${skipped}.`,
    );
  const runs = await Promise.all(
    shared.map((pillar) => {
      if (pillar.name === 'sec') return fileSecurity;
      if (pillar.name === 'rel') return runContractChecks(options(pillar));
      if (pillar.name === 'a11y') return runAccessibilityChecker(options(pillar), true);
      if (pillar.name === 'perf' && markupPerformance) return runSourceChecker('perf', options(pillar));
      return undefined;
    }),
  );
  return { reports: Object.fromEntries(shared.map((pillar, index) => [pillar.jsonKey, runs[index]])) };
}

async function runSharedSourceCheck(
  shared: readonly PillarDefinition[],
  options: (pillar: PillarDefinition) => PillarRunOptions,
): Promise<SharedRun> {
  // The child that runs the shared pass is a perf-engine command; security's own command does not take --with.
  const primary = shared.find(({ name }) => name !== 'sec') ?? shared[0];
  const others = shared.filter((pillar) => pillar !== primary);
  const primaryOptions = options(primary);
  const { directory, flags, relative, workspaces } = primaryOptions;
  if (
    !workspaces.length &&
    !projectConfig(directory) &&
    !hasWorkspaceSources(directory) &&
    !hasConventionalSources(directory, flags) &&
    !configlessSources(directory) &&
    !coveringConfig(directory)
  ) {
    return runWithoutSourceConfig(shared, options, directory);
  }
  const workspaceFlags = workspaceArguments(workspaces);
  // Each pillar's options carry only its own --ignore ids, so the shared child receives all of them.
  const sharedFlags = [...flags];
  for (const other of others) {
    const otherFlags = options(other).flags;
    for (let index = 0; index < otherFlags.length; index++) {
      if (otherFlags[index] === '--ignore') sharedFlags.push('--ignore', otherFlags[++index]);
      else if (otherFlags[index].startsWith('--ignore=')) sharedFlags.push(otherFlags[index]);
    }
  }
  const security = shared.find(({ name }) => name === 'sec');
  const reliability = shared.find(({ name }) => name === 'rel');
  const contractOptions = reliability && options(reliability);
  const keys = shared.map(({ jsonKey }) => jsonKey);
  const [{ run, envelope }, contracts] = await Promise.all([
    runSharedChecker(
      [
        primary.name,
        '-p',
        directoryArgument(relative(directory)),
        ...workspaceFlags,
        '--with',
        others.map(({ name }) => name).join(','),
        ...sharedFlags,
        ...(security && options(security).online ? ['--online'] : []),
      ],
      keys,
    ),
    contractOptions && runContractChecks(contractOptions),
  ]);
  if (!envelope) {
    const failed: ChildRun = { code: invalidInputCode, stdout: '', stderr: run.stderr };
    return {
      reports: Object.fromEntries(
        shared.map((pillar, index) => {
          const base: ChildRun = index ? { ...failed, stderr: '' } : failed;
          return [
            pillar.jsonKey,
            pillar.name === 'rel' ? mergeContractReport(base, contracts, contractOptions?.contractFlags) : base,
          ];
        }),
      ),
    };
  }
  // The child's warnings and combined fix signal belong to the run once.
  const reports = shared.map((pillar, index): ChildRun | undefined => {
    const report = envelope[pillar.jsonKey];
    if (!report) return undefined;
    const own: ChildRun = {
      code: report.code,
      stdout: report.stdout,
      stderr: index ? '' : run.stderr,
      ...(!index && run.hasAutomaticFixes && { hasAutomaticFixes: true }),
      ...(report.findingCount !== undefined && { findingCount: report.findingCount }),
    };
    return pillar.name === 'rel' ? mergeContractReport(own, contracts, contractOptions?.contractFlags) : own;
  });
  return { reports: Object.fromEntries(keys.map((key, index) => [key, reports[index]])) };
}

export { pillars, selectPillars, runPillars, runChecker, spawnChecker };
