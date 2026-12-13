import { spawn } from 'node:child_process';
import { isFindingsList } from './checker-run.js';
import type { Finding } from '../shared/types.js';
import { editorWatchSecurityVariable } from '../shared/system/environment.js';

interface PerfWatchOptions {
  script: string;
  project: string;
  cwd: string;
  env: NodeJS.ProcessEnv;
  /** Asks the watcher for security's source findings too. */
  security: boolean;
  /** `securityFindings` is undefined when the watcher left security out, as an older CLI does. */
  onFindings(findings: Finding[], securityFindings: Finding[] | undefined): void;
  onError(error: Error, reportUnavailable: boolean): void;
  onExit(error: Error): void;
}

interface PerfWatchReport {
  findings?: unknown;
  watchError?: unknown;
  security?: { findings?: unknown };
}

export interface PerfWatchHandle {
  pid: number | undefined;
  stop(): void;
}

interface LineSplitter {
  /** Characters held back until their line ends. */
  bufferedLength(): number;
  push(chunk: string): void;
  /** Hands over a last line that has no line end. */
  flush(): void;
  reset(): void;
}

// Searches only each new chunk for line ends, so a large report costs time linear in its size.
function createLineSplitter(onLine: (line: string) => void): LineSplitter {
  let partial: string[] = [];
  let partialLength = 0;
  function takeLine(end: string): void {
    const line = (partial.join('') + end).trim();
    partial = [];
    partialLength = 0;
    if (line) onLine(line);
  }
  return {
    bufferedLength: () => partialLength,
    push(chunk) {
      let start = 0;
      let newline: number;
      while ((newline = chunk.indexOf('\n', start)) !== -1) {
        takeLine(chunk.slice(start, newline));
        start = newline + 1;
      }
      if (start === chunk.length) return;
      partial.push(chunk.slice(start));
      partialLength += chunk.length - start;
    },
    flush: () => takeLine(''),
    reset() {
      partial = [];
      partialLength = 0;
    },
  };
}

// Runs `loadwise perf -p <config> --watch --json`. The TypeScript watch compiler re-analyzes only
// what changed, including edits from git, other editors or code generators, and prints one compact
// JSON report per line.
function startPerfWatch({
  script,
  project,
  cwd,
  env,
  security,
  onFindings,
  onError,
  onExit,
}: PerfWatchOptions): PerfWatchHandle {
  const child = spawn(process.execPath, [script, 'perf', '-p', project, '--watch', '--json'], {
    cwd,
    env: { ...env, LOADWISE_EDITOR_WATCH_EVENTS: '1', ...(security && { [editorWatchSecurityVariable]: '1' }) },
    windowsHide: true,
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  const maxPendingBytes = 64 * 1024 * 1024;
  let stopped = false;
  function readReport(line: string): void {
    let report: PerfWatchReport | null;
    try {
      report = JSON.parse(line);
    } catch (error) {
      onError(
        new Error(
          'Watch mode printed an unreadable report: ' + (error instanceof Error ? error.message : String(error)),
        ),
        true,
      );
      return;
    }
    const securityFindings =
      security && report?.security !== undefined ? (report.security?.findings ?? null) : undefined;
    if (typeof report?.watchError === 'string') onError(new Error(report.watchError), true);
    else if (!isFindingsList(report?.findings) || (securityFindings !== undefined && !isFindingsList(securityFindings)))
      onError(new Error('Watch mode returned an invalid findings report.'), true);
    else onFindings(report.findings, securityFindings);
  }
  const reports = createLineSplitter(readReport);
  child.stdout.setEncoding('utf8');
  child.stdout.on('data', (chunk: string) => {
    if (child.killed) return;
    if (reports.bufferedLength() + chunk.length > maxPendingBytes) {
      reports.reset();
      onError(new Error('Watch mode output exceeded maximum buffer size.'), true);
      child.kill('SIGKILL');
      return;
    }
    reports.push(chunk);
  });
  // Warnings and coverage notes arrive in arbitrary chunks; each complete line is one message.
  const warnings = createLineSplitter((line) => onError(new Error(line), false));
  child.stderr.setEncoding('utf8');
  child.stderr.on('data', (text: string) => {
    if (child.killed) return;
    if (warnings.bufferedLength() + text.length > maxPendingBytes) warnings.reset();
    warnings.push(text);
  });
  child.stderr.on('end', () => {
    if (!child.killed) warnings.flush();
  });
  function finish(error: Error): void {
    if (stopped) return;
    stopped = true;
    onExit(error);
  }
  child.on('error', finish);
  child.on('exit', (code, signal) => finish(new Error('Watch mode exited with ' + (signal ?? 'code ' + code) + '.')));
  return {
    pid: child.pid,
    stop() {
      if (stopped) return;
      stopped = true;
      child.kill();
      const killTimer = setTimeout(() => {
        if (child.exitCode === null && child.signalCode === null) child.kill('SIGKILL');
      }, 2000);
      killTimer.unref();
    },
  };
}

export { startPerfWatch };
