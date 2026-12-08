// The checkers `loadwise check` can run, in report order. Each runs as a child process of the loadwise CLI, so it keeps
// its own process-wide state and output. A new checker registers by adding one entry here.
import { spawn } from 'node:child_process';
import { cliEntryPath } from '../package-root.js';
import { allowedHeapMegabytes, childHeapFlags, isHeapExhaustion } from '../system/heap-limit.js';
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
import { automaticFixSignal, collectFixSignals, findingCountSignal, isFindingCount } from './automatic-fix-signal.js';
import { collectRulePackFingerprint, readRulePackFingerprint } from './rule-pack-fingerprint.js';
import { isOutsideSourceSignal, sourceWatchSpawn, type SourceWatch } from '../analysis/scan-cache-sources.js';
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

function isSharedEnvelope(value: unknown, keys: readonly PillarName[]): value is SharedEnvelope {
  return isRecord(value) && keys.every((key) => isChildRun(value[key]));
}

// "performance and security", or "performance, reliability and security".
function titleList(names: readonly string[]): string {
  const titles = names.map((name) => pillars.find((pillar) => pillar.name === name)?.title.toLowerCase() ?? name);
  return titles.length < 2 ? titles.join('') : `${titles.slice(0, -1).join(', ')} and ${titles[titles.length - 1]}`;
}

const invalidInputCode = 2;

// An unchanged project replays the stored report; see scan-cache.cjs for what invalidates it.
function runChecker(args: readonly string[], cwd = process.cwd()): Promise<ChildRun> {
  return cachedRun(args, cwd, (receiveFingerprint, sourceWatch) =>
    spawnChecker(args, cwd, receiveFingerprint, sourceWatch),
  );
}

// Names the checker a child ran, for messages about it.
function checkerLabel(args: readonly string[]): string {
  const withIndex = args.indexOf('--with');
  if (withIndex >= 0) return `${titleList([args[0], ...(args[withIndex + 1] ?? '').split(',')])} checkers`;
  const pillar = pillars.find(({ name }) => name === args[0]);
  return `${pillar ? pillar.title.toLowerCase() : args[0]} checker`;
}

function heapExhaustionMessage(args: readonly string[], heapFlags: readonly string[]): string {
  return (
    `The ${checkerLabel(args)} ran out of memory (allowed ${allowedHeapMegabytes(heapFlags)} MB). ` +
    'Raise the limit with NODE_OPTIONS=--max-old-space-size=<megabytes> and run again.\n'
  );
}

function spawnChecker(
  args: readonly string[],
  cwd: string,
  receiveFingerprint?: (fingerprint: string) => void,
  sourceWatch?: SourceWatch,
): Promise<ChildRun> {
  return new Promise<ChildRun>((resolve) => {
    // The parent owns the review and its scope, including when several checkers run in child
    // processes.
    const heapFlags = childHeapFlags();
    const collect = pillarNames.includes(args[0]) && !args.includes('--json');
    const watching = sourceWatch && sourceWatchSpawn(sourceWatch);
    const child = spawn(process.execPath, [...heapFlags, ...(watching?.execArgv ?? []), cliEntryPath, ...args], {
      cwd,
      windowsHide: true,
      stdio: ['pipe', 'pipe', 'pipe', collect || receiveFingerprint || watching ? 'ipc' : 'ignore'],
      env: {
        ...process.env,
        ...watching?.env,
        LOADWISE_AGENT: '0',
        NO_COLOR: '1',
        FORCE_COLOR: '0',
        [collectFixSignals]: collect ? '1' : '0',
        [collectRulePackFingerprint]: receiveFingerprint ? '1' : '0',
      },
    });
    const maxOutputBytes = 64 * 1024 * 1024;
    let stdout = '';
    let stderr = '';
    let overflowed = false;
    let hasAutomaticFixes = false;
    let findingCount: number | undefined;
    child.on('message', (message) => {
      if (message === automaticFixSignal) hasAutomaticFixes = true;
      if (isRecord(message) && message.kind === findingCountSignal && isFindingCount(message.count))
        findingCount = message.count;
      const fingerprint = readRulePackFingerprint(message);
      if (fingerprint !== undefined) receiveFingerprint?.(fingerprint);
      if (isOutsideSourceSignal(message)) sourceWatch?.onOutsideSource();
    });
    child.stdout?.setEncoding('utf8').on('data', (text: string) => {
      if (stdout.length + text.length > maxOutputBytes) {
        overflowed = true;
        child.kill('SIGKILL');
        return;
      }
      stdout += text;
    });
    child.stderr?.setEncoding('utf8').on('data', (text: string) => {
      if (stderr.length + text.length <= maxOutputBytes) stderr += text;
    });
    child.on('error', (error: Error) =>
      resolve({ code: invalidInputCode, stdout, stderr: stderr + error.message + '\n' }),
    );
    child.on('close', (code, signal) => {
      if (overflowed) {
        resolve({ code: invalidInputCode, stdout: '', stderr: 'Checker output exceeded buffer limit.\n' });
        return;
      }
      if (isHeapExhaustion({ code, signal, stderr })) {
        resolve({ code: invalidInputCode, stdout: '', stderr: heapExhaustionMessage(args, heapFlags) });
        return;
      }
      resolve({
        code: code ?? invalidInputCode,
        stdout,
        stderr,
        ...(hasAutomaticFixes && { hasAutomaticFixes: true }),
        ...(findingCount !== undefined && { findingCount }),
      });
    });
  });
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
    stdout: JSON.stringify({
      ...sourceReport,
      findings: [...sourceReport.findings, ...contractReport.findings],
      ...(contractReport.incomplete === true && { incomplete: true }),
    }),
    stderr,
  };
}

function hasConventionalSources(directory: string, flags: readonly string[]): boolean {
  return (
    !flags.includes('--loadwise-config') && !flags.includes('--policy') && conventionalProjects(directory).length > 0
  );
}

// `command` is perf, rel or a11y, which run the same source check.
function runSourceChecker(
  command: 'perf' | 'rel' | 'a11y',
  { directory, flags, workspaces, relative }: PillarRunOptions,
): Promise<ChildRun | undefined> {
  const workspaceFlags = workspaces.flatMap((selector: string) => ['--workspace', selector]);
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
    return runChecker([command, '-p', relative(directory), ...workspaceFlags, ...flags]);
  }
  console.error(
    `Note: no tsconfig.json or jsconfig.json in ${directory}${missingSourcesDetail(directory)}; skipped the ${titleList([command])} checker.`,
  );
  return Promise.resolve(undefined);
}

const noFrontendNote = (directory: string): string =>
  `Note: no frontend sources (JSX, HTML, Vue, Svelte or Angular templates) in ${directory}; skipped the accessibility checker.`;

// A project of plain markup has no tsconfig.json; the checker then reads its markup files alone.
function runAccessibilityChecker(options: PillarRunOptions): Promise<ChildRun | undefined> {
  if (!hasFrontendSourcesInWorkspaces(options.directory, options.workspaces)) {
    return Promise.resolve({
      code: 0,
      stdout: '',
      stderr: noFrontendNote(options.directory) + '\n',
      notApplicable: 'no-frontend-sources',
    });
  }
  const { directory, flags, workspaces, relative } = options;
  const workspaceFlags = workspaces.flatMap((selector: string) => ['--workspace', selector]);
  return runChecker(['a11y', '-p', relative(directory), ...workspaceFlags, ...flags]);
}

function runSecurityDependencies({ directory, flags, relative }: PillarRunOptions): Promise<ChildRun> {
  // Lockfile findings cover the pinned versions, regardless of which source lines changed.
  const dependencyFlags: string[] = [];
  for (let index = 0; index < flags.length; index++) {
    if (flags[index] === '--staged') continue;
    if (flags[index] === '--changed-since') index++;
    else dependencyFlags.push(flags[index]);
  }
  return runChecker(['sec', 'deps', '--online', relative(directory), ...dependencyFlags]);
}

function runFileSecurity(options: PillarRunOptions): Promise<ChildRun | undefined> | undefined {
  const { directory, relative, flags, online, workspaces } = options;
  if (hasInfrastructureFiles(directory)) {
    const workspaceFlags = workspaces.flatMap((selector: string) => ['--workspace', selector]);
    return runChecker(['sec', '-p', relative(directory), ...workspaceFlags, ...flags, ...(online ? ['--online'] : [])]);
  }
  if (online) return runSecurityDependencies(options);
}

// findingRoot is the folder the checker's finding paths are relative to. Each run receives {
// directory, flags, relative } and resolves to the child's { code, stdout, stderr }, or to
// undefined when the pillar does not apply to the directory.
const pillars: PillarDefinition[] = [
  {
    name: 'perf',
    title: 'Performance',
    jsonKey: 'performance',
    ruleIds: () => rulesByPillar.performance.knownRules,
    findingRoot: () => process.cwd(),
    run: (options: PillarRunOptions) => runSourceChecker('perf', options),
  },
  {
    name: 'rel',
    title: 'Reliability',
    jsonKey: 'reliability',
    ruleIds: () => rulesByPillar.reliability.knownRules,
    findingRoot: () => process.cwd(),
    async run(options: PillarRunOptions) {
      const source = await runSourceChecker('rel', options);
      return mergeContractReport(source, await runContractChecks(options), options.contractFlags);
    },
  },
  {
    name: 'maint',
    title: 'Maintainability',
    jsonKey: 'maintainability',
    ruleIds: () => rulesByPillar.maintainability.knownRules,
    findingRoot: (directory: string) => directory,
    run: ({ directory, flags, workspaces, relative }) =>
      runChecker([
        'maint',
        relative(directory),
        ...workspaces.flatMap((selector: string) => ['--workspace', selector]),
        ...flags,
      ]),
  },
  {
    name: 'sec',
    title: 'Security',
    jsonKey: 'security',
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
        const workspaceFlags = workspaces.flatMap((selector: string) => ['--workspace', selector]);
        return runChecker(['sec', '-p', relative(directory), ...workspaceFlags, ...flags, ...onlineFlags]);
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
    name: 'a11y',
    title: 'Accessibility',
    jsonKey: 'accessibility',
    ruleIds: () => rulesByPillar.accessibility.knownRules,
    findingRoot: () => process.cwd(),
    run: (options: PillarRunOptions) => runAccessibilityChecker(options),
  },
];

const pillarNames: readonly string[] = pillars.map(({ name }) => name);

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

// Every rule id of every registered pillar, which is what the config file and --ignore may name.
function registeredRuleIds() {
  return new Set(pillars.flatMap((pillar) => [...pillar.ruleIds()]));
}

// perf, rel and sec read the same project, so when two or more are selected one child type-checks it
// once and prints every report as { performance: { code, stdout }, reliability: ..., security: ... }.
// Resolves to one run per selected pillar.
async function runPillars(
  selected: readonly PillarDefinition[],
  options: (pillar: PillarDefinition) => PillarRunOptions,
): Promise<(ChildRun | undefined)[]> {
  const shared = selected.filter(
    (pillar) =>
      sourcePillarNames.has(pillar.name) &&
      (pillar.name !== 'a11y' || hasFrontendSourcesInWorkspaces(options(pillar).directory, options(pillar).workspaces)),
  );
  const runs = await withSharedInputFingerprint(() => {
    if (shared.length < 2) return Promise.all(selected.map((pillar) => pillar.run(options(pillar))));
    const sharedRun = runSharedSourceCheck(shared, options);
    return Promise.all(selected.map((pillar) => (shared.includes(pillar) ? sharedRun : pillar.run(options(pillar)))));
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
      if (pillar.name === 'a11y') return runAccessibilityChecker(options(pillar));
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
  const workspaceFlags = workspaces.flatMap((selector: string) => ['--workspace', selector]);
  // Each pillar's options carry only its own --ignore ids, so the shared child receives all of them.
  const sharedFlags = [...flags];
  for (const other of others) {
    const otherFlags = options(other).flags;
    for (let index = 0; index < otherFlags.length; index++) {
      if (otherFlags[index] === '--ignore') sharedFlags.push('--ignore', otherFlags[++index]);
    }
  }
  const security = shared.find(({ name }) => name === 'sec');
  const reliability = shared.find(({ name }) => name === 'rel');
  const contractOptions = reliability && options(reliability);
  const [run, contracts] = await Promise.all([
    runChecker([
      primary.name,
      '-p',
      relative(directory),
      ...workspaceFlags,
      '--with',
      others.map(({ name }) => name).join(','),
      ...sharedFlags,
      ...(security && options(security).online ? ['--online'] : []),
    ]),
    contractOptions && runContractChecks(contractOptions),
  ]);
  const keys = shared.map(({ jsonKey }) => jsonKey);
  const failed: ChildRun = { code: run.code === 0 ? invalidInputCode : run.code, stdout: '', stderr: run.stderr };
  let envelope: SharedEnvelope;
  try {
    const parsed: unknown = JSON.parse(run.stdout);
    if (!isSharedEnvelope(parsed, keys)) throw new Error('Malformed shared envelope.');
    envelope = parsed;
  } catch {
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

export { pillars, registeredRuleIds, selectPillars, runPillars, runChecker, spawnChecker };
