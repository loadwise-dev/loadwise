// One workspace folder's scans. Performance, reliability, accessibility and security's source checks come
// from the incremental `perf -p <config> --watch --json` process when the folder has one config to follow;
// maintainability, security's project files, templates and the polyglot rules rerun after each change, debounced.
// The folder's inputs are chosen the way `loadwise check` chooses them. Rapid changes coalesce into
// one scan of the newest state, and a change during a scan aborts the stale child.
import fs from 'node:fs/promises';
import path from 'node:path';
import { once } from 'node:events';
import { startPerfWatch } from './perf-watch.js';
import { readFindings } from './checker-run.js';
import {
  isProbeFile,
  probeWorkspaceFiles,
  recordInputFile,
  sourceSuffixes,
  type FolderInputs,
} from './workspace-files.js';
import { isMarkupFile, isPerfMarkupFile } from '../shared/frontend-detect.js';
import { listenForEditorRefresh } from '../shared/agent/editor-signal.js';
import { hasInfrastructureFiles, isNamedConfigFile, yamlFile } from '../security/files/index.js';
import { createProjectCheckerReader } from './project-policy.js';
import { createPolyglotSelectionReader } from './polyglot-selection.js';
import { configlessSources, hasWorkspaceSources, implementationSource } from '../shared/workspaces.js';
import { coveringConfig } from '../shared/covering-config.js';
import { conventionalProjects } from '../shared/conventional-projects.js';
import { pillarOfRule } from '../shared/rule-registry.js';
import type { PerfWatchHandle } from './perf-watch.js';
import { errorMessage } from '../shared/system/error-code.js';
import { childEnvironment } from '../shared/system/child-environment.js';
import {
  editorScanVariable,
  editorSharedMarkupVariable,
  editorWatchSecurityVariable,
} from '../shared/system/environment.js';
import type { Finding } from '../shared/types.js';

/** The `loadwise` settings of one workspace folder. */
export interface LoadwiseSettings {
  enabled: boolean;
  /** TypeScript or JavaScript project config, relative to the folder. */
  project: string;
  /** Absolute path of another bin/loadwise.js. */
  cli: string;
  severity: string;
  codeLens: boolean;
  inlineRecommendations?: boolean;
  tabAutofix?: boolean;
  useProjectCheckers: boolean;
}

/** The last findings of one checker run. */
export interface CheckerReport {
  source: string;
  findings: Finding[];
}

interface ScanSessionOptions {
  root: string;
  name: string;
  defaultCli: string;
  settings(): LoadwiseSettings;
  log(text: string): void;
  logError(text: string): void;
  /** A scan or one of its checkers failed, after the reason was logged. `coverageGap` is set when the checker finished but skipped input. */
  onFailure?(coverageGap?: string): void;
  onPolicyFiles?(files: readonly string[]): void;
  /** The reports changed: republish the folder's diagnostics. */
  onReports(): void;
  /** A scan started or finished. */
  onStatus(): void;
}

export interface ScanSession {
  schedule(options?: {
    restart?: boolean;
    filesAddedOrRemoved?: boolean;
    /** Set when every added or removed file was created: the files that were. */
    createdFiles?: readonly string[];
    yamlChanged?: boolean;
    savedSource?: string;
    sourceEditsOnly?: boolean;
  }): void;
  scanNow(ready?: () => boolean): Promise<boolean>;
  reports(): Iterable<CheckerReport>;
  isScanning(): boolean;
  /** The process id of the running incremental watcher, if any. */
  watcherPid(): number | undefined;
  dispose(): void;
}

/** What the server lists for one checker run on a folder. */
interface ScanTask {
  id: string;
  source: string;
  args: string[] | null;
  /** Starts the incremental watcher on this project instead of running `args` once. */
  watchProject?: string;
  /** The watcher also reports security's source findings, so this run checks only the project files. */
  watchSecurity?: boolean;
  /** Keeps only the findings in markup files, because the watcher shows the rest. */
  markupOnly?: boolean;
  sharedMarkup?: boolean;
}

type ProbeResult = { files: FolderInputs } | { error: unknown };

interface WorkspaceProbe {
  includeKotlin: boolean;
  controller: AbortController;
  result?: ProbeResult;
  created: Set<string>;
}

/** The `-p` input of the source checkers, and whether the incremental watcher can follow it. */
interface SourceTarget {
  project: string;
  watchable: boolean;
}

/** The incremental watcher of one folder; `pending` is set until its first report. */
interface ActivePerfWatch {
  key: string;
  pending: boolean;
  handle?: PerfWatchHandle;
}

/** What `loadwise check` scans in a folder without a config of its own. */
interface ConfiglessInputs {
  /** Workspace packages, plain JavaScript beside a package.json, or an ancestor config: `-p .` finds them. */
  hasSources: boolean;
  /** Dockerfiles, workflows and other files the security checker reads without a config. */
  hasInfrastructure: boolean;
}

const debounceMs = 650;
const maxOutstandingWorkspaceProbes = 2;
const perf = 'loadwise perf';
const accessibility = perf + '-accessibility';
const performanceMarkup = perf + '-markup';
const maint = 'loadwise maint';
const sec = 'loadwise sec';
const securityWatch = sec + '-watch';
// The server's own scans must not ask the running editors to refresh again.
const scanEnv = childEnvironment({ [editorScanVariable]: '1' });

function exists(file: string): Promise<boolean> {
  return fs.access(file).then(
    () => true,
    () => false,
  );
}

async function firstExisting(root: string, names: readonly string[]): Promise<string | undefined> {
  for (const name of names) if (await exists(path.join(root, name))) return name;
}

// A project setting is used only when it stays inside the folder and cannot be read as a flag.
function explicitProject(root: string, setting: string): string {
  const trimmed = setting.trim();
  if (!trimmed || trimmed.startsWith('-')) return '';
  const relative = path.relative(root, path.resolve(root, trimmed));
  if (!relative || relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) return '';
  return relative;
}

// Like `loadwise check`: a tsconfig.json beside a jsconfig.json is passed as the folder, so the
// JavaScript only the jsconfig covers is scanned too. The watcher follows one config, so that
// folder gets full scans instead.
async function configTarget(root: string, setting: string): Promise<SourceTarget | undefined> {
  const explicit = explicitProject(root, setting);
  if (explicit) return { project: explicit, watchable: true };
  const own = await firstExisting(root, ['tsconfig.json', 'jsconfig.json']);
  if (own === 'tsconfig.json' && (await exists(path.join(root, 'jsconfig.json')))) {
    return { project: '.', watchable: false };
  }
  return own ? { project: own, watchable: true } : undefined;
}

// These walk the tree synchronously, so only probe when the configless targets can change.
function probeConfiglessInputs(root: string): ConfiglessInputs {
  const hasSources = Boolean(
    hasWorkspaceSources(root) || conventionalProjects(root).length || configlessSources(root) || coveringConfig(root),
  );
  return { hasSources, hasInfrastructure: !hasSources && hasInfrastructureFiles(root) };
}

// Config changes restart the session. Other additions can introduce a first source or
// infrastructure file, but cannot remove a source target that already covers both.
function needsConfiglessProbe(inputs: ConfiglessInputs | undefined, created: readonly string[]): boolean {
  if (!inputs || inputs.hasSources) return false;
  return created.some(
    (file) =>
      implementationSource.test(file) ||
      (!inputs.hasInfrastructure && (isNamedConfigFile(file) || isMarkupFile(file) || yamlFile.test(file))),
  );
}

function accessibilityArgs(project: string | undefined, inputs: FolderInputs): string[] | null {
  if (project) return ['a11y', '-p', project];
  // Without a config the checker reads the markup files alone.
  return inputs.hasMarkup ? ['a11y', '-p', '.'] : null;
}

interface ScanTaskOptions {
  target: SourceTarget | undefined;
  watching: boolean;
  watchSecurity: boolean;
  inputs: FolderInputs;
  configless: ConfiglessInputs | undefined;
  selected: readonly string[] | undefined;
}

function scanTasks({ target, watching, watchSecurity, inputs, configless, selected }: ScanTaskOptions): ScanTask[] {
  const project = target?.project;
  const sourceArgs = (command: string) => (project ? [command, '-p', project] : null);
  const hasMaintainabilityInput = Boolean(project) || inputs.hasSource;
  const securityArgs = project ? sourceArgs('sec') : configless?.hasInfrastructure ? ['sec', '-p', '.'] : null;
  const sharedMarkup =
    inputs.hasPerformanceMarkup && (!selected || (selected.includes('perf') && selected.includes('a11y')));
  const performanceArgs = project
    ? sourceArgs('perf')
    : inputs.hasPerformanceMarkup && !sharedMarkup
      ? ['perf', '-p', '.']
      : null;
  return [
    {
      id: perf,
      source: perf,
      args: performanceArgs,
      watchProject: watching ? project : undefined,
      watchSecurity,
      sharedMarkup,
    },
    // The watcher reports reliability and accessibility with performance, under the perf label whose fix commands still apply them.
    { id: perf + '-reliability', source: perf, args: watching ? null : sourceArgs('rel') },
    // The watcher reads only the TypeScript program, so templates still need a scan of their own.
    watching
      ? {
          id: accessibility,
          source: perf,
          args: inputs.hasMarkup ? sourceArgs('a11y') : null,
          markupOnly: true,
          sharedMarkup,
        }
      : { id: accessibility, source: perf, args: accessibilityArgs(project, inputs), sharedMarkup },
    { id: maint, source: maint, args: hasMaintainabilityInput ? ['maint', '.'] : null },
    { id: sec, source: sec, args: securityArgs, watchSecurity },
    { id: perf + '-polyglot', source: perf, args: inputs.hasPerformancePolyglot ? ['perf', 'polyglot', '.'] : null },
    // Refresh polyglot security before reliability starts its additional Kotlin work.
    { id: sec + '-polyglot', source: sec, args: inputs.hasSecurityPolyglot ? ['sec', 'polyglot', '.'] : null },
    {
      id: perf + '-polyglot-reliability',
      source: perf,
      args: inputs.hasReliabilityPolyglot ? ['rel', 'polyglot', '.'] : null,
    },
  ];
}

function createScanSession(options: ScanSessionOptions): ScanSession {
  const { root, name } = options;
  const readProjectCheckers = createProjectCheckerReader(root);
  const disposed = new AbortController();
  const reports = new Map<string, CheckerReport>();
  const completedPolyglot = new Map<string, string>();
  const readPolyglotSelection = createPolyglotSelectionReader(root);
  let polyglotSelection: string | undefined;
  let revision = 0;
  let scannedRevision = -1;
  let running: Promise<boolean> | undefined;
  let timer: NodeJS.Timeout | undefined;
  let activeScan: AbortController | undefined;
  let policyObserver: AbortController | undefined;
  let scanning = false;
  let restartRequested = false;
  // Edits to existing scripts cannot change what security reads beside the watcher (project files), so
  // its slow rescan waits for a change that can. Set until a security run reports.
  let securityFilesStale = true;
  let perfWatch: ActivePerfWatch | undefined;
  // Set when the watcher dies; full rescans take over until a config change restarts it.
  let watchUnavailable = false;
  let inputs: WorkspaceProbe | undefined;
  const probeEvents = new EventTarget();
  let outstandingProbes = 0;
  const savedKinds = new Set<string>();
  let configless: ConfiglessInputs | undefined;
  // Scans finished in a terminal ask the editor to refresh through the shared signal folder.
  const refreshListener = listenForEditorRefresh(root, () => schedule({ filesAddedOrRemoved: true }));

  function log(id: string, text: string): void {
    options.log(name + ' / ' + id + ' — ' + text);
  }
  function logError(id: string, text: string): void {
    options.logError(name + ' / ' + id + ' — ' + text);
  }
  function logFailure(id: string, text: string, coverageGap?: string): void {
    logError(id, text);
    options.onFailure?.(coverageGap);
  }
  function show(id: string, source: string, findings: Finding[], sharedMarkup = false): void {
    if (id === accessibility) {
      // Older project CLIs always append performance findings to the accessibility report.
      // Publish both owners atomically and discard any unrequested template findings.
      const groups = Map.groupBy(findings, ({ ruleId, pillar, file }) => {
        const owner = pillarOfRule(ruleId) ?? pillar;
        if (owner) return owner === 'performance';
        // Across CLI versions, unstamped accessibility rules use the a11y- namespace.
        return !ruleId.startsWith('a11y-') && typeof file === 'string' && isPerfMarkupFile(path.resolve(root, file));
      });
      findings = groups.get(false) ?? [];
      const markup = groups.get(true);
      if (sharedMarkup && markup) {
        reports.set(performanceMarkup, { source: perf, findings: markup });
        log(performanceMarkup, markup.length + ' finding(s)');
      } else reports.delete(performanceMarkup);
    }
    reports.set(id, { source, findings });
    log(id, findings.length + ' finding(s)');
    options.onReports();
    options.onStatus();
  }
  function clear(id: string): void {
    completedPolyglot.delete(id);
    if (id === accessibility) reports.delete(performanceMarkup);
    if (reports.delete(id)) options.onReports();
  }
  function stopWatch(): void {
    perfWatch?.handle?.stop();
    perfWatch = undefined;
  }
  function ensureWatch(script: string, project: string, security: boolean, restart: boolean): void {
    const key = script + '\0' + project + '\0' + security;
    if (perfWatch?.key === key && !restart) return;
    stopWatch();
    const current: ActivePerfWatch = { key, pending: true };
    current.handle = startPerfWatch({
      script,
      project,
      cwd: root,
      env: scanEnv,
      security,
      onFindings(findings: Finding[], securityFindings: Finding[] | undefined) {
        if (perfWatch !== current) return;
        current.pending = false;
        show(perf, perf, findings);
        // An older CLI leaves security out of the watcher, and its `sec` run still reports the sources.
        if (securityFindings) show(securityWatch, sec, securityFindings);
        else clear(securityWatch);
      },
      onError(error: Error, reportUnavailable: boolean) {
        if (perfWatch !== current) return;
        // A warning on stderr is not a report: keep showing the scan until the first one arrives.
        if (reportUnavailable) {
          current.pending = false;
          clear(perf);
          clear(securityWatch);
        }
        (reportUnavailable ? logFailure : logError)(perf, error.message);
        options.onStatus();
      },
      onExit(error: Error) {
        if (perfWatch !== current) return;
        perfWatch = undefined;
        watchUnavailable = true;
        clear(perf);
        clear(securityWatch);
        logFailure(perf, error.message + ' Falling back to full rescans after each change.');
        schedule();
      },
    });
    perfWatch = current;
    log(perf, 'watching ' + project + ' incrementally (process ' + current.handle.pid + ')');
    options.onStatus();
  }
  async function sourceTarget(setting: string): Promise<SourceTarget | undefined> {
    const target = await configTarget(root, setting);
    if (target) return target;
    configless ??= probeConfiglessInputs(root);
    return configless.hasSources ? { project: '.', watchable: false } : undefined;
  }
  async function runTask(task: ScanTask, script: string, restart: boolean, scanSignal: AbortSignal) {
    if (!task.args) return clear(task.id);
    if (task.watchProject !== undefined)
      return ensureWatch(script, task.watchProject, Boolean(task.watchSecurity), restart);
    const polyglot = task.args[1] === 'polyglot';
    if (polyglot && completedPolyglot.get(task.id) === script) return;
    const env = {
      ...scanEnv,
      [editorSharedMarkupVariable]: task.sharedMarkup ? '1' : '0',
      ...(task.id === sec && task.watchSecurity && { [editorWatchSecurityVariable]: '1' }),
    };
    const { findings, coverageNote } = await readFindings(script, task.args, root, scanSignal, env);
    if (scanSignal.aborted || disposed.signal.aborted) return;
    if (coverageNote) logFailure(task.id, coverageNote, coverageNote);
    if (task.id === sec) securityFilesStale = coverageNote !== undefined || !task.watchSecurity;
    show(
      task.id,
      task.source,
      task.markupOnly ? findings.filter(({ file }) => file !== undefined && isMarkupFile(file)) : findings,
      task.sharedMarkup,
    );
    return polyglot && !coverageNote;
  }
  function clearScan(): void {
    stopWatch();
    completedPolyglot.clear();
    if (!reports.size) return;
    reports.clear();
    options.onReports();
  }
  function invalidateInputs(): void {
    inputs?.controller.abort();
    inputs = undefined;
  }
  // A created file can only add an input kind, so a finished probe takes it in without walking the
  // tree again. A deleted file may have been the last of its kind, which only a new probe can tell.
  function recordCreatedFiles(created: readonly string[]): boolean {
    const probe = inputs;
    if (!probe?.result || !('files' in probe.result)) return false;
    for (const filename of created) probe.created.add(filename);
    return true;
  }

  async function workspaceInputs(includeKotlin: boolean, scanSignal: AbortSignal): Promise<FolderInputs> {
    if (!inputs || (includeKotlin && !inputs.includeKotlin)) {
      invalidateInputs();
      // A replacement can finish around one stale OS read. Further replacements wait for capacity.
      while (outstandingProbes >= maxOutstandingWorkspaceProbes) {
        await once(probeEvents, 'settled', { signal: scanSignal });
      }
      scanSignal.throwIfAborted();
      const probe: WorkspaceProbe = { includeKotlin, controller: new AbortController(), created: new Set() };
      inputs = probe;
      outstandingProbes++;
      function settle(result: ProbeResult) {
        probe.result = result;
        outstandingProbes--;
        probeEvents.dispatchEvent(new Event('settled'));
      }
      void probeWorkspaceFiles(root, includeKotlin, probe.controller.signal).then(
        (files) => settle({ files }),
        (error: unknown) => settle({ error }),
      );
    }
    const probe = inputs;
    // An aborted scan drops its subscription without adding a reaction to a pending probe.
    while (!probe.result) await once(probeEvents, 'settled', { signal: scanSignal });
    if ('error' in probe.result) {
      if (inputs === probe) inputs = undefined;
      throw probe.result.error;
    }
    // Validate only the new paths, after debouncing, without blocking the editor's event handler.
    for (const filename of probe.created) {
      const visible = await isProbeFile(root, filename);
      scanSignal.throwIfAborted();
      if (visible)
        recordInputFile(probe.result.files, path.dirname(filename), path.basename(filename), probe.includeKotlin);
      probe.created.delete(filename);
    }
    return probe.result.files;
  }

  async function selectedCheckers(settings: LoadwiseSettings, scanSignal: AbortSignal): Promise<string[] | undefined> {
    if (!settings.useProjectCheckers) return undefined;
    try {
      return await readProjectCheckers(scanSignal, options.onPolicyFiles);
    } catch (error) {
      if (scanSignal.aborted || disposed.signal.aborted) return;
      clearScan();
      throw error;
    }
  }
  function securityResultStillFresh(task: ScanTask): boolean {
    return Boolean(
      task.id === sec && task.watchSecurity && !securityFilesStale && reports.has(sec) && reports.has(securityWatch),
    );
  }
  // Forgets completed polyglot runs when the selection changed since they were recorded.
  async function checkPolyglotSelection(scanSignal: AbortSignal) {
    const before = await readPolyglotSelection(scanSignal);
    if (scanSignal.aborted || disposed.signal.aborted) return before;
    if (!before || before.content !== polyglotSelection) {
      completedPolyglot.clear();
      polyglotSelection = undefined;
    }
    return before;
  }
  async function runScanTasks(
    tasks: readonly ScanTask[],
    script: string,
    selected: readonly string[] | undefined,
    restart: boolean,
    scanSignal: AbortSignal,
  ): Promise<void> {
    let checkedSelection = false;
    let scriptExists: boolean | undefined;
    let before: Awaited<ReturnType<typeof readPolyglotSelection>>;
    const refreshed: string[] = [];
    for (const task of tasks) {
      if (scanSignal.aborted || disposed.signal.aborted) return;
      if (task.args && selected && !selected.includes(task.args[0])) {
        clear(task.id);
        continue;
      }
      if (securityResultStillFresh(task)) continue;
      if (!checkedSelection && task.args?.[1] === 'polyglot') {
        checkedSelection = true;
        before = await checkPolyglotSelection(scanSignal);
        if (scanSignal.aborted || disposed.signal.aborted) return;
      }
      try {
        if (task.args) {
          if (!path.isAbsolute(script)) throw new Error('The loadwise.cli setting must be an absolute path.');
          scriptExists ??= await exists(script);
          if (scanSignal.aborted || disposed.signal.aborted) return;
          if (!scriptExists) throw new Error('The loadwise.cli setting names a file that does not exist: ' + script);
        }
        if (await runTask(task, script, restart, scanSignal)) refreshed.push(task.id);
      } catch (error) {
        if (scanSignal.aborted || disposed.signal.aborted) return;
        clear(task.id);
        logFailure(task.id, errorMessage(error));
      }
    }
    await rememberPolyglotRuns(before, refreshed, script, scanSignal);
  }
  async function rememberPolyglotRuns(
    before: Awaited<ReturnType<typeof readPolyglotSelection>>,
    refreshed: readonly string[],
    script: string,
    scanSignal: AbortSignal,
  ): Promise<void> {
    if (!before || !refreshed.length || scanSignal.aborted) return;
    const after = await readPolyglotSelection(scanSignal);
    if (scanSignal.aborted || disposed.signal.aborted) return;
    if (!after || after.content !== before.content || after.generation !== before.generation) {
      completedPolyglot.clear();
      polyglotSelection = undefined;
      return;
    }
    polyglotSelection = after.content;
    for (const id of refreshed) completedPolyglot.set(id, script);
  }
  async function scan(version: number, scanSignal: AbortSignal): Promise<void> {
    const restart = restartRequested;
    restartRequested = false;
    if (restart) watchUnavailable = false;
    const settings = options.settings();
    if (!settings.enabled) {
      options.onPolicyFiles?.([]);
      return clearScan();
    }
    if (!settings.useProjectCheckers && options.onPolicyFiles && (restart || !policyObserver)) {
      // Default scans keep their original checker selection and never wait for policy discovery.
      policyObserver?.abort();
      const observer = new AbortController();
      policyObserver = observer;
      void readProjectCheckers(observer.signal, options.onPolicyFiles).catch((error: unknown) => {
        if (observer.signal.aborted || observer !== policyObserver) return;
        policyObserver = undefined;
        logError('project policy', errorMessage(error));
      });
    }
    const selected = await selectedCheckers(settings, scanSignal);
    if (scanSignal.aborted || disposed.signal.aborted) return;
    const target = await sourceTarget(settings.project);
    if (scanSignal.aborted || disposed.signal.aborted) return;
    // The incremental watcher always runs all three source checks together.
    const watchCheckers = ['perf', 'rel', 'a11y'];
    const watching =
      Boolean(target?.watchable) &&
      !watchUnavailable &&
      (!selected || watchCheckers.every((checker) => selected.includes(checker)));
    if (!watching) stopWatch();
    // The watcher replaces security's source scan only when it runs beside a selected security checker.
    const watchSecurity = watching && (!selected || selected.includes('sec'));
    if (!watchSecurity) clear(securityWatch);
    const includeKotlin = !selected || selected.includes('rel');
    const files = await workspaceInputs(includeKotlin, scanSignal);
    if (scanSignal.aborted || disposed.signal.aborted || version !== revision) return;
    const tasks = scanTasks({ target, watching, watchSecurity, inputs: files, configless, selected });
    if (!tasks.some((task) => task.sharedMarkup)) clear(performanceMarkup);
    await runScanTasks(tasks, settings.cli || options.defaultCli, selected, restart, scanSignal);
  }
  async function runScan(): Promise<void> {
    const version = revision;
    if (disposed.signal.aborted || version === scannedRevision) return;
    scannedRevision = version;
    activeScan = new AbortController();
    scanning = true;
    options.onStatus();
    try {
      await scan(version, activeScan.signal);
    } catch (error) {
      if (disposed.signal.aborted || version !== revision) return;
      options.logError(name + ' — ' + errorMessage(error));
      options.onFailure?.();
    } finally {
      activeScan = undefined;
      scanning = false;
      options.onStatus();
    }
  }
  function start(ready?: () => boolean): Promise<boolean> {
    clearTimeout(timer);
    // After the cancelled scan winds down, a newer settings request may still be pending.
    const current = (running ?? Promise.resolve())
      .then(async () => {
        if (ready && !ready()) return false;
        await runScan();
        return true;
      })
      .finally(() => {
        if (running === current) running = undefined;
      });
    running = current;
    return current;
  }
  // A client without filesystem watching may send only a save when a new input kind appears.
  function firstSaveOfKind(filename: string | undefined): boolean {
    if (!filename) return false;
    const suffix = path.extname(filename).slice(1).toLowerCase();
    // A page.html save does not establish that performance markup such as index.html exists.
    let kind = 'infrastructure';
    if (sourceSuffixes.has(suffix)) kind = suffix;
    else if (isMarkupFile(filename)) kind = isPerfMarkupFile(filename) ? 'performance-markup' : 'markup';
    if (savedKinds.has(kind)) return false;
    savedKinds.add(kind);
    return true;
  }
  function schedule({
    restart = false,
    filesAddedOrRemoved = false,
    createdFiles,
    yamlChanged = false,
    savedSource = '',
    sourceEditsOnly = false,
  }: Parameters<ScanSession['schedule']>[0] = {}): void {
    if (disposed.signal.aborted) return;
    if (restart || filesAddedOrRemoved || !sourceEditsOnly) completedPolyglot.clear();
    restartRequested ||= restart;
    if (restart || filesAddedOrRemoved) savedKinds.clear();
    // Editing existing YAML can introduce or remove the folder's first Kubernetes workload.
    if (yamlChanged && !configless?.hasSources) configless = undefined;
    const newInputKind = firstSaveOfKind(savedSource);
    if (restart || filesAddedOrRemoved || !sourceEditsOnly || newInputKind) securityFilesStale = true;
    if (restart || filesAddedOrRemoved || newInputKind) {
      const recorded =
        !restart && filesAddedOrRemoved && createdFiles !== undefined && recordCreatedFiles(createdFiles);
      if (!recorded) invalidateInputs();
      if (!recorded || needsConfiglessProbe(configless, createdFiles)) configless = undefined;
    }
    revision++;
    clearTimeout(timer);
    activeScan?.abort();
    // A config change makes the running watcher stale too; the debounced follow-up starts a fresh
    // one.
    if (restart) stopWatch();
    if (restart) policyObserver?.abort();
    timer = setTimeout(start, debounceMs);
  }
  return {
    schedule,
    scanNow(ready) {
      schedule({ restart: true });
      return start(ready);
    },
    reports: () => reports.values(),
    isScanning: () => scanning || Boolean(perfWatch?.pending),
    watcherPid: () => perfWatch?.handle?.pid,
    dispose() {
      clearTimeout(timer);
      disposed.abort();
      activeScan?.abort();
      policyObserver?.abort();
      invalidateInputs();
      stopWatch();
      refreshListener.close();
    },
  };
}

export { createScanSession, explicitProject };
