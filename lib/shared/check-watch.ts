import { spawn } from 'node:child_process';
import path from 'node:path';
import type { ChildProcess } from 'node:child_process';
import { listenForEditorRefresh } from './agent/editor-signal.js';
import { skipEditorRefreshVariable } from './agent/notify-editor.js';
import { watchCheckInputs } from './check-watch-inputs.js';
import {
  checkerGroupVariable,
  expectedWatchExit,
  runHiddenRulesVariable,
  stopWatchWorker,
  verifyClosedWatchWorker,
} from './check-watch-process.js';
import { cliEntryPath } from './package-root.js';
import { terminalSafe } from './system/terminal-safe.js';
import { childEnvironment } from './system/child-environment.js';
import { nextEnvAncestorDependencies } from './analysis/next-env-config.js';
import { editorScanEnd, editorScanReady, editorScanStart } from './formats/editor.js';

interface WatchInput {
  args: readonly string[];
  directory: string;
  format: 'text' | 'json' | 'editor';
  dependencyFiles: readonly string[];
  inheritedConfigFiles?: () => readonly string[];
}

const settleMilliseconds = 150;
const editorTimeoutMinutes = 10;
const editorTimeoutMilliseconds = editorTimeoutMinutes * 60 * 1000;
const maximumReportChars = 64 * 1024 * 1024;
const stopSignals = ['SIGINT', 'SIGTERM', 'SIGHUP'] as const;

function watchCheck({ args, directory, format, dependencyFiles, inheritedConfigFiles }: WatchInput): Promise<number> {
  return new Promise((resolve) => {
    let debounce: NodeJS.Timeout | undefined;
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
      if (debounce) clearTimeout(debounce);
      refreshListener?.close();
      inputs.close();
      if (!worker) return finish();
      stopScan(worker);
    }

    function rerun(): void {
      dirty = true;
      if (closing || worker) return;
      if (debounce) clearTimeout(debounce);
      debounce = setTimeout(scan, settleMilliseconds);
    }

    function printWatchError(message: string): void {
      exitCode = 2;
      if (format === 'json') console.log(JSON.stringify({ watchError: terminalSafe(message) }));
      else console.error(terminalSafe(message));
    }

    function scan(): void {
      if (closing || worker) return;
      dirty = false;
      const inherited = inheritedConfigFiles?.() ?? [];
      inputs.updateDependencies([...dependencyFiles, ...inherited, ...nextEnvAncestorDependencies(directory)]);
      let stdout = '';
      let errorMessage: string | undefined;
      // No childHeapFlags here: `check` only orchestrates, and it passes them to each checker it spawns.
      const child = spawn(process.execPath, [cliEntryPath, 'check', ...args], {
        detached: process.platform !== 'win32',
        windowsHide: true,
        stdio: ['ignore', 'pipe', 'inherit'],
        env: childEnvironment({
          LOADWISE_AGENT: '0',
          [checkerGroupVariable]: '1',
          [runHiddenRulesVariable]: '1',
          ...(format === 'editor' ? { [skipEditorRefreshVariable]: '1' } : {}),
        }),
      });
      worker = child;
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
        exitCode = code === 0 || code === 1 ? code : 2;
        if (errorMessage) printWatchError(errorMessage);
        else if (format === 'editor') {
          // Publish complete snapshots only. An interrupted or incomplete scan must not clear previous findings.
          if (exitCode === 2) printWatchError('Loadwise scan did not complete. See the task output for details.');
          else {
            process.stdout.write(editorScanStart + '\n' + stdout + editorScanEnd + '\n');
          }
        } else if (format === 'json') {
          try {
            console.log(JSON.stringify(JSON.parse(stdout)));
          } catch {
            printWatchError(`Check exited with status ${code} without a JSON report. See stderr for details.`);
          }
        }
        if (dirty) rerun();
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
      child.stdout.setEncoding('utf8').on('data', (text: string) => {
        if (settled || closing || errorMessage) return;
        if (format === 'text') process.stdout.write(text);
        else if (stdout.length + text.length <= maximumReportChars) stdout += text;
        else {
          errorMessage = 'Watch report exceeded the output limit.';
          stopScan(child, true);
        }
      });
      child.on('error', (error: Error) => {
        if (settled) return;
        errorMessage = error.message;
        // A failed spawn has no process tree to wait for. A later close is harmless.
        if (child.pid === undefined) complete(true, null);
      });
      child.on('close', (code, signal) => {
        if (settled) return;
        clearTimeout(deadline);
        // Checker pipes belong to the worker, so the leader can close while its group is still running.
        const expectedExit = expectedWatchExit(code, signal);
        stopping ??= verifyClosedWatchWorker(child.pid, expectedExit).catch(() => false);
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
