import { spawn } from 'node:child_process';
import path from 'node:path';
import type { ChildProcess } from 'node:child_process';
import { listenForEditorRefresh } from './agent/editor-signal.js';
import { skipEditorRefreshVariable } from './agent/notify-editor.js';
import { engineStartFailure } from '../../bin/go-check.js';
import { watchCheckInputs } from './check-watch-inputs.js';
import {
  checkerGroupVariable,
  expectedWatchExit,
  stopWatchWorker,
  verifyClosedWatchWorker,
} from './check-watch-process.js';
import { engineCommand } from './system/go-binary.js';
import { terminalSafe } from './system/terminal-safe.js';
import { childEnvironment } from './system/child-environment.js';
import { nextEnvAncestorDependencies } from './system/next-env-dependencies.js';
import { editorScanEnd, editorScanReady, editorScanStart } from './formats/editor.js';

interface WatchInput {
  args: readonly string[];
  directory: string;
  format: 'text' | 'json' | 'editor';
  dependencyFiles: readonly string[];
  inheritedConfigFiles?: () => readonly string[];
  /** The command each change reruns, when it is not `check`. */
  scanner?: Scanner;
}

/** A source checker that watches: it prints its own errors, so a scan without a report adds nothing. */
interface Scanner {
  command: string;
  env: NodeJS.ProcessEnv;
  /** Written to each scan's standard input. */
  input(): string;
}

const settleMilliseconds = 150;
const maximumWaitMilliseconds = 2000;
const editorTimeoutMinutes = 10;
const editorTimeoutMilliseconds = editorTimeoutMinutes * 60 * 1000;
const maximumReportChars = 64 * 1024 * 1024;
const stopSignals = ['SIGINT', 'SIGTERM', 'SIGHUP'] as const;

// Drop --watch only before the end-of-options separator so a literal --watch positional after -- is preserved.
function withoutWatchFlag(args: readonly string[]): string[] {
  const endOfOptions = args.indexOf('--');
  return args.filter((argument, index) => argument !== '--watch' || (endOfOptions !== -1 && index > endOfOptions));
}

// Each change runs one scan of the engine, without the --watch that the environment stands in for.
function scanEngine(scanner: Scanner | undefined, args: readonly string[]) {
  const command = scanner ? ['checker', scanner.command] : ['check'];
  const scanArgs = scanner ? withoutWatchFlag(args) : args;
  return engineCommand([...command, ...scanArgs]);
}

// Throws when there is no engine to start, so a watch that could never scan ends at once.
function watchCheck({
  args,
  directory,
  format,
  dependencyFiles,
  inheritedConfigFiles,
  scanner,
}: WatchInput): Promise<number> {
  const engine = scanEngine(scanner, args);
  return new Promise((resolve) => {
    let debounce: NodeJS.Timeout | undefined;
    let maximumWait: NodeJS.Timeout | undefined;
    let superseded = false;
    let allowCompletion = false;
    let worker: ChildProcess | undefined;
    let dirty = false;
    let closing = false;
    let exitCode = 2;
    let stopping: Promise<boolean> | undefined;
    let onStopFailed: (() => void) | undefined;

    function finish(): void {
      for (const signal of stopSignals) process.off(signal, close);
      process.off('disconnect', close);
      resolve(exitCode);
    }

    function stopScan(child: ChildProcess, immediate = false): void {
      stopping ??= stopWatchWorker(child, immediate)
        .catch(() => false)
        .then((stopped) => {
          if (!stopped) {
            if (child.exitCode === null && child.signalCode === null) child.kill?.('SIGKILL');
            onStopFailed?.();
          }
          return stopped;
        });
    }

    function close(): void {
      if (closing) return;
      closing = true;
      if (dirty || worker) exitCode = 2;
      clearPendingScan();
      refreshListener?.close();
      inputs.close();
      if (!worker) return finish();
      stopScan(worker);
    }

    function clearPendingScan(): void {
      clearTimeout(debounce);
      clearTimeout(maximumWait);
      debounce = maximumWait = undefined;
    }

    function refresh(): void {
      clearPendingScan();
      if (closing || stopping) return;
      if (!worker) return scan();
      if (allowCompletion) return;
      // Wait for the entire tree to stop before starting the replacement.
      superseded = true;
      stopScan(worker, true);
    }

    function rerun(): void {
      if (closing) return;
      dirty = true;
      if (stopping || (worker && allowCompletion)) return;
      clearTimeout(debounce);
      debounce = setTimeout(refresh, settleMilliseconds);
      maximumWait ??= setTimeout(refresh, maximumWaitMilliseconds);
    }

    function printWatchError(message: string): void {
      exitCode = 2;
      if (format === 'json') console.log(JSON.stringify({ watchError: terminalSafe(message) }));
      else console.error(terminalSafe(message));
    }

    function publishReport(code: number | null, stdout: string): void {
      if (format === 'editor') {
        // An interrupted or incomplete scan must not clear previous findings.
        if (exitCode === 2) printWatchError('Loadwise scan did not complete. See the task output for details.');
        else process.stdout.write(editorScanStart + '\n' + stdout + editorScanEnd + '\n');
      } else if (format === 'json' && (!scanner || stdout.trim())) {
        try {
          console.log(JSON.stringify(JSON.parse(stdout)));
        } catch {
          printWatchError(`Check exited with status ${code} without a JSON report. See stderr for details.`);
        }
      }
    }

    function printWaiting(): void {
      if (format === 'text') console.log('-- Watching for changes. Press Ctrl+C to stop. --');
    }

    function scan(replacement = false): void {
      if (closing || worker) return;
      dirty = false;
      superseded = false;
      // Sustained edits should not cancel every scan before any report arrives.
      allowCompletion = replacement;
      try {
        const inherited = inheritedConfigFiles?.() ?? [];
        inputs.updateDependencies([...dependencyFiles, ...inherited, ...nextEnvAncestorDependencies(directory)]);
      } catch (error) {
        // Reading an extended tsconfig can start the engine before the scan. Retry on the next edit.
        printWatchError(error instanceof Error ? error.message : String(error));
        printWaiting();
        return;
      }
      let stdout = '';
      let errorMessage: string | undefined;
      let child: ChildProcess;
      try {
        child = spawn(engine.binary, engine.args, {
          detached: process.platform !== 'win32',
          windowsHide: true,
          stdio: [scanner ? 'pipe' : 'ignore', 'pipe', 'inherit'],
          env: childEnvironment({
            ...scanner?.env,
            ...engine.env,
            LOADWISE_AGENT: '0',
            [checkerGroupVariable]: '1',
            ...(format === 'editor' ? { [skipEditorRefreshVariable]: '1' } : {}),
          }),
        });
      } catch (error) {
        // Thrown rather than emitted, so there is no process to wait for; the next change tries again.
        if (!(error instanceof Error)) throw error;
        printWatchError(engineStartFailure(error));
        printWaiting();
        return;
      }
      worker = child;
      // A scan that ends without reading its input is reported by its exit, not by the broken pipe.
      child.stdin?.on('error', () => {}).end(scanner?.input());
      let settled = false;
      const complete = (treeStopped: boolean, code: number | null): void => {
        if (settled) return;
        settled = true;
        clearTimeout(deadline);
        if (worker === child) worker = undefined;
        stopping = undefined;
        onStopFailed = undefined;
        if (!treeStopped) {
          child.stdout?.destroy();
          child.unref?.();
          const failure = 'Watch could not confirm that the checker process tree stopped.';
          printWatchError(errorMessage ? errorMessage + ' ' + failure : failure);
          return closing ? finish() : close();
        }
        if (closing) return finish();
        if (superseded) return scan(true);
        exitCode = code === 0 || code === 1 ? code : 2;
        if (errorMessage) printWatchError(errorMessage);
        else publishReport(code, stdout);
        printWaiting();
        if (dirty && !debounce) rerun();
      };
      onStopFailed = () => complete(false, null);
      const deadline =
        format === 'editor'
          ? setTimeout(() => {
              if (closing || worker !== child) return;
              errorMessage ??= `Loadwise editor scan timed out after ${editorTimeoutMinutes} minutes. Save a file to retry.`;
              stopScan(child, true);
            }, editorTimeoutMilliseconds)
          : undefined;
      child.stdout?.setEncoding('utf8').on('data', (text: string) => {
        if (settled || closing || superseded || errorMessage) return;
        if (format === 'text') {
          // Never interrupt a report already being streamed to the terminal.
          allowCompletion = true;
          process.stdout.write(text);
        } else if (stdout.length + text.length <= maximumReportChars) stdout += text;
        else {
          errorMessage = 'Watch report exceeded the output limit.';
          stopScan(child, true);
        }
      });
      child.on('error', (error: Error) => {
        if (settled) return;
        errorMessage = child.pid === undefined ? engineStartFailure(error) : error.message;
        // A failed spawn has no process tree to wait for. A later close is harmless.
        if (child.pid === undefined) complete(true, null);
      });
      child.on('close', (code, signal) => {
        if (settled) return;
        clearTimeout(deadline);
        // Checker pipes belong to the worker, so the leader can close while its group is still running.
        stopping ??= verifyClosedWatchWorker(child.pid, expectedWatchExit(code, signal)).catch(() => false);
        void stopping.then((treeStopped) => complete(treeStopped, code));
      });
    }

    // A fresh ordinary check preserves each checker's coverage and can reuse cached reports for unchanged inputs.
    const inputs = watchCheckInputs(directory, dependencyFiles, rerun, (error) => {
      printWatchError(error.message);
      close();
    });
    let refreshListener: ReturnType<typeof listenForEditorRefresh> | undefined;
    try {
      if (format === 'editor') refreshListener = listenForEditorRefresh(directory, rerun);
    } catch (error) {
      inputs.close();
      throw error;
    }
    // A repeated stop signal should not restore the default exit action while cleanup is still running.
    for (const signal of stopSignals) process.on(signal, close);
    if (process.connected) process.once('disconnect', close);
    if (format === 'editor') {
      // Tell the editor the watcher started without starting or clearing a source diagnostic snapshot.
      const placeholder = path.join(path.parse(directory).root, '.loadwise-watch-ready');
      process.stdout.write(`${editorScanReady} ${terminalSafe(placeholder)}\n${editorScanEnd}\n`);
    }
    scan();
  });
}

export { watchCheck };
