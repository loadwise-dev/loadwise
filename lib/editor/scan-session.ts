// One workspace folder's scans. Performance, reliability, accessibility and security's source checks come
// from the incremental `perf -p <config> --watch --json` process when the folder has one config to follow;
// maintainability, security's project files, templates and the polyglot rules rerun after each change, debounced.
// The folder's inputs are chosen the way `loadwise check` chooses them. Rapid changes coalesce into
// one scan of the newest state, and a change during a scan aborts the stale child.
import fs from 'node:fs/promises';
import path from 'node:path';
import { execFile } from 'node:child_process';
import { once } from 'node:events';
import type { ExecFileOptionsWithStringEncoding } from 'node:child_process';
import { promisify } from 'node:util';
import { startPerfWatch } from './perf-watch.js';
import { markupSuffixes, probeWorkspaceFiles, sourceSuffixes, type FolderInputs } from './workspace-files.js';
import { isMarkupFile } from '../accessibility/markup-files.js';
import { listenForEditorRefresh } from '../shared/agent/editor-signal.js';
import { hasInfrastructureFiles } from '../security/files/index.js';
import { createProjectCheckerReader } from './project-policy.js';
import { createPolyglotSelectionReader } from './polyglot-selection.js';
import { configlessSources, coveringConfig, hasWorkspaceSources } from '../shared/workspaces.js';
import { conventionalProjects } from '../shared/conventional-projects.js';
import type { PerfWatchHandle } from './perf-watch.js';
import { isRecord } from '../shared/system/is-record.js';
import { errorMessage } from '../shared/system/error-code.js';
import { editorScanVariable, editorWatchSecurityVariable } from '../shared/system/environment.js';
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
interface CheckerReport {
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
}

type ProbeResult = { files: FolderInputs } | { error: unknown };

interface WorkspaceProbe {
  includeKotlin: boolean;
  controller: AbortController;
  result?: ProbeResult;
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

/** A failed child process: `execFile` rejects with an Error that also carries the exit code and output. */
interface ExecFailure {
  message: string;
  code: unknown;
  stdout: string | undefined;
  stderr: string | undefined;
}

const run = promisify(execFile);
const debounceMs = 650;
const maxOutstandingWorkspaceProbes = 2;
const maxReportBytes = 64 * 1024 * 1024;
const perf = 'loadwise perf';
const maint = 'loadwise maint';
const sec = 'loadwise sec';
const securityWatch = sec + '-watch';
// The server's own scans must not ask the running editors to refresh again.
const scanEnv = { ...process.env, [editorScanVariable]: '1' };

function execFailureOf(error: unknown): ExecFailure {
  if (!(error instanceof Error)) throw error;
  return {
    message: error.message,
    code: 'code' in error ? error.code : undefined,
    stdout: 'stdout' in error && typeof error.stdout === 'string' ? error.stdout : undefined,
    stderr: 'stderr' in error && typeof error.stderr === 'string' ? error.stderr : undefined,
  };
}

function exists(file: string): Promise<boolean> {
  return fs.access(file).then(
    () => true,
    () => false,
  );
}

async function firstExisting(root: string, names: readonly string[]): Promise<string | undefined> {
  for (const name of names) if (await exists(path.join(root, name))) return name;
}

function parseFindings(stdout: string): Finding[] {
  const report: { findings?: unknown } | null = JSON.parse(stdout);
  if (
    !Array.isArray(report?.findings) ||
    !report.findings.every(
      (item: unknown) => isRecord(item) && typeof item.ruleId === 'string' && typeof item.message === 'string',
    )
  )
    throw new Error('Checker returned an invalid findings report.');
  return report.findings;
}

async function readFindings(
  script: string,
  args: readonly string[],
  cwd: string,
  signal: AbortSignal,
  env: NodeJS.ProcessEnv,
): Promise<{ findings: Finding[]; coverageNote?: string }> {
  const options: ExecFileOptionsWithStringEncoding = {
    cwd,
    signal,
    windowsHide: true,
    maxBuffer: maxReportBytes,
    encoding: 'utf8',
    env,
  };
  let stdout: string;
  try {
    ({ stdout } = await run(process.execPath, [script, ...args, '--json'], options));
  } catch (error) {
    const failure = execFailureOf(error);
    if (failure.code === 2) {
      // Exit 2 can mean partial coverage or a failed invocation. Only a valid report is usable.
      try {
        return {
          findings: parseFindings(failure.stdout ?? ''),
          coverageNote: failure.stderr?.trim() || 'The checker reported incomplete coverage.',
        };
      } catch (parseError) {
        throw new Error(failure.stderr?.trim() || errorMessage(parseError), { cause: error });
      }
    }
    // Exit 1 means findings met the exit threshold; the report is complete.
    if (failure.code !== 1) throw new Error(failure.stderr?.trim() || failure.message, { cause: error });
    stdout = failure.stdout ?? '';
  }
  return { findings: parseFindings(stdout) };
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

// These walk the tree synchronously, so they run only for a folder without a config, once per
// change of its files.
function probeConfiglessInputs(root: string): ConfiglessInputs {
  const hasSources = Boolean(
    hasWorkspaceSources(root) || conventionalProjects(root).length || configlessSources(root) || coveringConfig(root),
  );
  return { hasSources, hasInfrastructure: !hasSources && hasInfrastructureFiles(root) };
}

function accessibilityArgs(project: string | undefined, inputs: FolderInputs): string[] | null {
  if (project) return ['a11y', '-p', project];
  // Without a config the checker reads the markup files alone.
  return inputs.hasMarkup ? ['a11y', '-p', '.'] : null;
}

function scanTasks(
  target: SourceTarget | undefined,
  watching: boolean,
  watchSecurity: boolean,
  inputs: FolderInputs,
  configless: ConfiglessInputs | undefined,
): ScanTask[] {
  const project = target?.project;
  const sourceArgs = (command: string) => (project ? [command, '-p', project] : null);
  const hasMaintainabilityInput = Boolean(project) || inputs.hasSource;
  const securityArgs = project ? sourceArgs('sec') : configless?.hasInfrastructure ? ['sec', '-p', '.'] : null;
  return [
    { id: perf, source: perf, args: sourceArgs('perf'), watchProject: watching ? project : undefined, watchSecurity },
    // The watcher reports reliability and accessibility with performance, under the perf label whose fix commands still apply them.
    { id: perf + '-reliability', source: perf, args: watching ? null : sourceArgs('rel') },
    // The watcher reads only the TypeScript program, so templates still need a scan of their own.
    watching
      ? {
          id: perf + '-accessibility',
          source: perf,
          args: inputs.hasMarkup ? sourceArgs('a11y') : null,
          markupOnly: true,
        }
      : { id: perf + '-accessibility', source: perf, args: accessibilityArgs(project, inputs) },
    { id: maint, source: maint, args: hasMaintainabilityInput ? ['maint', '.'] : null },
    { id: sec, source: sec, args: securityArgs, watchSecurity },
    { id: perf + '-polyglot', source: perf, args: inputs.hasPolyglot ? ['perf', 'polyglot', '.'] : null },
    // Refresh polyglot security before reliability starts its additional Kotlin work.
    { id: sec + '-polyglot', source: sec, args: inputs.hasPolyglot ? ['sec', 'polyglot', '.'] : null },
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
  function show(id: string, source: string, findings: Finding[]): void {
    reports.set(id, { source, findings });
    log(id, findings.length + ' finding(s)');
    options.onReports();
    options.onStatus();
  }
  function clear(id: string): void {
    completedPolyglot.delete(id);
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
        if (reportUnavailable) clear(perf);
        if (reportUnavailable) clear(securityWatch);
        current.pending = false;
        logError(perf, error.message);
        options.onStatus();
      },
      onExit(error: Error) {
        if (perfWatch !== current) return;
        perfWatch = undefined;
        watchUnavailable = true;
        clear(perf);
        clear(securityWatch);
        logError(perf, error.message + ' Falling back to full rescans after each change.');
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
    if (!path.isAbsolute(script)) throw new Error('The loadwise.cli setting must be an absolute path.');
    if (task.watchProject !== undefined)
      return ensureWatch(script, task.watchProject, Boolean(task.watchSecurity), restart);
    const polyglot = task.args[1] === 'polyglot';
    if (polyglot && completedPolyglot.get(task.id) === script) return;
    const env = task.id === sec && task.watchSecurity ? { ...scanEnv, [editorWatchSecurityVariable]: '1' } : scanEnv;
    const { findings, coverageNote } = await readFindings(script, task.args, root, scanSignal, env);
    if (scanSignal.aborted || disposed.signal.aborted) return;
    if (coverageNote) logError(task.id, coverageNote);
    show(
      task.id,
      task.source,
      task.markupOnly ? findings.filter(({ file }) => file !== undefined && isMarkupFile(file)) : findings,
    );
    return polyglot && !coverageNote;
  }
  function clearScan(): void {
    stopWatch();
    for (const id of reports.keys()) clear(id);
  }
  function invalidateInputs(): void {
    inputs?.controller.abort();
    inputs = undefined;
  }

  async function workspaceInputs(includeKotlin: boolean, scanSignal: AbortSignal): Promise<FolderInputs> {
    if (!inputs || (includeKotlin && !inputs.includeKotlin)) {
      invalidateInputs();
      // A replacement can finish around one stale OS read. Further replacements wait for capacity.
      while (outstandingProbes >= maxOutstandingWorkspaceProbes) {
        await once(probeEvents, 'settled', { signal: scanSignal });
      }
      scanSignal.throwIfAborted();
      const probe: WorkspaceProbe = { includeKotlin, controller: new AbortController() };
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
    if ('error' in probe.result) throw probe.result.error;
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
  async function runScanTasks(
    tasks: readonly ScanTask[],
    script: string,
    selected: readonly string[] | undefined,
    restart: boolean,
    scanSignal: AbortSignal,
  ): Promise<void> {
    let checkedSelection = false;
    let before: Awaited<ReturnType<typeof readPolyglotSelection>>;
    const refreshed: string[] = [];
    for (const task of tasks) {
      if (scanSignal.aborted || disposed.signal.aborted) return;
      if (task.args && selected && !selected.includes(task.args[0])) {
        clear(task.id);
        continue;
      }
      if (!checkedSelection && task.args?.[1] === 'polyglot') {
        checkedSelection = true;
        before = await readPolyglotSelection(scanSignal);
        if (scanSignal.aborted || disposed.signal.aborted) return;
        if (!before || before.content !== polyglotSelection) {
          completedPolyglot.clear();
          polyglotSelection = undefined;
        }
      }
      try {
        if (await runTask(task, script, restart, scanSignal)) refreshed.push(task.id);
      } catch (error) {
        if (scanSignal.aborted || disposed.signal.aborted) return;
        clear(task.id);
        logError(task.id, errorMessage(error));
      }
    }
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
      policyObserver = new AbortController();
      void readProjectCheckers(policyObserver.signal, options.onPolicyFiles).catch(() => {});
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
    const tasks = scanTasks(target, watching, watchSecurity, files, configless);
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
      if (!disposed.signal.aborted && version === revision) options.logError(name + ' — ' + errorMessage(error));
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
    const kind = sourceSuffixes.has(suffix) || markupSuffixes.has(suffix) ? suffix : 'infrastructure';
    if (savedKinds.has(kind)) return false;
    savedKinds.add(kind);
    return true;
  }
  function schedule({
    restart = false,
    filesAddedOrRemoved = false,
    savedSource = '',
    sourceEditsOnly = false,
  } = {}): void {
    if (disposed.signal.aborted) return;
    if (restart || filesAddedOrRemoved || !sourceEditsOnly) completedPolyglot.clear();
    restartRequested ||= restart;
    if (restart || filesAddedOrRemoved) savedKinds.clear();
    if (restart || filesAddedOrRemoved || firstSaveOfKind(savedSource)) {
      invalidateInputs();
      configless = undefined;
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
