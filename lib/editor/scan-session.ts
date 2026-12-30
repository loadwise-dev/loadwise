// One workspace folder's scans. After a change, debounced, one `loadwise check` reports every checker; only the
// standalone scans of other languages, and a folder with a `project` setting, run one command per checker.
// Rapid changes coalesce into one scan. After a save cancels a scan, let its replacement publish even during autosave.
import fsSync from 'node:fs';
import fs from 'node:fs/promises';
import path from 'node:path';
import { once } from 'node:events';
import { readFindings, runFolderCheck } from './checker-run.js';
import {
  probeFileDirectories,
  probeWorkspaceFiles,
  recordInputFile,
  sourceSuffixes,
  type FolderInputs,
} from './workspace-files.js';
import { isMarkupFile, isPerfMarkupFile } from '../shared/frontend-detect.js';
import { listenForEditorRefresh } from '../shared/agent/editor-signal.js';
import { createProjectCheckerReader, loadwiseConfigFileNames } from './project-policy.js';
import { isPathInside } from '../shared/system/path-inside.js';
import { createPolyglotSelectionReader } from './polyglot-selection.js';
import { pillarOfRule } from '../shared/rule-registry.js';
import { errorMessage } from '../shared/system/error-code.js';
import { fileKey } from '../shared/system/file-key.js';
import { childEnvironment } from '../shared/system/child-environment.js';
import { editorScanVariable, editorSharedMarkupVariable } from '../shared/system/environment.js';
import type { Finding, Pillar } from '../shared/types.js';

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

export interface ConfigProblem {
  file: string;
  line: number;
  column: number;
  message: string;
}

function canonicalPath(target: string): string {
  try {
    return fsSync.realpathSync.native(target);
  } catch {
    return target;
  }
}

// Both the project reader and the checker name the offending config. Older CLIs may omit a location.
function configProblem(root: string, reason: string): ConfigProblem | undefined {
  const match = /^Invalid (?:JSON in )?(.+?\.jsonc?)(?::(\d+):(\d+))?:(?:\s*)([^\r\n]*)/im.exec(reason);
  if (!match) return;
  const [, name, line, column, detail] = match;
  const file = path.resolve(root, name);
  const canonicalRoot = canonicalPath(root);
  const canonicalFile = canonicalPath(file);
  if (!isPathInside(canonicalRoot, canonicalFile) || !loadwiseConfigFileNames.includes(path.basename(canonicalFile)))
    return;
  const relative = path.relative(canonicalRoot, canonicalFile);
  const location = line ? ':' + line + ':' + column : '';
  return {
    file: path.join(root, relative),
    line: Number(line ?? 1),
    column: Number(column ?? 1),
    message: relative + location + ': ' + (detail || 'Invalid configuration'),
  };
}

interface ScanSessionOptions {
  root: string;
  name: string;
  defaultCli: string;
  settings(): LoadwiseSettings;
  log(text: string): void;
  logError(text: string): void;
  /** A scan or one of its checkers failed, after the reason was logged. `coverageGap` is set when the checker finished but skipped input. */
  onFailure?(coverageGap?: string, config?: ConfigProblem): void;
  onSuccess?(): void;
  /** A scan answered without reporting a config problem, even if it skipped input. */
  onConfigAccepted?(): void;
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
    savedSource?: string;
    sourceEditsOnly?: boolean;
  }): void;
  scanNow(ready?: () => boolean): Promise<boolean>;
  reports(): Iterable<CheckerReport>;
  isScanning(): boolean;
  hasInputDirectory(filename: string): boolean;
  dispose(): Promise<boolean> | undefined;
}

/** What the server lists for one checker run on a folder. */
interface ScanTask {
  id: string;
  source: string;
  args: string[] | null;
  sharedMarkup?: boolean;
}

type ProbeResult = { files: FolderInputs } | { error: unknown };

interface WorkspaceProbe {
  includeKotlin: boolean;
  controller: AbortController;
  result?: ProbeResult;
  created: Set<string>;
}

// Long enough to merge the save notification with the file watcher's event for the same save, which follows
// within VS Code's 75 ms watcher batching. A later event only aborts and repeats a short scan.
const debounceMs = 200;
const maxOutstandingWorkspaceProbes = 2;
const perf = 'loadwise perf';
const accessibility = perf + '-accessibility';
const performanceMarkup = perf + '-markup';
const maint = 'loadwise maint';
const sec = 'loadwise sec';
// Where each checker's report from a check is kept. Reliability and accessibility report under the perf label,
// whose fix commands still apply them.
const checkReports: Record<Pillar, { id: string; source: string }> = {
  perf: { id: perf, source: perf },
  rel: { id: perf + '-reliability', source: perf },
  maint: { id: maint, source: maint },
  sec: { id: sec, source: sec },
  a11y: { id: accessibility, source: perf },
};
const checkerNames: readonly Pillar[] = ['perf', 'rel', 'maint', 'sec', 'a11y'];
// The server's own scans must not ask the running editors to refresh again.
const scanEnv = childEnvironment({ [editorScanVariable]: '1' });
// A check reports template findings under their own checkers, so it never shares them with accessibility.
const checkEnv = { ...scanEnv, [editorSharedMarkupVariable]: '0' };

function exists(file: string): Promise<boolean> {
  return fs.access(file).then(
    () => true,
    () => false,
  );
}

// A project setting is used only when it stays inside the folder and cannot be read as a flag.
function explicitProject(root: string, setting: string): string {
  const trimmed = setting.trim();
  if (!trimmed || trimmed.startsWith('-')) return '';
  const relative = path.relative(root, path.resolve(root, trimmed));
  if (!relative || relative === '..' || relative.startsWith('..' + path.sep) || path.isAbsolute(relative)) return '';
  return relative;
}

// Another CLI lists a template once by having accessibility report both checkers' findings. The server's own reports
// each under its checker, which its engine can also do without Node.
function projectTasks(
  project: string,
  inputs: FolderInputs,
  selected: readonly string[] | undefined,
  otherCli: boolean,
): ScanTask[] {
  const sharedMarkup =
    otherCli && inputs.hasPerformanceMarkup && (!selected || (selected.includes('perf') && selected.includes('a11y')));
  return [
    { id: perf, source: perf, args: ['perf', '-p', project], sharedMarkup },
    { ...checkReports.rel, args: ['rel', '-p', project] },
    { ...checkReports.a11y, args: ['a11y', '-p', project], sharedMarkup },
    { ...checkReports.maint, args: ['maint', '.'] },
    { ...checkReports.sec, args: ['sec', '-p', project] },
  ];
}

// `loadwise check` does not run the standalone scans of other languages.
function polyglotTasks(inputs: FolderInputs): ScanTask[] {
  return [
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

// An older project CLI appends performance's template findings to the accessibility report, even beside the
// performance report that already lists them.
function withoutListed(findings: Finding[], listed: readonly Finding[]): Finding[] {
  if (!findings.length || !listed.length) return findings;
  const key = ({ ruleId, file, line, column }: Finding) => JSON.stringify([ruleId, file, line, column]);
  const known = new Set(listed.map(key));
  return findings.filter((finding) => !known.has(key(finding)));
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
  let finishNextScan = false;
  let finishingReplacement = false;
  let policyObserver: AbortController | undefined;
  let scanning = false;
  let scanFailed = false;
  // Set when this scan named a config problem, or left part of the folder without an answer about it.
  let configUnconfirmed = false;
  let restartRequested = false;
  let inputs: WorkspaceProbe | undefined;
  const probeEvents = new EventTarget();
  let outstandingProbes = 0;
  const savedKinds = new Set<string>();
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
    scanFailed = true;
    const problem = configProblem(root, text);
    configUnconfirmed ||= problem !== undefined;
    options.onFailure?.(coverageGap, problem);
  }
  function publish(): void {
    options.onReports();
    options.onStatus();
  }
  function keep(id: string, source: string, findings: Finding[], sharedMarkup = false): void {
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
      const markup = sharedMarkup ? withoutListed(groups.get(true) ?? [], reports.get(perf)?.findings ?? []) : [];
      if (markup.length) {
        reports.set(performanceMarkup, { source: perf, findings: markup });
        log(performanceMarkup, markup.length + ' finding(s)');
      } else reports.delete(performanceMarkup);
    }
    reports.set(id, { source, findings });
    log(id, findings.length + ' finding(s)');
  }
  function removeReport(id: string): boolean {
    completedPolyglot.delete(id);
    const removedMarkup = id === accessibility && reports.delete(performanceMarkup);
    return reports.delete(id) || removedMarkup;
  }
  function clear(...ids: string[]): void {
    let changed = false;
    for (const id of ids) if (removeReport(id)) changed = true;
    if (changed) options.onReports();
  }
  // Checked once per scan, before its first run.
  function scriptCheck(script: string): () => Promise<void> {
    let found: boolean | undefined;
    return async () => {
      if (!path.isAbsolute(script)) throw new Error('The loadwise.cli setting must be an absolute path.');
      found ??= await exists(script);
      if (!found) throw new Error('The loadwise.cli setting names a file that does not exist: ' + script);
    };
  }
  async function runTask(task: ScanTask, script: string, scanSignal: AbortSignal) {
    if (!task.args) return clear(task.id);
    const polyglot = task.args[1] === 'polyglot';
    if (polyglot && completedPolyglot.get(task.id) === script) return;
    const env = { ...scanEnv, [editorSharedMarkupVariable]: task.sharedMarkup ? '1' : '0' };
    const command = { cli: script, defaultCli: options.defaultCli, root, signal: scanSignal, env };
    const { findings, coverageNote } = await readFindings(command, task.args);
    if (scanSignal.aborted || disposed.signal.aborted) return;
    if (coverageNote) logFailure(task.id, coverageNote, coverageNote);
    keep(task.id, task.source, findings, task.sharedMarkup);
    publish();
    return polyglot && !coverageNote;
  }
  function clearScan(): void {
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
      const directories = await probeFileDirectories(root, filename);
      scanSignal.throwIfAborted();
      if (directories) {
        // A single delete event for any ancestor must invalidate the cached inputs.
        for (const directory of directories) probe.result.files.directoryKeys.add(fileKey(directory));
        recordInputFile(probe.result.files, path.dirname(filename), path.basename(filename), probe.includeKotlin);
      }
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
      if (!configProblem(root, errorMessage(error))) clearScan();
      throw error;
    }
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
    scanSignal: AbortSignal,
  ): Promise<void> {
    let checkedSelection = false;
    const requireScript = scriptCheck(script);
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
        before = await checkPolyglotSelection(scanSignal);
        if (scanSignal.aborted || disposed.signal.aborted) return;
      }
      try {
        if (task.args) {
          await requireScript();
          if (scanSignal.aborted || disposed.signal.aborted) return;
        }
        if (await runTask(task, script, scanSignal)) refreshed.push(task.id);
      } catch (error) {
        if (scanSignal.aborted || disposed.signal.aborted) return;
        const message = errorMessage(error);
        configUnconfirmed = true;
        if (!configProblem(root, message)) clear(task.id);
        logFailure(task.id, message);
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
  // One run answers for every checker; its reports are published together.
  async function runCheckScan(
    inputs: FolderInputs,
    selected: readonly string[] | undefined,
    cli: string,
    scanSignal: AbortSignal,
  ): Promise<void> {
    // An empty folder has nothing to check, and maintainability fails a folder without a single source file.
    const checkers = checkerNames.filter(
      (checker) =>
        inputs.hasFiles && (!selected || selected.includes(checker)) && (checker !== 'maint' || inputs.hasSource),
    );
    const inactive = checkerNames.filter((checker) => !checkers.includes(checker));
    clear(...inactive.map((checker) => checkReports[checker].id));
    if (!checkers.length) return;
    try {
      await scriptCheck(cli)();
      if (scanSignal.aborted || disposed.signal.aborted) return;
      const { defaultCli } = options;
      const check = { cli, defaultCli, root, checkers, signal: scanSignal, env: checkEnv };
      const { outcomes, notes, legacyIncomplete } = await runFolderCheck(check);
      if (scanSignal.aborted || disposed.signal.aborted) return;
      for (const { checker, findings } of outcomes) {
        const { id, source } = checkReports[checker];
        if (findings) keep(id, source, findings, checkers.includes('perf'));
        else removeReport(id);
      }
      publish();
      const incomplete = outcomes.filter(
        (outcome) => legacyIncomplete || (outcome.incomplete && (!outcome.missingSourceConfig || inputs.hasScript)),
      );
      if (!incomplete.length) return;
      const note = notes || 'The checker reported incomplete coverage.';
      const coverageGap = incomplete.every((outcome) => outcome.findings || outcome.missingSourceConfig);
      logFailure('loadwise check', note, coverageGap ? note : undefined);
    } catch (error) {
      if (scanSignal.aborted || disposed.signal.aborted) return;
      const message = errorMessage(error);
      configUnconfirmed = true;
      if (!configProblem(root, message)) clear(...checkers.map((checker) => checkReports[checker].id));
      logFailure('loadwise check', message);
    }
  }
  async function scan(version: number, scanSignal: AbortSignal): Promise<void> {
    const restart = restartRequested;
    restartRequested = false;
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
    const includeKotlin = !selected || selected.includes('rel');
    const files = await workspaceInputs(includeKotlin, scanSignal);
    if (scanSignal.aborted || disposed.signal.aborted || (version !== revision && !finishingReplacement)) return;
    const script = settings.cli || options.defaultCli;
    const project = explicitProject(root, settings.project);
    if (!project) {
      await runCheckScan(files, selected, script, scanSignal);
      return runScanTasks(polyglotTasks(files), script, selected, scanSignal);
    }
    const otherCli = path.resolve(script) !== path.resolve(options.defaultCli);
    const tasks = projectTasks(project, files, selected, otherCli);
    if (!tasks.some((task) => task.sharedMarkup)) clear(performanceMarkup);
    if (otherCli) return runScanTasks([...tasks, ...polyglotTasks(files)], script, selected, scanSignal);
    // The server's own reports do not depend on each other, so its engine runs them at once.
    await Promise.all(tasks.map((task) => runScanTasks([task], script, selected, scanSignal)));
    await runScanTasks(polyglotTasks(files), script, selected, scanSignal);
  }
  async function runScan(): Promise<void> {
    const version = revision;
    if (disposed.signal.aborted || version === scannedRevision) return;
    scannedRevision = version;
    activeScan = new AbortController();
    // A scan joining a still-blocked read can detach again. Protect a replacement's own discovery.
    finishingReplacement = finishNextScan && (!inputs || inputs.result !== undefined);
    finishNextScan = false;
    scanning = true;
    scanFailed = false;
    configUnconfirmed = false;
    options.onStatus();
    try {
      await scan(version, activeScan.signal);
      if (activeScan.signal.aborted || disposed.signal.aborted) return;
      if (!configUnconfirmed) options.onConfigAccepted?.();
      if (!scanFailed) options.onSuccess?.();
    } catch (error) {
      if (disposed.signal.aborted || version !== revision) return;
      const message = errorMessage(error);
      options.logError(name + ' — ' + message);
      options.onFailure?.(undefined, configProblem(root, message));
    } finally {
      activeScan = undefined;
      finishingReplacement = false;
      scanning = false;
      options.onStatus();
    }
  }
  function start(ready?: () => boolean): Promise<boolean> {
    clearTimeout(timer);
    timer = undefined;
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
    savedSource = '',
    sourceEditsOnly = false,
  }: Parameters<ScanSession['schedule']>[0] = {}): void {
    if (disposed.signal.aborted) return;
    if (restart || filesAddedOrRemoved || !sourceEditsOnly) completedPolyglot.clear();
    restartRequested ||= restart;
    if (restart || filesAddedOrRemoved) savedKinds.clear();
    const newInputKind = firstSaveOfKind(savedSource);
    const invalidatesPendingRead = newInputKind && inputs && !inputs.result;
    if (restart || filesAddedOrRemoved || newInputKind) {
      const recorded =
        !restart && filesAddedOrRemoved && createdFiles !== undefined && recordCreatedFiles(createdFiles);
      if (!recorded) invalidateInputs();
    }
    revision++;
    // Faster saves than the debounce interval must not keep pushing back a cancelled scan's replacement.
    if (!restart && !filesAddedOrRemoved && finishNextScan && timer) return;
    clearTimeout(timer);
    if (restart || filesAddedOrRemoved) {
      finishNextScan = false;
      activeScan?.abort();
    } else if (activeScan && !activeScan.signal.aborted && (!finishingReplacement || invalidatesPendingRead)) {
      finishNextScan = true;
      activeScan.abort();
    }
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
    isScanning: () => scanning,
    hasInputDirectory(filename) {
      const result = inputs?.result;
      return !!result && 'files' in result && result.files.directoryKeys.has(fileKey(filename));
    },
    dispose() {
      clearTimeout(timer);
      disposed.abort();
      activeScan?.abort();
      policyObserver?.abort();
      invalidateInputs();
      refreshListener.close();
      return running;
    },
  };
}

export { createScanSession, explicitProject };
